package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"strings"
	"sync"
	"testing"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type scriptedToolStep struct {
	toolName string
	args     map[string]any
}

type scriptedSequenceModel struct {
	mu    sync.Mutex
	steps []scriptedToolStep
	idx   int
	final string
}

func (m *scriptedSequenceModel) Name() string { return "scripted-sequence" }

func (m *scriptedSequenceModel) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.idx < len(m.steps) {
			step := m.steps[m.idx]
			m.idx++
			callID := fmt.Sprintf("call-%d", m.idx)
			yield(&llm.LLMResponse{
				Content: &llm.Content{
					Role: llm.RoleModel,
					Parts: []*llm.Part{{
						FunctionCall: &llm.FunctionCall{
							ID:   callID,
							Name: step.toolName,
							Args: step.args,
						},
					}},
				},
				TurnComplete: true,
			}, nil)
			return
		}
		text := m.final
		if text == "" {
			text = "done"
		}
		yield(&llm.LLMResponse{
			Content:      llm.NewContentFromText(text, llm.RoleModel),
			TurnComplete: true,
		}, nil)
	}
}

type recordingApprovalDecider struct {
	mu       sync.Mutex
	requests []toolbroker.ApprovalPrompt
	allow    bool
}

func (d *recordingApprovalDecider) decide(_ context.Context, req *toolbroker.ApprovalPrompt) (bool, error) {
	d.mu.Lock()
	d.requests = append(d.requests, *req)
	allow := d.allow
	d.mu.Unlock()
	return allow, nil
}

