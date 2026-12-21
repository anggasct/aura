package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"slices"
	"sync"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/llm"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type deferredScriptStep struct {
	calls  []*llm.FunctionCall
	answer string
}

type deferredCapturingModel struct {
	mu       sync.Mutex
	steps    []deferredScriptStep
	requests []*llm.LLMRequest
	stepIdx  int
}

func (m *deferredCapturingModel) Name() string { return "deferred-test-model" }

func (m *deferredCapturingModel) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		m.mu.Lock()
		m.requests = append(m.requests, auramodel.CloneCanonicalRequest(req))
		idx := m.stepIdx
		m.stepIdx++
		var step deferredScriptStep
		if idx < len(m.steps) {
			step = m.steps[idx]
		} else {
			step = deferredScriptStep{answer: "done"}
		}
		m.mu.Unlock()

		var parts []*llm.Part
		if len(step.calls) > 0 {
			for _, c := range step.calls {
				parts = append(parts, &llm.Part{FunctionCall: c})
			}
		} else {
			parts = []*llm.Part{{Text: step.answer}}
		}
		yield(&llm.LLMResponse{
			Content:      &llm.Content{Role: llm.RoleModel, Parts: parts},
			TurnComplete: true,
		}, nil)
	}
}

func declaredToolNames(req *llm.LLMRequest) []string {
	if req == nil || req.Config == nil {
		return nil
	}
	var names []string
	for _, t := range req.Config.Tools {
		if t == nil {
			continue
		}
		for _, fd := range t.FunctionDeclarations {
			if fd != nil {
				names = append(names, fd.Name)
			}
		}
	}
	return names
}

func declaredCoreFlags(req *llm.LLMRequest) map[string]bool {
	flags := map[string]bool{}
	if req == nil || req.Config == nil {
		return flags
	}
	for _, t := range req.Config.Tools {
		if t == nil {
			continue
		}
		for _, fd := range t.FunctionDeclarations {
			if fd != nil {
				flags[fd.Name] = fd.Core
			}
		}
	}
	return flags
}

func syntheticToolDefs(count int) []BuiltinToolDefinition {
	defs := []BuiltinToolDefinition{
		{
			Name:        "read_file",
			Version:     auratools.Version,
			Description: "Read a file from the workspace",
			Schema:      json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`),
			Risk:        auratools.RiskRead,
		},
		{
			Name:        "exec",
			Version:     auratools.Version,
			Description: "Execute a shell command",
			Schema:      json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}}}`),
			Risk:        auratools.RiskChange,
		},
	}
	for i := range count {
		defs = append(defs, BuiltinToolDefinition{
			Name:        fmt.Sprintf("mcp_svc_tool_%03d", i),
			Version:     auratools.Version,
			Server:      "svc",
			Description: fmt.Sprintf("Synthetic service tool number %03d", i),
			Schema:      json.RawMessage(`{"type":"object","properties":{"input":{"type":"string"}}}`),
			Risk:        auratools.RiskRead,
		})
	}
	return defs
}

