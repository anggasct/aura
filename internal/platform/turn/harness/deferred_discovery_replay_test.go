package harness

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/llm"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestParallelToolSearchDeterministicMergeNextStep(t *testing.T) {
	t.Parallel()
	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "sess-parallel")

	defs := []BuiltinToolDefinition{
		{Name: "read_file", Version: auratools.Version, Description: "Read file", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskRead},
		{Name: "mcp_alpha_one", Version: auratools.Version, Server: "alpha", Description: "Alpha tool one", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskRead},
		{Name: "mcp_alpha_two", Version: auratools.Version, Server: "alpha", Description: "Alpha tool two", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskRead},
		{Name: "mcp_beta_one", Version: auratools.Version, Server: "beta", Description: "Beta tool one", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskRead},
		{Name: "mcp_beta_two", Version: auratools.Version, Server: "beta", Description: "Beta tool two", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskRead},
		{Name: "mcp_gamma_one", Version: auratools.Version, Server: "gamma", Description: "Gamma tool one", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskRead},
	}

	builtin := &fakeBuiltinExecutor{definitions: defs, output: json.RawMessage(`{"ok":true}`)}
	model := &deferredCapturingModel{
		steps: []deferredScriptStep{
			{calls: []*llm.FunctionCall{
				{ID: "p1", Name: auratools.ToolSearchToolName, Args: map[string]any{"namespace": "alpha", "limit": 2}},
				{ID: "p2", Name: auratools.ToolSearchToolName, Args: map[string]any{"namespace": "beta", "limit": 2}},
			}},
			{answer: "done"},
		},
	}
	resolver := &stubResolver{definition: auraagent.Definition{
		ID:           "main",
		Name:         "aura",
		Audience:     auraagent.AudienceOwner,
		Instructions: "test",
		Tools:        []string{"read_file", "mcp_alpha", "mcp_beta", "mcp_gamma"},
	}}

	exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil,
		WithAgentResolver(resolver, nil),
		WithBuiltinToolExecutor(builtin),
		WithDeferredDiscovery(DeferredDiscoveryConfig{
			Enabled:            true,
			Threshold:          3,
			MaxHydratedPerTurn: 3,
			AutoHydrateLimit:   2,
		}),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	drainTurn(t, exec, &turn.TurnRequest{
		TurnID:         "turn-parallel",
		SessionID:      "sess-parallel",
		PrincipalID:    "owner-1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Parts:          []runtimeingress.InputPart{{Text: "search alpha and beta"}},
	})

	if len(model.requests) != 2 {
		t.Fatalf("model calls = %d, want 2", len(model.requests))
	}

	step1Names := declaredToolNames(model.requests[0])
	wantStep1 := []string{"read_file", auratools.ToolSearchToolName}
	if !slices.Equal(step1Names, wantStep1) {
		t.Fatalf("step 1 tools = %v, want %v", step1Names, wantStep1)
	}

	step2Names := declaredToolNames(model.requests[1])
	wantStep2 := []string{"read_file", auratools.ToolSearchToolName, "mcp_alpha_one", "mcp_alpha_two", "mcp_beta_one"}
	if !slices.Equal(step2Names, wantStep2) {
		t.Fatalf("step 2 tools = %v, want %v (deterministic index order capped at 3)", step2Names, wantStep2)
	}

	flags := declaredCoreFlags(model.requests[1])
	if !flags["read_file"] || !flags[auratools.ToolSearchToolName] {
		t.Fatalf("core tools missing Core=true: %v", flags)
	}
	if flags["mcp_alpha_one"] || flags["mcp_alpha_two"] || flags["mcp_beta_one"] {
		t.Fatalf("hydrated tools unexpectedly marked Core=true: %v", flags)
	}
}