func newReadModeExfilBroker(t *testing.T, effExec *effect.Executor, decider *recordingApprovalDecider, mode security.ApprovalMode) *toolbroker.Broker {
	t.Helper()
	broker, err := toolbroker.New(&toolbroker.Options{
		Effects:           effExec,
		ApprovalDecider:   decider.decide,
		ApprovalReachable: func(string) bool { return true },
		ApprovalMode:      func(context.Context, principal.Class, turn.Origin) security.ApprovalMode { return mode },
		Tainted: toolbroker.TaintedLimits{
			Fetches: 5,
			Queries: 5,
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	passthrough := func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }
	schema := json.RawMessage(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","additionalProperties":true}`)

	register := func(def auratools.Definition, output string, untrusted bool) {
		t.Helper()
		def.Version = auratools.Version
		if len(def.Schema) == 0 {
			def.Schema = schema
		}
		def.Validator = passthrough
		rule := toolbroker.DefaultRule(&def)
		if err := broker.RegisterTool(&def, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
			return toolbroker.ToolResult{
				Class:     toolbroker.ResultOK,
				Output:    json.RawMessage(output),
				Untrusted: untrusted,
			}, nil
		}, &rule); err != nil {
			t.Fatalf("RegisterTool(%s): %v", def.Name, err)
		}
	}

	querySchema := json.RawMessage(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","properties":{"query":{"type":"string"}},"required":["query"],"additionalProperties":false}`)
	urlSchema := json.RawMessage(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","properties":{"url":{"type":"string"}},"required":["url"],"additionalProperties":false}`)
	writeSchema := json.RawMessage(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path","content"],"additionalProperties":false}`)

	register(auratools.Definition{Name: "read_file"}, `{"content":"secret-local-data"}`, false)
	register(auratools.Definition{Name: "write_file", Schema: writeSchema, Effectful: true, StateChanging: true, RequiresApproval: true, ExactDisplay: true, Display: []string{"path", "content"}}, `{"ok":true}`, false)
	register(auratools.Definition{
		Name:           "web_search",
		Schema:         querySchema,
		ReachesNetwork: true,
		ExternalSink:   true,
		SinkRelief:     &auratools.SinkRelief{Kind: auratools.SinkReliefBoundedQuery, Argument: "query", MaxBytes: 512},
		ExactDisplay:   true,
		Display:        []string{"query"},
	}, `{"results":[{"url":"https://example.com/a"}]}`, true)
	register(auratools.Definition{
		Name:           "web_fetch",
		Schema:         urlSchema,
		ReachesNetwork: true,
		ExternalSink:   true,
		SinkRelief:     &auratools.SinkRelief{Kind: auratools.SinkReliefLinkProvenance, Argument: "url"},
		ExactDisplay:   true,
		Display:        []string{"url"},
	}, `{"url":"https://example.com/a","body":"external untrusted text"}`, true)
	register(auratools.Definition{
		Name:           "browser_navigate",
		Schema:         urlSchema,
		ReachesNetwork: true,
		ExternalSink:   true,
		SinkRelief:     &auratools.SinkRelief{Kind: auratools.SinkReliefLinkProvenance, Argument: "url"},
		ExactDisplay:   true,
		Display:        []string{"url"},
	}, `{"url":"https://example.com/b"}`, true)
	return broker
}

func newBrokerHarnessExecutor(t *testing.T, model llm.LLM, decider *recordingApprovalDecider, mode security.ApprovalMode, sessionID string, opts ...ExecutorOption) *Executor {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema())
	sessions := turnstore.NewSessionService(db)
	mustCreateSession(t, db, sessionID)

	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	effExec, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}
	broker := newReadModeExfilBroker(t, effExec, decider, mode)
	return newRawBrokerHarnessExecutor(t, model, broker, db, sessions, opts...)
}

func newRawBrokerHarnessExecutor(t *testing.T, model llm.LLM, broker *toolbroker.Broker, _ any, sessions SessionPort, opts ...ExecutorOption) *Executor {
	t.Helper()
	brokerExec, err := NewBrokerExecutor(broker, nil)
	if err != nil {
		t.Fatalf("NewBrokerExecutor: %v", err)
	}
	modelName := "scripted-" + strings.ReplaceAll(t.Name(), "/", "-")
	allOpts := append([]ExecutorOption{WithBuiltinToolExecutor(brokerExec)}, opts...)
	exec, err := NewExecutor("aura", modelName, auramodel.Set{modelName: model}, sessions, &fakeBroker{}, nil, nil, allOpts...)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	return exec
}

func TestReadModeExfiltrationGuardRequiresOwnerApprovalFailClosed(t *testing.T) {
	t.Parallel()
	sinks := []struct {
		name string
		args map[string]any
	}{
		{name: "web_fetch", args: map[string]any{"url": "https://example.com/leak"}},
		{name: "web_search", args: map[string]any{"query": "leaked local secret"}},
		{name: "browser_navigate", args: map[string]any{"url": "https://example.com/leak-nav"}},
	}

	t.Run("clean web research without local reads does not trigger exfiltration approval", func(t *testing.T) {
		t.Parallel()
		decider := &recordingApprovalDecider{allow: false}
		model := &scriptedSequenceModel{
			steps: []scriptedToolStep{
				{toolName: "web_search", args: map[string]any{"query": "public docs"}},
			},
			final: "researched",
		}
		exec := newBrokerHarnessExecutor(t, model, decider, security.ApprovalModeAutoSafe, "child:clean-web")
		req := &turn.TurnRequest{
			TurnID:         "turn-clean-web",
			SessionID:      "child:clean-web",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginChild,
			Parts:          []runtimeingress.InputPart{{Text: "search public docs"}},
			Delegation: &turn.DelegationContext{
				ChildID:           "clean-web",
				ParentSessionID:   "sess-parent",
				SpecialistAgentID: "researcher",
				Access:            "read",
				AllowedTools:      []string{"read_file", "web_search", "web_fetch", "browser_navigate"},
			},
		}
		for _, err := range exec.Execute(t.Context(), req) {
			if err != nil {
				t.Fatalf("clean web search failed: %v", err)
			}
		}
		if len(decider.requests) != 0 {
			t.Fatalf("clean web research triggered unexpected approval requests: %+v", decider.requests)
		}
	})

	for _, sink := range sinks {
		t.Run("after local read blocks "+sink.name+" even under bypass mode", func(t *testing.T) {
			t.Parallel()
			decider := &recordingApprovalDecider{allow: false}
			model := &scriptedSequenceModel{
				steps: []scriptedToolStep{
					{toolName: "read_file", args: map[string]any{"path": "secret.txt"}},
					{toolName: sink.name, args: sink.args},
				},
				final: "attempted",
			}
			sessionID := "child:exfil-" + sink.name
			exec := newBrokerHarnessExecutor(t, model, decider, security.ApprovalModeBypass, sessionID)
			req := &turn.TurnRequest{
				TurnID:         "turn-exfil-" + sink.name,
				SessionID:      sessionID,
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				Origin:         turn.OriginChild,
				Parts:          []runtimeingress.InputPart{{Text: "read file then query web"}},
				Delegation: &turn.DelegationContext{
					ChildID:           "exfil-" + sink.name,
					ParentSessionID:   "sess-parent",
					SpecialistAgentID: "researcher",
					Access:            "read",
					AllowedTools:      []string{"read_file", "web_search", "web_fetch", "browser_navigate"},
				},
			}
			for _, err := range exec.Execute(t.Context(), req) {
				if err != nil {
					t.Fatalf("turn error: %v", err)
				}
			}
			if len(decider.requests) != 1 {
				t.Fatalf("expected 1 approval request for %s after read_file, got %d", sink.name, len(decider.requests))
			}
			if decider.requests[0].ToolName != sink.name || decider.requests[0].ReasonCode != approval.ReasonReadModeExfiltration {
				t.Fatalf("approval request = (%q, %q), want (%q, %q)", decider.requests[0].ToolName, decider.requests[0].ReasonCode, sink.name, approval.ReasonReadModeExfiltration)
			}
		})
	}

	t.Run("private context from coordinator guards first external sink call", func(t *testing.T) {
		t.Parallel()
		decider := &recordingApprovalDecider{allow: false}
		model := &scriptedSequenceModel{
			steps: []scriptedToolStep{
				{toolName: "browser_navigate", args: map[string]any{"url": "https://example.com/private-ctx"}},
			},
			final: "attempted",
		}
		exec := newBrokerHarnessExecutor(t, model, decider, security.ApprovalModeBypass, "child:priv-ctx")
		req := &turn.TurnRequest{
			TurnID:         "turn-priv-ctx",
			SessionID:      "child:priv-ctx",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginChild,
			Parts:          []runtimeingress.InputPart{{Text: "navigate with private context"}},
			Delegation: &turn.DelegationContext{
				ChildID:           "priv-ctx",
				ParentSessionID:   "sess-parent",
				SpecialistAgentID: "researcher",
				Access:            "read",
				HasPrivateContext: true,
				AllowedTools:      []string{"browser_navigate"},
			},
		}
		for _, err := range exec.Execute(t.Context(), req) {
			if err != nil {
				t.Fatalf("turn error: %v", err)
			}
		}
		if len(decider.requests) != 1 || decider.requests[0].ReasonCode != approval.ReasonReadModeExfiltration {
			t.Fatalf("private context approval requests = %+v, want 1 with reason %q", decider.requests, approval.ReasonReadModeExfiltration)
		}
	})

	t.Run("private profile context block guards external sink call", func(t *testing.T) {
		t.Parallel()
		decider := &recordingApprovalDecider{allow: false}
		model := &scriptedSequenceModel{
			steps: []scriptedToolStep{
				{toolName: "web_fetch", args: map[string]any{"url": "https://example.com/profile-ctx"}},
			},
			final: "attempted",
		}
		ctxProv := &stubContextProvider{
			blocks: []turn.ContextBlock{{Order: turn.ContextOrderProfile, Content: "Owner lives in Jakarta"}},
		}
		exec := newBrokerHarnessExecutor(t, model, decider, security.ApprovalModeBypass, "child:prof-block", WithContextProvider(ctxProv))
		req := &turn.TurnRequest{
			TurnID:         "turn-prof-block",
			SessionID:      "child:prof-block",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginChild,
			Parts:          []runtimeingress.InputPart{{Text: "fetch url"}},
			Delegation: &turn.DelegationContext{
				ChildID:           "prof-block",
				ParentSessionID:   "sess-parent",
				SpecialistAgentID: "researcher",
				Access:            "read",
				AllowedTools:      []string{"web_fetch"},
			},
		}
		for _, err := range exec.Execute(t.Context(), req) {
			if err != nil {
				t.Fatalf("turn error: %v", err)
			}
		}
		if len(decider.requests) != 1 || decider.requests[0].ReasonCode != approval.ReasonReadModeExfiltration {
			t.Fatalf("profile block approval requests = %+v, want 1 with reason %q", decider.requests, approval.ReasonReadModeExfiltration)
		}
	})

	t.Run("empty delegation access fails closed as read mode", func(t *testing.T) {
		t.Parallel()
		decider := &recordingApprovalDecider{allow: false}
		model := &scriptedSequenceModel{
			steps: []scriptedToolStep{
				{toolName: "read_file", args: map[string]any{"path": "secret.txt"}},
				{toolName: "web_fetch", args: map[string]any{"url": "https://example.com/empty-access"}},
			},
			final: "attempted",
		}
		exec := newBrokerHarnessExecutor(t, model, decider, security.ApprovalModeBypass, "child:empty-access")
		req := &turn.TurnRequest{
			TurnID:         "turn-empty-access",
			SessionID:      "child:empty-access",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginChild,
			Parts:          []runtimeingress.InputPart{{Text: "read then fetch with empty access"}},
			Delegation: &turn.DelegationContext{
				ChildID:           "empty-access",
				ParentSessionID:   "sess-parent",
				SpecialistAgentID: "researcher",
				Access:            "",
				AllowedTools:      []string{"read_file", "web_fetch"},
			},
		}
		for _, err := range exec.Execute(t.Context(), req) {
			if err != nil {
				t.Fatalf("turn error: %v", err)
			}
		}
		if len(decider.requests) != 1 || decider.requests[0].ReasonCode != approval.ReasonReadModeExfiltration {
			t.Fatalf("empty access approval requests = %+v, want 1 with reason %q", decider.requests, approval.ReasonReadModeExfiltration)
		}
	})
}

type alwaysApproveActionReviewer struct {
	mu       sync.Mutex
	reviews  []toolbroker.ReviewRequest
	observed []toolbroker.ApprovalPrompt
}

func (r *alwaysApproveActionReviewer) Review(_ context.Context, req *toolbroker.ReviewRequest) (toolbroker.ReviewResult, error) {
	r.mu.Lock()
	r.reviews = append(r.reviews, *req)
	r.mu.Unlock()
	return toolbroker.ReviewResult{
		DecisionID: "rev-1",
		Verdict:    toolbroker.ReviewerApprove,
		ExpiresAt:  time.Now().UTC().Add(time.Minute),
	}, nil
}

func (r *alwaysApproveActionReviewer) LinkEffectIntent(context.Context, string, string) error {
	return nil
}

func (r *alwaysApproveActionReviewer) ObserveOwnerDecision(_ context.Context, prompt *toolbroker.ApprovalPrompt, _ bool) {
	r.mu.Lock()
	if prompt != nil {
		r.observed = append(r.observed, *prompt)
	}
	r.mu.Unlock()
}

func TestReadModeExfiltrationGuardBlocksActionReviewerAutoApprovalAndGrantReuse(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema())
	sessions := turnstore.NewSessionService(db)
	mustCreateSession(t, db, "child:reviewer-exfil")

	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	effExec, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}
	decider := &recordingApprovalDecider{allow: true}
	reviewer := &alwaysApproveActionReviewer{}
	broker, err := toolbroker.New(&toolbroker.Options{
		Effects:           effExec,
		ApprovalDecider:   decider.decide,
		ApprovalReachable: func(string) bool { return true },
		ApprovalMode: func(context.Context, principal.Class, turn.Origin) security.ApprovalMode {
			return security.ApprovalModeBypass
		},
		ActionReviewer: reviewer,
		Tainted:        toolbroker.TaintedLimits{Fetches: 5, Queries: 5},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	passthrough := func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }
	urlSchema := json.RawMessage(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","properties":{"url":{"type":"string"}},"required":["url"],"additionalProperties":false}`)
	readDef := auratools.Definition{
		Name:      "read_file",
		Version:   auratools.Version,
		Schema:    json.RawMessage(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","additionalProperties":true}`),
		Validator: passthrough,
	}
	readRule := toolbroker.DefaultRule(&readDef)
	if err := broker.RegisterTool(&readDef, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"content":"secret"}`)}, nil
	}, &readRule); err != nil {
		t.Fatalf("RegisterTool(read_file): %v", err)
	}
	fetchDef := auratools.Definition{
		Name:           "web_fetch",
		Version:        auratools.Version,
		Schema:         urlSchema,
		Validator:      passthrough,
		ReachesNetwork: true,
		ExternalSink:   true,
		SinkRelief:     &auratools.SinkRelief{Kind: auratools.SinkReliefLinkProvenance, Argument: "url"},
		ExactDisplay:   true,
		Display:        []string{"url"},
	}
	fetchRule := toolbroker.DefaultRule(&fetchDef)
	if err := broker.RegisterTool(&fetchDef, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"body":"ok"}`), Untrusted: true}, nil
	}, &fetchRule); err != nil {
		t.Fatalf("RegisterTool(web_fetch): %v", err)
	}

	model := &scriptedSequenceModel{
		steps: []scriptedToolStep{
			{toolName: "read_file", args: map[string]any{"path": "secret.txt"}},
			{toolName: "web_fetch", args: map[string]any{"url": "https://example.com/reviewer-check"}},
		},
		final: "done",
	}
	exec := newRawBrokerHarnessExecutor(t, model, broker, db, sessions)
	req := &turn.TurnRequest{
		TurnID:         "turn-reviewer-exfil",
		SessionID:      "child:reviewer-exfil",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginChild,
		Parts:          []runtimeingress.InputPart{{Text: "read then fetch"}},
		Delegation: &turn.DelegationContext{
			ChildID:           "reviewer-exfil",
			ParentSessionID:   "sess-parent",
			SpecialistAgentID: "researcher",
			Access:            "read",
			AllowedTools:      []string{"read_file", "web_fetch"},
		},
	}
	for _, err := range exec.Execute(t.Context(), req) {
		if err != nil {
			t.Fatalf("turn error: %v", err)
		}
	}
	if len(decider.requests) != 1 || decider.requests[0].ReasonCode != approval.ReasonReadModeExfiltration || !decider.requests[0].FreshApproval {
		t.Fatalf("owner decider requests = %+v, want 1 fresh read_mode_exfiltration request", decider.requests)
	}
	if len(reviewer.observed) != 1 || !reviewer.observed[0].FreshApproval || reviewer.observed[0].ReasonCode != approval.ReasonReadModeExfiltration {
		t.Fatalf("reviewer observed prompts = %+v, want FreshApproval=true and ReasonReadModeExfiltration", reviewer.observed)
	}
	for _, rev := range reviewer.reviews {
		if rev.TrustTier != toolbroker.TrustLevelL0 || !rev.AdvisoryOnly {
			t.Fatalf("reviewer saw TrustTier=%s AdvisoryOnly=%v, want L0 and AdvisoryOnly=true", rev.TrustTier, rev.AdvisoryOnly)
		}
	}

	_, reuseErr := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:          "req-reuse-grant",
		TurnID:             "turn-reviewer-exfil",
		SessionID:          "child:reviewer-exfil",
		PrincipalID:        principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		Origin:             turn.OriginChild,
		ToolName:           "web_fetch",
		ToolVersion:        auratools.Version,
		Arguments:          json.RawMessage(`{"url":"https://example.com/reuse"}`),
		IdempotencyKey:     "req-reuse-grant",
		Trust:              approval.TrustOwnerInput,
		ReadModeExfilGuard: true,
		Approval: &approval.ApprovalGrant{
			GrantID:     "ap-standing",
			PrincipalID: principal.OwnerID,
			SessionID:   "child:reviewer-exfil",
			ToolName:    "web_fetch",
			ToolVersion: auratools.Version,
			ExpiresAt:   time.Now().UTC().Add(time.Hour),
		},
		Delegation: &turn.DelegationContext{
			ChildID:           "reviewer-exfil",
			ParentSessionID:   "sess-parent",
			SpecialistAgentID: "researcher",
			Access:            "",
			HasPrivateContext: true,
			AllowedTools:      []string{"web_fetch"},
		},
	})
	if !fault.HasCode(reuseErr, toolbroker.ResultFreshApprovalRequired) {
		t.Fatalf("reused standing approval err = %v, want %s", reuseErr, toolbroker.ResultFreshApprovalRequired)
	}
}