func TestDeferredPartitionThresholdAndCoreIntersection(t *testing.T) {
	t.Parallel()

	t.Run("at or below threshold declares all authorized tools eagerly without tool_search", func(t *testing.T) {
		t.Parallel()
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "sess-eager")

		defs := syntheticToolDefs(4)
		builtin := &fakeBuiltinExecutor{definitions: defs, output: json.RawMessage(`{"ok":true}`)}
		model := &deferredCapturingModel{steps: []deferredScriptStep{{answer: "ok"}}}
		resolver := &stubResolver{definition: auraagent.Definition{
			ID:           "main",
			Name:         "aura",
			Audience:     auraagent.AudienceOwner,
			Instructions: "test",
			Tools:        []string{"read_file", "exec", "mcp_svc"},
		}}

		exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil,
			WithAgentResolver(resolver, nil),
			WithBuiltinToolExecutor(builtin),
			WithDeferredDiscovery(DeferredDiscoveryConfig{
				Enabled:            true,
				Threshold:          10,
				MaxHydratedPerTurn: 32,
				AutoHydrateLimit:   5,
			}),
		)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}

		drainTurn(t, exec, &turn.TurnRequest{
			TurnID:         "turn-eager",
			SessionID:      "sess-eager",
			PrincipalID:    "owner-1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			Parts:          []runtimeingress.InputPart{{Text: "hi"}},
		})

		if len(model.requests) != 1 {
			t.Fatalf("model calls = %d, want 1", len(model.requests))
		}
		got := declaredToolNames(model.requests[0])
		if slices.Contains(got, auratools.ToolSearchToolName) {
			t.Fatalf("unexpected tool_search below threshold: %v", got)
		}
		if len(got) != 6 {
			t.Fatalf("declared tools = %v (len %d), want 6", got, len(got))
		}
	})

	t.Run("above threshold partitions core intersected with authorized and supersedes aura_operation_search", func(t *testing.T) {
		t.Parallel()
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "sess-partition")

		defs := syntheticToolDefs(10)
		defs = append(defs, BuiltinToolDefinition{
			Name:        "mcp_secret_admin",
			Version:     auratools.Version,
			Server:      "secret",
			Description: "Unauthorized secret server tool",
			Schema:      json.RawMessage(`{"type":"object"}`),
			Risk:        auratools.RiskDestructive,
		})
		builtin := &fakeBuiltinExecutor{definitions: defs, output: json.RawMessage(`{"ok":true}`)}

		opPort := NewOperationPort()
		opDefs := []BuiltinToolDefinition{
			{
				Name:        auratools.OperationSearchToolName,
				Version:     auratools.Version,
				Description: "search operations",
				Schema:      json.RawMessage(`{"type":"object"}`),
			},
			{
				Name:        "aura_cron_list",
				Version:     auratools.Version,
				Operation:   "cron.list",
				Description: "list cron jobs",
				Schema:      json.RawMessage(`{"type":"object"}`),
				Risk:        auratools.RiskRead,
			},
		}
		opExec := &fakeBuiltinExecutor{definitions: opDefs, output: json.RawMessage(`{"ok":true}`)}
		if err := opPort.Bind(&stubOpSurface{desc: "ops"}, opExec); err != nil {
			t.Fatalf("opPort.Bind: %v", err)
		}

		model := &deferredCapturingModel{steps: []deferredScriptStep{{answer: "ok"}}}
		resolver := &stubResolver{definition: auraagent.Definition{
			ID:           "main",
			Name:         "aura",
			Audience:     auraagent.AudienceOwner,
			Instructions: "test",
			Tools:        []string{"read_file", "exec", "mcp_svc", auratools.OperationSearchToolName},
			CoreTools:    []string{"mcp_svc_tool_002", "mcp_secret_admin"},
		}}

		exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil,
			WithAgentResolver(resolver, nil),
			WithBuiltinToolExecutor(builtin),
			WithOperations(opPort),
			WithDeferredDiscovery(DeferredDiscoveryConfig{
				Enabled:            true,
				Threshold:          5,
				MaxHydratedPerTurn: 32,
				AutoHydrateLimit:   5,
			}),
		)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}

		drainTurn(t, exec, &turn.TurnRequest{
			TurnID:         "turn-partition",
			SessionID:      "sess-partition",
			PrincipalID:    "owner-1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			Parts:          []runtimeingress.InputPart{{Text: "hi"}},
		})

		if len(model.requests) != 1 {
			t.Fatalf("model calls = %d, want 1", len(model.requests))
		}
		got := declaredToolNames(model.requests[0])
		want := []string{"exec", "mcp_svc_tool_002", "read_file", auratools.ToolSearchToolName}
		if !slices.Equal(got, want) {
			t.Fatalf("step-1 declared tools = %v, want %v", got, want)
		}
		if slices.Contains(got, "mcp_secret_admin") {
			t.Fatal("core_tools granted authority to unauthorized tool mcp_secret_admin")
		}
		if slices.Contains(got, auratools.OperationSearchToolName) {
			t.Fatal("aura_operation_search was not superseded by tool_search")
		}
	})

	t.Run("generated operations respect defaultCore and core_tools and pass accurate operation description input", func(t *testing.T) {
		t.Parallel()
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "sess-op-core")

		defs := syntheticToolDefs(8)
		defs = append(defs, BuiltinToolDefinition{
			Name:        "web_search",
			Version:     auratools.Version,
			Description: "Search the web",
			Schema:      json.RawMessage(`{"type":"object"}`),
			Risk:        auratools.RiskRead,
		})
		builtin := &fakeBuiltinExecutor{definitions: defs, output: json.RawMessage(`{"ok":true}`)}

		opPort := NewOperationPort()
		opDefs := []BuiltinToolDefinition{
			{
				Name:        auratools.OperationSearchToolName,
				Version:     auratools.Version,
				Description: "search operations",
				Schema:      json.RawMessage(`{"type":"object"}`),
			},
			{
				Name:        "aura_memory_search",
				Version:     auratools.Version,
				Operation:   "memory.search",
				Description: "search memory",
				Schema:      json.RawMessage(`{"type":"object"}`),
				Risk:        auratools.RiskRead,
			},
			{
				Name:        "aura_cron_list",
				Version:     auratools.Version,
				Operation:   "cron.list",
				Description: "list cron jobs",
				Schema:      json.RawMessage(`{"type":"object"}`),
				Risk:        auratools.RiskRead,
			},
			{
				Name:        "aura_cron_pause",
				Version:     auratools.Version,
				Operation:   "cron.pause",
				Description: "pause cron job",
				Schema:      json.RawMessage(`{"type":"object"}`),
				Risk:        auratools.RiskChange,
			},
		}
		opExec := &fakeBuiltinExecutor{definitions: opDefs, output: json.RawMessage(`{"ok":true}`)}
		surface := &stubOpSurface{desc: "ops"}
		if err := opPort.Bind(surface, opExec); err != nil {
			t.Fatalf("opPort.Bind: %v", err)
		}

		model := &deferredCapturingModel{steps: []deferredScriptStep{{answer: "ok"}}}
		resolver := &stubResolver{definition: auraagent.Definition{
			ID:           "main",
			Name:         "aura",
			Audience:     auraagent.AudienceOwner,
			Instructions: "test",
			Tools:        []string{"read_file", "exec", "web_search", "mcp_svc", auratools.OperationSearchToolName},
			CoreTools:    []string{"aura_cron_list"},
		}}

		exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil,
			WithAgentResolver(resolver, nil),
			WithBuiltinToolExecutor(builtin),
			WithOperations(opPort),
			WithDeferredDiscovery(DeferredDiscoveryConfig{
				Enabled:            true,
				Threshold:          5,
				MaxHydratedPerTurn: 32,
				AutoHydrateLimit:   5,
			}),
		)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}

		drainTurn(t, exec, &turn.TurnRequest{
			TurnID:         "turn-op-core",
			SessionID:      "sess-op-core",
			PrincipalID:    "owner-1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			Parts:          []runtimeingress.InputPart{{Text: "hi"}},
		})

		if len(model.requests) != 1 {
			t.Fatalf("model calls = %d, want 1", len(model.requests))
		}
		got := declaredToolNames(model.requests[0])
		want := []string{"aura_cron_list", "aura_memory_search", "exec", "read_file", auratools.ToolSearchToolName}
		if !slices.Equal(got, want) {
			t.Fatalf("step-1 declared tools = %v, want %v", got, want)
		}
		if surface.lastInput == nil {
			t.Fatal("operation surface Describe was not called")
		}
		if !surface.lastInput.Search || surface.lastInput.SearchToolName != auratools.ToolSearchToolName {
			t.Fatalf("Describe input Search=%v SearchToolName=%q, want true / %q", surface.lastInput.Search, surface.lastInput.SearchToolName, auratools.ToolSearchToolName)
		}
		if slices.Contains(surface.lastInput.Withheld, "web_search") {
			t.Fatalf("authorized deferred builtin web_search was falsely marked withheld: %v", surface.lastInput.Withheld)
		}
	})
}

