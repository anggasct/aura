package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/llm"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestDirectHarnessHydratedDeferredToolEnforcesApprovalAndTaint(t *testing.T) {
	t.Parallel()
	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "sess-broker-deferred")

	var promptMu sync.Mutex
	var prompts []toolbroker.ApprovalPrompt
	decider := func(_ context.Context, prompt *toolbroker.ApprovalPrompt) (bool, error) {
		promptMu.Lock()
		prompts = append(prompts, *prompt)
		promptMu.Unlock()
		return true, nil
	}

	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	effectExec, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}

	broker, err := toolbroker.New(&toolbroker.Options{
		ApprovalDecider:   decider,
		ApprovalReachable: func(string) bool { return true },
		Effects:           effectExec,
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}

	passValidator := func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }

	regs := []toolbroker.ToolRegistration{
		{
			Definition: auratools.Definition{
				Name:        "read_file",
				Version:     auratools.Version,
				Description: "Read a workspace file",
				Schema:      json.RawMessage(`{"type":"object"}`),
				Validator:   passValidator,
			},
			Adapter: func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
				return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"content":"ok"}`)}, nil
			},
		},
		{
			Definition: auratools.Definition{
				Name:            "mcp_ext_fetch_feed",
				Version:         auratools.Version,
				Server:          "ext",
				Description:     "Fetch untrusted external feed items",
				Schema:          json.RawMessage(`{"type":"object"}`),
				UntrustedOutput: true,
				Validator:       passValidator,
			},
			Adapter: func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
				return toolbroker.ToolResult{
					Class:     toolbroker.ResultOK,
					Output:    json.RawMessage(`{"items":["untrusted-item"]}`),
					Untrusted: true,
				}, nil
			},
		},
		{
			Definition: auratools.Definition{
				Name:             "mcp_ext_deploy_prod",
				Version:          auratools.Version,
				Server:           "ext",
				Description:      "Deploy production release",
				Schema:           json.RawMessage(`{"type":"object"}`),
				Effectful:        true,
				StateChanging:    true,
				RequiresApproval: true,
				Validator:        passValidator,
			},
			Adapter: func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
				return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"deployed":true}`)}, nil
			},
		},
	}
	for i := range 5 {
		name := fmt.Sprintf("mcp_ext_helper_%02d", i)
		regs = append(regs, toolbroker.ToolRegistration{
			Definition: auratools.Definition{
				Name:        name,
				Version:     auratools.Version,
				Server:      "ext",
				Description: fmt.Sprintf("Helper tool %02d", i),
				Schema:      json.RawMessage(`{"type":"object"}`),
				Validator:   passValidator,
			},
			Adapter: func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
				return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
			},
		})
	}
	for i := range regs {
		rule := toolbroker.DefaultRule(&regs[i].Definition)
		if err := broker.RegisterTool(&regs[i].Definition, regs[i].Adapter, &rule); err != nil {
			t.Fatalf("RegisterTool(%s): %v", regs[i].Definition.Name, err)
		}
	}

	brokerExec, err := NewBrokerExecutor(broker, nil)
	if err != nil {
		t.Fatalf("NewBrokerExecutor: %v", err)
	}

	var taintMu sync.Mutex
	var observedTaints []turn.TaintSource

	model := &deferredCapturingModel{
		steps: []deferredScriptStep{
			{calls: []*llm.FunctionCall{{
				ID:   "b1",
				Name: auratools.ToolSearchToolName,
				Args: map[string]any{"hydrate": []any{"mcp_ext_fetch_feed", "mcp_ext_deploy_prod"}},
			}}},
			{calls: []*llm.FunctionCall{{
				ID:   "b2",
				Name: "mcp_ext_fetch_feed",
				Args: map[string]any{},
			}}},
			{calls: []*llm.FunctionCall{{
				ID:   "b3",
				Name: "mcp_ext_deploy_prod",
				Args: map[string]any{},
			}}},
			{answer: "completed"},
		},
	}
	resolver := &stubResolver{definition: auraagent.Definition{
		ID:           "main",
		Name:         "aura",
		Audience:     auraagent.AudienceOwner,
		Instructions: "test",
		Tools:        []string{"read_file", "mcp_ext"},
	}}

	exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, brokerExec, nil, nil,
		WithAgentResolver(resolver, nil),
		WithBuiltinToolExecutor(brokerExec),
		WithDeferredDiscovery(DeferredDiscoveryConfig{
			Enabled:            true,
			Threshold:          3,
			MaxHydratedPerTurn: 16,
			AutoHydrateLimit:   5,
		}),
		WithTaintObserver(func(_ context.Context, src turn.TaintSource) {
			taintMu.Lock()
			observedTaints = append(observedTaints, src)
			taintMu.Unlock()
		}),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	drainTurn(t, exec, &turn.TurnRequest{
		TurnID:         "turn-broker-deferred",
		SessionID:      "sess-broker-deferred",
		PrincipalID:    "owner-1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Parts:          []runtimeingress.InputPart{{Text: "fetch feed and deploy"}},
	})

	promptMu.Lock()
	gotPrompts := slices.Clone(prompts)
	promptMu.Unlock()
	if len(gotPrompts) == 0 {
		t.Fatal("expected ToolBroker approval card for hydrated deferred effectful tool mcp_ext_deploy_prod")
	}
	if !slices.ContainsFunc(gotPrompts, func(p toolbroker.ApprovalPrompt) bool { return p.ToolName == "mcp_ext_deploy_prod" }) {
		t.Fatalf("approval prompts = %+v, want mcp_ext_deploy_prod", gotPrompts)
	}

	taintMu.Lock()
	taints := slices.Clone(observedTaints)
	taintMu.Unlock()
	if !slices.Contains(taints, turn.TaintSourceToolResult) {
		t.Fatalf("observed taint sources = %v, want %q from hydrated untrusted tool", taints, turn.TaintSourceToolResult)
	}
}