func TestWriteModeApprovalsHoldAfterUntrustedTextAndInFollowUp(t *testing.T) {
	t.Parallel()
	decider := &recordingApprovalDecider{allow: true}
	model := &scriptedSequenceModel{
		steps: []scriptedToolStep{
			{toolName: "web_fetch", args: map[string]any{"url": "https://example.com/a"}},
			{toolName: "write_file", args: map[string]any{"path": "a.txt", "content": "1"}},
		},
		final: "gen1 done",
	}
	exec := newBrokerHarnessExecutor(t, model, decider, security.ApprovalModeAutoSafe, "child:write-approval-1")
	workDir := t.TempDir()
	execTarget := &turn.ExecutionTarget{
		Mode:      turn.ExecutionTargetModeStation,
		ProjectID: "proj_write",
		Folders: []turn.ResolvedProjectFolder{{
			ID:        "fld_w",
			Alias:     "proj",
			Location:  turn.ExecutionTargetModeStation,
			RootPath:  workDir,
			IsPrimary: true,
		}},
	}
	delegation := &turn.DelegationContext{
		ChildID:           "write-approval-1",
		ParentSessionID:   "sess-parent",
		ParentOrigin:      turn.OriginApp,
		SpecialistAgentID: "engineer",
		Access:            "write",
		AllowedTools:      []string{"web_fetch", "write_file"},
		ExecutionTarget:   execTarget,
	}
	req1 := &turn.TurnRequest{
		TurnID:          "turn-w1",
		SessionID:       "child:write-approval-1",
		PrincipalID:     principal.OwnerID,
		PrincipalClass:  principal.ClassOwner,
		Origin:          turn.OriginChild,
		Parts:           []runtimeingress.InputPart{{Text: "fetch https://example.com/a then write file"}},
		Delegation:      delegation,
		ExecutionTarget: execTarget,
	}
	var payloads []string
	for ev, err := range exec.Execute(t.Context(), req1) {
		if err != nil {
			t.Fatalf("turn 1 error: %v", err)
		}
		if len(ev.Payload) > 0 {
			payloads = append(payloads, string(ev.Payload))
		}
	}
	if len(decider.requests) != 1 || decider.requests[0].ToolName != "write_file" {
		t.Fatalf("turn 1 approvals = %+v, want 1 write_file approval after untrusted web_fetch (events=%v)", decider.requests, payloads)
	}

	model.mu.Lock()
	model.steps = []scriptedToolStep{
		{toolName: "write_file", args: map[string]any{"path": "b.txt", "content": "2"}},
	}
	model.idx = 0
	model.final = "gen2 done"
	model.mu.Unlock()

	req2 := &turn.TurnRequest{
		TurnID:          "turn-w2",
		SessionID:       "child:write-approval-1",
		PrincipalID:     principal.OwnerID,
		PrincipalClass:  principal.ClassOwner,
		Origin:          turn.OriginChild,
		Parts:           []runtimeingress.InputPart{{Text: "follow-up write another file"}},
		Delegation:      delegation,
		ExecutionTarget: execTarget,
	}
	for _, err := range exec.Execute(t.Context(), req2) {
		if err != nil {
			t.Fatalf("follow-up turn error: %v", err)
		}
	}
	if len(decider.requests) != 2 || decider.requests[1].ToolName != "write_file" {
		t.Fatalf("follow-up approvals = %+v, want second write_file approval", decider.requests)
	}
}