func TestDeferredOmitsToolSearchWhenDeferredEmpty(t *testing.T) {
	t.Parallel()
	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "sess-empty-deferred")

	defs := syntheticToolDefs(4)
	builtin := &fakeBuiltinExecutor{definitions: defs, output: json.RawMessage(`{"ok":true}`)}
	model := &deferredCapturingModel{steps: []deferredScriptStep{{answer: "ok"}}}
	resolver := &stubResolver{definition: auraagent.Definition{
		ID:           "main",
		Name:         "aura",
		Audience:     auraagent.AudienceOwner,
		Instructions: "test",
		Tools:        []string{"read_file", "exec", "mcp_svc"},
		CoreTools:    []string{"mcp_svc_tool_000", "mcp_svc_tool_001", "mcp_svc_tool_002", "mcp_svc_tool_003"},
	}}

	exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil,
		WithAgentResolver(resolver, nil),
		WithBuiltinToolExecutor(builtin),
		WithDeferredDiscovery(DeferredDiscoveryConfig{
			Enabled:            true,
			Threshold:          3,
			MaxHydratedPerTurn: 32,
			AutoHydrateLimit:   5,
		}),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	drainTurn(t, exec, &turn.TurnRequest{
		TurnID:         "turn-empty-deferred",
		SessionID:      "sess-empty-deferred",
		PrincipalID:    "owner-1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Parts:          []runtimeingress.InputPart{{Text: "hi"}},
	})

	if len(model.requests) != 1 {
		t.Fatalf("model calls = %d, want 1", len(model.requests))
	}
	got := declaredToolNames(model.requests[0])
	if slices.Contains(got, auratools.ToolSearchToolName) {
		t.Fatalf("tool_search emitted when authorizedDeferred is empty: %v", got)
	}
	want := []string{"exec", "mcp_svc_tool_000", "mcp_svc_tool_001", "mcp_svc_tool_002", "mcp_svc_tool_003", "read_file"}
	if !slices.Equal(got, want) {
		t.Fatalf("declared tools = %v, want %v", got, want)
	}
}