func TestDurableReplayReintersectsRevokedHydratedTools(t *testing.T) {
	t.Parallel()
	db, sessions, eventStore := newSessionTestDB(t)
	mustCreateSession(t, db, "sess-replay")

	defs := []BuiltinToolDefinition{
		{Name: "read_file", Version: auratools.Version, Description: "Read file", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskRead},
		{Name: "mcp_svc_keep", Version: auratools.Version, Server: "svc", Description: "Keep this tool", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskRead},
		{Name: "mcp_revoked_drop", Version: auratools.Version, Server: "revoked", Description: "Revoked tool", Schema: json.RawMessage(`{"type":"object"}`), Risk: auratools.RiskRead},
	}
	for i := range 4 {
		defs = append(defs, BuiltinToolDefinition{
			Name:        fmt.Sprintf("mcp_svc_extra_%02d", i),
			Version:     auratools.Version,
			Server:      "svc",
			Description: fmt.Sprintf("Extra tool %02d", i),
			Schema:      json.RawMessage(`{"type":"object"}`),
			Risk:        auratools.RiskRead,
		})
	}

	callEv := &llm.Event{
		ID:           "ev-search-call",
		InvocationID: "inv-prev",
		Author:       "aura",
		LLMResponse: llm.LLMResponse{
			Content: &llm.Content{
				Role: llm.RoleModel,
				Parts: []*llm.Part{{
					FunctionCall: &llm.FunctionCall{
						ID:   callIDPrefix + "replay_1",
						Name: auratools.ToolSearchToolName,
						Args: map[string]any{"hydrate": []any{"mcp_svc_keep", "mcp_revoked_drop"}},
					},
				}},
			},
		},
	}
	respEv := &llm.Event{
		ID:           "ev-search-resp",
		InvocationID: "inv-prev",
		Author:       userAuthor,
		LLMResponse: llm.LLMResponse{
			Content: &llm.Content{
				Role: llm.RoleUser,
				Parts: []*llm.Part{{
					FunctionResponse: &llm.FunctionResponse{
						ID:       callIDPrefix + "replay_1",
						Name:     auratools.ToolSearchToolName,
						Response: map[string]any{"loaded": []any{"mcp_svc_keep", "mcp_revoked_drop"}},
					},
				}},
			},
		},
	}
	for i, ev := range []*llm.Event{callEv, respEv} {
		re, err := turnstore.RuntimeEventFromLLM("sess-replay", "turn-prev", ev)
		if err != nil {
			t.Fatalf("RuntimeEventFromLLM: %v", err)
		}
		re.Sequence = uint64(i + 1)
		if err := eventStore.Append(t.Context(), &re); err != nil {
			t.Fatalf("append event %d: %v", i+1, err)
		}
	}

	runReplay := func(t *testing.T, allowedTools []string) []string {
		t.Helper()
		builtin := &fakeBuiltinExecutor{definitions: defs, output: json.RawMessage(`{"ok":true}`)}
		model := &deferredCapturingModel{steps: []deferredScriptStep{{answer: "ok"}}}
		resolver := &stubResolver{definition: auraagent.Definition{
			ID:           "main",
			Name:         "aura",
			Audience:     auraagent.AudienceOwner,
			Instructions: "test",
			Tools:        allowedTools,
		}}
		exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil,
			WithAgentResolver(resolver, nil),
			WithBuiltinToolExecutor(builtin),
			WithDeferredDiscovery(DeferredDiscoveryConfig{
				Enabled:            true,
				Threshold:          3,
				MaxHydratedPerTurn: 16,
				AutoHydrateLimit:   5,
			}),
		)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		drainTurn(t, exec, &turn.TurnRequest{
			TurnID:         "turn-replay-check",
			SessionID:      "sess-replay",
			PrincipalID:    "owner-1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			Parts:          []runtimeingress.InputPart{{Text: "continue"}},
		})
		if len(model.requests) != 1 {
			t.Fatalf("model calls = %d, want 1", len(model.requests))
		}
		return declaredToolNames(model.requests[0])
	}

	beforeRevoke := runReplay(t, []string{"read_file", "mcp_svc", "mcp_revoked"})
	wantBefore := []string{"read_file", auratools.ToolSearchToolName, "mcp_svc_keep", "mcp_revoked_drop"}
	if !slices.Equal(beforeRevoke, wantBefore) {
		t.Fatalf("replay before revocation = %v, want %v", beforeRevoke, wantBefore)
	}

	afterRevoke := runReplay(t, []string{"read_file", "mcp_svc"})
	wantAfter := []string{"read_file", auratools.ToolSearchToolName, "mcp_svc_keep"}
	if !slices.Equal(afterRevoke, wantAfter) {
		t.Fatalf("replay after revocation = %v, want %v", afterRevoke, wantAfter)
	}

	t.Run("durable TurnScope journalModel crash replay matches pre-crash deferred context", func(t *testing.T) {
		t.Parallel()
		searchEvents := []*llm.Event{
			sessionEvent("agent", &llm.Content{Role: "model", Parts: []*llm.Part{{FunctionCall: &llm.FunctionCall{ID: callIDPrefix + "ds1", Name: auratools.ToolSearchToolName}}}}),
			sessionEvent(userAuthor, &llm.Content{Role: "user", Parts: []*llm.Part{{FunctionResponse: &llm.FunctionResponse{ID: callIDPrefix + "ds1", Name: auratools.ToolSearchToolName, Response: map[string]any{"loaded": []any{"mcp_svc_keep", "mcp_revoked_drop"}}}}}}),
		}
		preHistory := &stubHistoryReader{}
		prePlan := &operationPlan{
			core:               []Tool{stubDeclTool{name: "read_file"}, stubDeclTool{name: auratools.ToolSearchToolName}},
			coreNames:          map[string]bool{"read_file": true, auratools.ToolSearchToolName: true},
			authorizedDeferred: map[string]Tool{"mcp_svc_keep": stubDeclTool{name: "mcp_svc_keep"}, "mcp_revoked_drop": stubDeclTool{name: "mcp_revoked_drop"}},
			searchToolName:     auratools.ToolSearchToolName,
			maxHydrated:        16,
			history:            preHistory,
			visible:            func(name string) bool { return name == "mcp_svc_keep" || name == "mcp_revoked_drop" },
		}
		preInner := &stubCapturingLLM{}
		preModel := journalModel(withDeferredOperations(preInner, prePlan, nil, "sess-durable-unified"))
		inv := &journalInvocation{}
		preCtx := scopedContext(t, inv)

		for _, err := range preModel.GenerateContent(preCtx, journaledRequest(), false) {
			if err != nil {
				t.Fatalf("pre-crash call 1: %v", err)
			}
		}
		replayInv := &journalInvocation{journal: maps.Clone(inv.journal)}

		preHistory.events = searchEvents
		for _, err := range preModel.GenerateContent(preCtx, journaledRequest(), false) {
			if err != nil {
				t.Fatalf("pre-crash call 2: %v", err)
			}
		}

		replayHistory := &stubHistoryReader{events: searchEvents}
		replayPlan := &operationPlan{
			core:               []Tool{stubDeclTool{name: "read_file"}, stubDeclTool{name: auratools.ToolSearchToolName}},
			coreNames:          map[string]bool{"read_file": true, auratools.ToolSearchToolName: true},
			authorizedDeferred: map[string]Tool{"mcp_svc_keep": stubDeclTool{name: "mcp_svc_keep"}},
			searchToolName:     auratools.ToolSearchToolName,
			maxHydrated:        16,
			history:            replayHistory,
			visible:            func(name string) bool { return name == "mcp_svc_keep" },
		}
		replayInner := &stubCapturingLLM{}
		replayModel := journalModel(withDeferredOperations(replayInner, replayPlan, nil, "sess-durable-unified"))
		replayCtx := scopedContext(t, replayInv)

		for _, err := range replayModel.GenerateContent(replayCtx, journaledRequest(), false) {
			if err != nil {
				t.Fatalf("replay call 1: %v", err)
			}
		}
		if len(replayInner.seen) != 0 {
			t.Fatalf("journaled call 1 should replay without hitting model, got %d calls", len(replayInner.seen))
		}
		for _, err := range replayModel.GenerateContent(replayCtx, journaledRequest(), false) {
			if err != nil {
				t.Fatalf("replay call 2: %v", err)
			}
		}
		if len(replayInner.seen) != 1 || replayInner.seen[0] == nil {
			t.Fatalf("replay call 2 seen = %+v, want 1", replayInner.seen)
		}
		dt := replayInner.seen[0]
		if dt.SearchToolName != auratools.ToolSearchToolName {
			t.Fatalf("SearchToolName = %q, want %q", dt.SearchToolName, auratools.ToolSearchToolName)
		}
		if !slices.Equal(dt.LoadedByCallID[callIDPrefix+"ds1"], []string{"mcp_svc_keep"}) {
			t.Fatalf("replay loaded after revocation = %v, want [mcp_svc_keep]", dt.LoadedByCallID[callIDPrefix+"ds1"])
		}
	})
}