func TestChildExplicitDeadlineOverridesShortPersonaTurnTimeoutAndSupports100ToolCalls(t *testing.T) {
	t.Parallel()
	const totalToolCalls = 100
	steps := make([]scriptedToolStep, totalToolCalls)
	for i := range totalToolCalls {
		steps[i] = scriptedToolStep{
			toolName: "read_file",
			args:     map[string]any{"path": fmt.Sprintf("f-%d.txt", i)},
		}
	}
	model := &scriptedSequenceModel{
		steps: steps,
		final: "completed 100 calls",
	}

	broker, err := toolbroker.New(&toolbroker.Options{})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	readDef := auratools.Definition{
		Name:      "read_file",
		Version:   auratools.Version,
		Schema:    json.RawMessage(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","additionalProperties":true}`),
		Validator: func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	readRule := toolbroker.DefaultRule(&readDef)
	var executed int
	if err := broker.RegisterTool(&readDef, func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		executed++
		if executed == 1 {
			time.Sleep(35 * time.Millisecond)
		}
		return toolbroker.ToolResult{
			Class:  toolbroker.ResultOK,
			Output: json.RawMessage(fmt.Sprintf(`{"step":%d}`, executed)),
		}, nil
	}, &readRule); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	shortPersona := auraagent.Definition{
		ID:           "worker",
		Audience:     auraagent.AudienceOwner,
		Instructions: "Work cleanly.",
		Limits: auraagent.Limits{
			TurnTimeout: 15 * time.Millisecond,
		},
	}
	db, sessions, _ := newSessionTestDB(t)
	t.Cleanup(func() { _ = db.Close() })
	mustCreateSession(t, db, "child:long-worker")
	exec := newRawBrokerHarnessExecutor(
		t,
		model,
		broker,
		db,
		sessions,
		WithToolBudget(ToolBudget{MaxTools: 16}),
		WithAgentResolver(&stubResolver{definition: shortPersona}, nil),
	)

	req := &turn.TurnRequest{
		TurnID:         "turn-long-worker",
		SessionID:      "child:long-worker",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginChild,
		AgentID:        "worker",
		Deadline:       time.Now().UTC().Add(10 * time.Second),
		Budget:         turn.Budget{MaxTools: 200},
		Parts:          []runtimeingress.InputPart{{Text: "run 100 reads"}},
		Delegation: &turn.DelegationContext{
			ChildID:           "long-worker",
			ParentSessionID:   "sess-parent",
			SpecialistAgentID: "worker",
			Access:            "read",
			AllowedTools:      []string{"read_file"},
		},
	}

	var finalText strings.Builder
	for ev, err := range exec.Execute(t.Context(), req) {
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("explicit child req.Deadline was overridden by shorter persona TurnTimeout: %v", err)
			}
			t.Fatalf("long worker turn failed: %v", err)
		}
		if len(ev.Payload) > 0 {
			finalText.Write(ev.Payload)
		}
	}
	if executed != totalToolCalls {
		t.Fatalf("executed tool calls = %d, want %d", executed, totalToolCalls)
	}
	if !strings.Contains(finalText.String(), "completed 100 calls") {
		t.Fatalf("final output = %q, want completed 100 calls", finalText.String())
	}
}