func TestDeferredDiscoveryConfigAndCatalogGoldens(t *testing.T) {
	t.Parallel()

	t.Run("WithDeferredDiscovery rejects out-of-range settings", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			cfg  DeferredDiscoveryConfig
		}{
			{name: "zero threshold", cfg: DeferredDiscoveryConfig{Enabled: true, Threshold: 0, MaxHydratedPerTurn: 32, AutoHydrateLimit: 5}},
			{name: "excessive threshold", cfg: DeferredDiscoveryConfig{Enabled: true, Threshold: 1001, MaxHydratedPerTurn: 32, AutoHydrateLimit: 5}},
			{name: "zero max hydrated", cfg: DeferredDiscoveryConfig{Enabled: true, Threshold: 24, MaxHydratedPerTurn: 0, AutoHydrateLimit: 0}},
			{name: "negative auto hydrate", cfg: DeferredDiscoveryConfig{Enabled: true, Threshold: 24, MaxHydratedPerTurn: 32, AutoHydrateLimit: -1}},
			{name: "auto hydrate exceeds max hydrated", cfg: DeferredDiscoveryConfig{Enabled: true, Threshold: 24, MaxHydratedPerTurn: 4, AutoHydrateLimit: 5}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				opt := WithDeferredDiscovery(tc.cfg)
				if err := opt(&Executor{}); err == nil {
					t.Fatalf("expected validation error for %+v", tc.cfg)
				}
			})
		}
	})

	t.Run("agent Persona core_tools validation", func(t *testing.T) {
		t.Parallel()
		validCfg := auraagent.Config{
			Definitions: []auraagent.Persona{{
				ID:        "main",
				CoreTools: []string{"read_file", "write_file", "exec", "aura_memory_search"},
			}},
		}
		if err := validCfg.Validate(); err != nil {
			t.Fatalf("valid core_tools rejected: %v", err)
		}

		badCases := []struct {
			name      string
			coreTools []string
		}{
			{name: "duplicate", coreTools: []string{"read_file", "read_file"}},
			{name: "empty entry", coreTools: []string{"read_file", ""}},
			{name: "whitespace padded", coreTools: []string{" read_file "}},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				cfg := auraagent.Config{
					Definitions: []auraagent.Persona{{
						ID:        "main",
						CoreTools: tc.coreTools,
					}},
				}
				if err := cfg.Validate(); err == nil {
					t.Fatalf("expected error for core_tools=%v", tc.coreTools)
				}
			})
		}
	})
}

type stubOpSurface struct {
	desc      string
	lastInput *operation.DescriptionInput
}

func (s *stubOpSurface) Describe(in *operation.DescriptionInput) (string, error) {
	if in != nil {
		copied := *in
		s.lastInput = &copied
	}
	return s.desc, nil
}

func TestDeferredDiscoveryHydratesKBToolsWhenAuthorizedAndOmitsWhenAbsent(t *testing.T) {
	t.Parallel()

	kbDefs := func() []BuiltinToolDefinition {
		defs := syntheticToolDefs(10)
		defs = append(defs,
			BuiltinToolDefinition{
				Name:        auratools.KBSearchToolName,
				Version:     auratools.Version,
				Description: "Search attached knowledge collections",
				Schema:      json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}}}`),
				Risk:        auratools.RiskRead,
			},
			BuiltinToolDefinition{
				Name:        auratools.KBReadToolName,
				Version:     auratools.Version,
				Description: "Read knowledge chunks",
				Schema:      json.RawMessage(`{"type":"object","properties":{"chunk_id":{"type":"string"}}}`),
				Risk:        auratools.RiskRead,
			},
		)
		return defs
	}

	t.Run("kb-enabled turn hydrates kb_search and kb_read on step 1 without tool_search", func(t *testing.T) {
		t.Parallel()
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "sess-kb-core")

		builtin := &fakeBuiltinExecutor{definitions: kbDefs(), output: json.RawMessage(`{"ok":true}`)}
		model := &deferredCapturingModel{steps: []deferredScriptStep{{answer: "ok"}}}
		resolver := &stubResolver{definition: auraagent.Definition{
			ID:           "main",
			Name:         "aura",
			Audience:     auraagent.AudienceOwner,
			Instructions: "test",
			Tools:        []string{"read_file", "exec", "mcp_svc", auratools.KBSearchToolName, auratools.KBReadToolName},
			Knowledge:    []string{"docs"},
		}}

		exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil,
			WithAgentResolver(resolver, nil),
			WithBuiltinToolExecutor(builtin),
			WithDeferredDiscovery(DeferredDiscoveryConfig{
				Enabled:            true,
				Threshold:          5,
				MaxHydratedPerTurn: 32,
				AutoHydrateLimit:   5,
			}),
		)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}

		drainTurn(t, exec, &turn.TurnRequest{
			TurnID:         "turn-kb-core",
			SessionID:      "sess-kb-core",
			PrincipalID:    "owner-1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			Knowledge:      []string{"docs"},
			Parts:          []runtimeingress.InputPart{{Text: "find the spec"}},
		})

		if len(model.requests) != 1 {
			t.Fatalf("model calls = %d, want 1", len(model.requests))
		}
		got := declaredToolNames(model.requests[0])
		if !slices.Contains(got, auratools.KBSearchToolName) || !slices.Contains(got, auratools.KBReadToolName) {
			t.Fatalf("kb tools missing from step-1 core declarations: %v", got)
		}
		flags := declaredCoreFlags(model.requests[0])
		if !flags[auratools.KBSearchToolName] || !flags[auratools.KBReadToolName] {
			t.Fatalf("kb tools core flags = %+v, want both true", flags)
		}
	})

	t.Run("non-kb turn omits kb_search and kb_read", func(t *testing.T) {
		t.Parallel()
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "sess-no-kb")

		builtin := &fakeBuiltinExecutor{definitions: kbDefs(), output: json.RawMessage(`{"ok":true}`)}
		model := &deferredCapturingModel{steps: []deferredScriptStep{{answer: "ok"}}}
		resolver := &stubResolver{definition: auraagent.Definition{
			ID:           "main",
			Name:         "aura",
			Audience:     auraagent.AudienceOwner,
			Instructions: "test",
			Tools:        []string{"read_file", "exec", "mcp_svc"},
		}}

		exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil,
			WithAgentResolver(resolver, nil),
			WithBuiltinToolExecutor(builtin),
			WithDeferredDiscovery(DeferredDiscoveryConfig{
				Enabled:            true,
				Threshold:          5,
				MaxHydratedPerTurn: 32,
				AutoHydrateLimit:   5,
			}),
		)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}

		drainTurn(t, exec, &turn.TurnRequest{
			TurnID:         "turn-no-kb",
			SessionID:      "sess-no-kb",
			PrincipalID:    "owner-1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			Parts:          []runtimeingress.InputPart{{Text: "hello"}},
		})

		if len(model.requests) != 1 {
			t.Fatalf("model calls = %d, want 1", len(model.requests))
		}
		got := declaredToolNames(model.requests[0])
		if slices.Contains(got, auratools.KBSearchToolName) || slices.Contains(got, auratools.KBReadToolName) {
			t.Fatalf("non-kb turn unexpectedly declared kb tools: %v", got)
		}
	})
}
