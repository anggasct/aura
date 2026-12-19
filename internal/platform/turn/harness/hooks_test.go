package harness

import (
	"context"
	"encoding/json"
	"iter"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/hooks"
	"github.com/anggasct/aura/internal/platform/llm"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type scriptedHookModel struct {
	steps    []*llm.LLMResponse
	requests []*llm.LLMRequest
	idx      int
}

func (m *scriptedHookModel) Name() string { return "scripted-hook-model" }

func (m *scriptedHookModel) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		m.requests = append(m.requests, req)
		if m.idx >= len(m.steps) {
			yield(&llm.LLMResponse{
				Content:      llm.NewContentFromText("done", llm.RoleModel),
				TurnComplete: true,
			}, nil)
			return
		}
		resp := m.steps[m.idx]
		m.idx++
		yield(resp, nil)
	}
}

type stubHookEvaluator struct {
	maxStopRetries int
	preMatch       bool
	postMatch      bool
	stopMatch      bool

	preCalls  atomic.Int32
	postCalls atomic.Int32
	stopCalls atomic.Int32

	preFn  func(context.Context, *hooks.PreToolInput) (hooks.PreToolDecision, []hooks.EvaluationRecord, error)
	postFn func(context.Context, *hooks.PostToolInput) (hooks.PostToolDecision, []hooks.EvaluationRecord, error)
	stopFn func(context.Context, *hooks.StopInput) (hooks.StopDecision, []hooks.EvaluationRecord, error)
}

func (s *stubHookEvaluator) MaxStopRetries() int { return s.maxStopRetries }

func (s *stubHookEvaluator) HasMatchingPreTool(*hooks.PreToolInput) bool { return s.preMatch }

func (s *stubHookEvaluator) HasMatchingPostTool(*hooks.PostToolInput) bool { return s.postMatch }

func (s *stubHookEvaluator) HasMatchingStop(in *hooks.StopInput) bool {
	if !s.stopMatch {
		return false
	}
	return in.Mutated
}

func (s *stubHookEvaluator) EvaluatePreTool(ctx context.Context, in *hooks.PreToolInput) (hooks.PreToolDecision, []hooks.EvaluationRecord, error) {
	s.preCalls.Add(1)
	if s.preFn != nil {
		return s.preFn(ctx, in)
	}
	return hooks.PreToolDecision{Decision: hooks.DecisionAllow}, nil, nil
}

func (s *stubHookEvaluator) EvaluatePostTool(ctx context.Context, in *hooks.PostToolInput) (hooks.PostToolDecision, []hooks.EvaluationRecord, error) {
	s.postCalls.Add(1)
	if s.postFn != nil {
		return s.postFn(ctx, in)
	}
	return hooks.PostToolDecision{}, nil, nil
}

func (s *stubHookEvaluator) EvaluateStop(ctx context.Context, in *hooks.StopInput) (hooks.StopDecision, []hooks.EvaluationRecord, error) {
	s.stopCalls.Add(1)
	if s.stopFn != nil {
		return s.stopFn(ctx, in)
	}
	return hooks.StopDecision{Decision: hooks.DecisionAllow}, nil, nil
}

func newHookTurnRequest(sessionID, turnID string) *turn.TurnRequest {
	return &turn.TurnRequest{
		SessionID:      sessionID,
		TurnID:         turnID,
		PrincipalID:    "owner-1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Parts:          []runtimeingress.InputPart{{Text: "apply change"}},
	}
}

func collectHookTurnEvents(ctx context.Context, t *testing.T, exec *Executor, req *turn.TurnRequest) []turn.Event {
	t.Helper()
	var events []turn.Event
	for ev, err := range exec.Execute(ctx, req) {
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		events = append(events, ev)
	}
	return events
}

func TestPreToolUseDenyAndRequireApproval(t *testing.T) {
	t.Parallel()

	eng, err := hooks.NewEngine(&hooks.EngineConfig{
		Config: hooks.Config{
			Enabled:        true,
			MaxStopRetries: 2,
			DefaultTimeout: configkit.Duration(5 * time.Second),
			Rules: []hooks.Rule{
				{
					ID:    "deny-prod",
					Event: hooks.EventPreToolUse,
					Mode:  hooks.ModeBuiltinGuard,
					Match: hooks.Matcher{Tools: []string{"write_file"}},
					Guard: &hooks.BuiltinGuard{
						Action:        hooks.DecisionDeny,
						DenyPathGlobs: []string{"deploy/prod/**"},
						Reason:        "prod manifests are locked",
					},
				},
				{
					ID:    "approve-staging",
					Event: hooks.EventPreToolUse,
					Mode:  hooks.ModeBuiltinGuard,
					Match: hooks.Matcher{Tools: []string{"write_file"}},
					Guard: &hooks.BuiltinGuard{
						Action:        hooks.DecisionRequireApproval,
						DenyPathGlobs: []string{"deploy/staging/**"},
						Reason:        "staging edits require approval",
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("hooks.NewEngine: %v", err)
	}

	builtins := &fakeBuiltinExecutor{
		definitions: []BuiltinToolDefinition{
			{Name: "write_file", Version: tools.Version, Risk: tools.RiskChange, StateChanging: true, Schema: json.RawMessage(`{"type":"object"}`)},
		},
		output: json.RawMessage(`{"written":true}`),
	}

	model := &scriptedHookModel{
		steps: []*llm.LLMResponse{
			{
				Content: &llm.Content{
					Role: llm.RoleModel,
					Parts: []*llm.Part{
						{FunctionCall: &llm.FunctionCall{ID: "call-deny", Name: "write_file", Args: map[string]any{"path": "deploy/prod/app.yaml"}}},
						{FunctionCall: &llm.FunctionCall{ID: "call-approve", Name: "write_file", Args: map[string]any{"path": "deploy/staging/app.yaml"}}},
					},
				},
				TurnComplete: true,
			},
			{
				Content:      llm.NewContentFromText("handled both calls", llm.RoleModel),
				TurnComplete: true,
			},
		},
	}

	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "sess-pre-1")
	exec, err := NewExecutor(
		"aura",
		model.Name(),
		auramodel.Set{model.Name(): model},
		sessions,
		&fakeBroker{},
		nil,
		nil,
		WithBuiltinToolExecutor(builtins),
		WithHooks(eng),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	events := collectHookTurnEvents(t.Context(), t, exec, newHookTurnRequest("sess-pre-1", "turn-pre-1"))

	if len(builtins.requests) != 1 {
		t.Fatalf("builtin adapter calls = %d, want 1 (denied call must not reach adapter)", len(builtins.requests))
	}
	if !strings.Contains(string(builtins.requests[0].Arguments), "deploy/staging/app.yaml") {
		t.Fatalf("adapter Arguments = %s, want deploy/staging/app.yaml", string(builtins.requests[0].Arguments))
	}
	if builtins.requests[0].ForceApprovalReason != "staging edits require approval" {
		t.Fatalf("ForceApprovalReason = %q, want staging edits require approval", builtins.requests[0].ForceApprovalReason)
	}

	foundBlocked := false
	hookEvents := 0
	for i := range events {
		if events[i].Kind == turn.EventKindHookEvaluated {
			hookEvents++
		}
		if events[i].Kind == turnstore.EventKindMessage && strings.Contains(string(events[i].Payload), `"blocked_by_hook":"deny-prod"`) {
			foundBlocked = true
		}
	}
	if !foundBlocked {
		t.Fatalf("expected FunctionResponse with blocked_by_hook=deny-prod")
	}
	if hookEvents < 2 {
		t.Fatalf("hook.evaluated.v1 events = %d, want >= 2", hookEvents)
	}
}

func TestPostToolUseAttachesDiagnosticsAndFailOpenContinues(t *testing.T) {
	t.Parallel()

	t.Run("real engine skips non-matching tool and fail_open script failure does not abort turn", func(t *testing.T) {
		t.Parallel()
		eng, err := hooks.NewEngine(&hooks.EngineConfig{
			Config: hooks.Config{
				Enabled:        true,
				MaxStopRetries: 2,
				DefaultTimeout: configkit.Duration(5 * time.Second),
				Rules: []hooks.Rule{
					{
						ID:            "fail-open-linter",
						Event:         hooks.EventPostToolUse,
						Mode:          hooks.ModeScript,
						Match:         hooks.Matcher{Tools: []string{"edit_file"}},
						FailurePolicy: hooks.FailureOpen,
						Script: &hooks.ScriptSpec{
							Path:   "/nonexistent/linter-missing.sh",
							SHA256: strings.Repeat("a", 64),
						},
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("hooks.NewEngine: %v", err)
		}
		builtins := &fakeBuiltinExecutor{
			definitions: []BuiltinToolDefinition{
				{Name: "read_file", Version: tools.Version, Risk: tools.RiskRead, Schema: json.RawMessage(`{"type":"object"}`)},
				{Name: "edit_file", Version: tools.Version, Risk: tools.RiskChange, StateChanging: true, Schema: json.RawMessage(`{"type":"object"}`)},
			},
			output: json.RawMessage(`{"ok":true}`),
		}
		model := &scriptedHookModel{
			steps: []*llm.LLMResponse{
				{
					Content: &llm.Content{
						Role: llm.RoleModel,
						Parts: []*llm.Part{
							{FunctionCall: &llm.FunctionCall{ID: "c-read", Name: "read_file", Args: map[string]any{"path": "main.go"}}},
							{FunctionCall: &llm.FunctionCall{ID: "c-edit", Name: "edit_file", Args: map[string]any{"path": "main.go"}}},
						},
					},
					TurnComplete: true,
				},
				{Content: llm.NewContentFromText("turn completed despite fail_open linter", llm.RoleModel), TurnComplete: true},
			},
		}
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "sess-post-failopen")
		exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil, WithBuiltinToolExecutor(builtins), WithHooks(eng))
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		events := collectHookTurnEvents(t.Context(), t, exec, newHookTurnRequest("sess-post-failopen", "turn-post-failopen"))
		hookEvalCount := 0
		sawFailOpenError := false
		for i := range events {
			if events[i].Kind == turn.EventKindHookEvaluated {
				hookEvalCount++
				if strings.Contains(string(events[i].Payload), `"error_code":"script_unavailable"`) && strings.Contains(string(events[i].Payload), `"tool_name":"edit_file"`) {
					sawFailOpenError = true
				}
			}
		}
		if hookEvalCount != 1 {
			t.Fatalf("hook.evaluated.v1 count = %d, want 1 (read_file must not match)", hookEvalCount)
		}
		if !sawFailOpenError {
			t.Fatalf("expected fail_open script_unavailable audit event for edit_file")
		}
	})

	t.Run("attaches bounded hook_diagnostics onto FunctionResponse", func(t *testing.T) {
		t.Parallel()
		eval := &stubHookEvaluator{
			postMatch: true,
			postFn: func(_ context.Context, in *hooks.PostToolInput) (hooks.PostToolDecision, []hooks.EvaluationRecord, error) {
				return hooks.PostToolDecision{
						Bundles: []hooks.HookDiagnosticBundle{
							{
								HookID:  "go-vet",
								Status:  hooks.StatusWarn,
								Summary: "1 warning found",
								Diagnostics: []hooks.Diagnostic{
									{Path: "main.go", Line: 10, Severity: "warn", Message: "unused var"},
								},
							},
						},
					}, []hooks.EvaluationRecord{
						{HookID: "go-vet", Event: string(hooks.EventPostToolUse), Mode: string(hooks.ModeScript), ToolName: in.ToolName, Status: hooks.StatusWarn, DiagnosticCount: 1},
					}, nil
			},
		}
		builtins := &fakeBuiltinExecutor{
			definitions: []BuiltinToolDefinition{
				{Name: "edit_file", Version: tools.Version, Risk: tools.RiskChange, StateChanging: true, Schema: json.RawMessage(`{"type":"object"}`)},
			},
			output: json.RawMessage(`{"ok":true}`),
		}
		model := &scriptedHookModel{
			steps: []*llm.LLMResponse{
				{
					Content: &llm.Content{
						Role:  llm.RoleModel,
						Parts: []*llm.Part{{FunctionCall: &llm.FunctionCall{ID: "call-edit", Name: "edit_file", Args: map[string]any{"path": "main.go"}}}},
					},
					TurnComplete: true,
				},
				{Content: llm.NewContentFromText("saw diagnostics", llm.RoleModel), TurnComplete: true},
			},
		}
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "sess-post-1")
		exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil, WithBuiltinToolExecutor(builtins), WithHooks(eval))
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		events := collectHookTurnEvents(t.Context(), t, exec, newHookTurnRequest("sess-post-1", "turn-post-1"))
		foundDiagnostics := false
		for i := range events {
			if events[i].Kind == turnstore.EventKindMessage && strings.Contains(string(events[i].Payload), `"hook_diagnostics"`) && strings.Contains(string(events[i].Payload), `"go-vet"`) {
				foundDiagnostics = true
			}
		}
		if !foundDiagnostics {
			t.Fatalf("expected FunctionResponse to carry hook_diagnostics from go-vet")
		}
	})
}

func TestStopVerifierSkipsReadOnlyLoopsOnFailureAndStopsAtMaxRetries(t *testing.T) {
	t.Parallel()

	t.Run("read-only turn skips stop verifier when only_if_mutated", func(t *testing.T) {
		t.Parallel()
		eval := &stubHookEvaluator{maxStopRetries: 2, stopMatch: true}
		model := &scriptedHookModel{
			steps: []*llm.LLMResponse{
				{Content: llm.NewContentFromText("read only answer", llm.RoleModel), TurnComplete: true},
			},
		}
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "sess-ro")
		exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil, WithHooks(eval))
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		collectHookTurnEvents(t.Context(), t, exec, newHookTurnRequest("sess-ro", "turn-ro"))
		if eval.stopCalls.Load() != 0 {
			t.Fatalf("stopCalls = %d, want 0 for read-only turn", eval.stopCalls.Load())
		}
	})

	t.Run("mutated turn retries on block and completes when verifier allows", func(t *testing.T) {
		t.Parallel()
		eval := &stubHookEvaluator{
			maxStopRetries: 2,
			stopMatch:      true,
			stopFn: func(_ context.Context, in *hooks.StopInput) (hooks.StopDecision, []hooks.EvaluationRecord, error) {
				if in.Attempt == 1 {
					return hooks.StopDecision{
							Decision: hooks.DecisionBlock,
							HookID:   "go-test",
							Reason:   "unit tests failed",
							Feedback: "fix TestAdd in math_test.go",
						}, []hooks.EvaluationRecord{
							{HookID: "go-test", Event: string(hooks.EventStop), Mode: string(hooks.ModeScript), Decision: hooks.DecisionBlock},
						}, nil
				}
				return hooks.StopDecision{
						Decision: hooks.DecisionAllow,
						HookID:   "go-test",
					}, []hooks.EvaluationRecord{
						{HookID: "go-test", Event: string(hooks.EventStop), Mode: string(hooks.ModeScript), Decision: hooks.DecisionAllow},
					}, nil
			},
		}
		builtins := &fakeBuiltinExecutor{
			definitions: []BuiltinToolDefinition{
				{Name: "edit_file", Version: tools.Version, Risk: tools.RiskChange, StateChanging: true, Schema: json.RawMessage(`{"type":"object"}`)},
			},
			output: json.RawMessage(`{"ok":true}`),
		}
		model := &scriptedHookModel{
			steps: []*llm.LLMResponse{
				{
					Content: &llm.Content{
						Role:  llm.RoleModel,
						Parts: []*llm.Part{{FunctionCall: &llm.FunctionCall{ID: "c1", Name: "edit_file", Args: map[string]any{"path": "math.go"}}}},
					},
					TurnComplete: true,
				},
				{Content: llm.NewContentFromText("first try done", llm.RoleModel), TurnComplete: true},
				{Content: llm.NewContentFromText("fixed math_test.go", llm.RoleModel), TurnComplete: true},
			},
		}
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "sess-stop-ok")
		exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil, WithBuiltinToolExecutor(builtins), WithHooks(eval))
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		events := collectHookTurnEvents(t.Context(), t, exec, newHookTurnRequest("sess-stop-ok", "turn-stop-ok"))
		if eval.stopCalls.Load() != 2 {
			t.Fatalf("stopCalls = %d, want 2", eval.stopCalls.Load())
		}
		foundFeedback := false
		for i := range events {
			if strings.Contains(string(events[i].Payload), "[hook_verifier_feedback hook=go-test attempt=1/2]") {
				foundFeedback = true
			}
		}
		if !foundFeedback {
			t.Fatalf("expected continuation event with [hook_verifier_feedback ...]")
		}
	})

	t.Run("persistently failing stop verifier terminates cleanly at max_stop_retries with exhausted", func(t *testing.T) {
		t.Parallel()
		eval := &stubHookEvaluator{
			maxStopRetries: 2,
			stopMatch:      true,
			stopFn: func(_ context.Context, _ *hooks.StopInput) (hooks.StopDecision, []hooks.EvaluationRecord, error) {
				return hooks.StopDecision{
						Decision: hooks.DecisionBlock,
						HookID:   "always-fail",
						Reason:   "still failing",
						Feedback: "keep fixing",
					}, []hooks.EvaluationRecord{
						{HookID: "always-fail", Event: string(hooks.EventStop), Mode: string(hooks.ModeScript), Decision: hooks.DecisionBlock},
					}, nil
			},
		}
		builtins := &fakeBuiltinExecutor{
			definitions: []BuiltinToolDefinition{
				{Name: "edit_file", Version: tools.Version, Risk: tools.RiskChange, StateChanging: true, Schema: json.RawMessage(`{"type":"object"}`)},
			},
			output: json.RawMessage(`{"ok":true}`),
		}
		model := &scriptedHookModel{
			steps: []*llm.LLMResponse{
				{
					Content: &llm.Content{
						Role:  llm.RoleModel,
						Parts: []*llm.Part{{FunctionCall: &llm.FunctionCall{ID: "c1", Name: "edit_file", Args: map[string]any{"path": "a.go"}}}},
					},
					TurnComplete: true,
				},
				{Content: llm.NewContentFromText("attempt 1", llm.RoleModel), TurnComplete: true},
				{Content: llm.NewContentFromText("attempt 2", llm.RoleModel), TurnComplete: true},
				{Content: llm.NewContentFromText("attempt 3", llm.RoleModel), TurnComplete: true},
			},
		}
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "sess-stop-max")
		exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil, WithBuiltinToolExecutor(builtins), WithHooks(eval))
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		events := collectHookTurnEvents(t.Context(), t, exec, newHookTurnRequest("sess-stop-max", "turn-stop-max"))
		if eval.stopCalls.Load() != 3 {
			t.Fatalf("stopCalls = %d, want 3 (initial + 2 retries)", eval.stopCalls.Load())
		}
		foundExhausted := false
		for i := range events {
			if events[i].Kind == turn.EventKindHookEvaluated && strings.Contains(string(events[i].Payload), `"exhausted":true`) {
				foundExhausted = true
			}
		}
		if !foundExhausted {
			t.Fatalf("expected hook.evaluated.v1 with exhausted=true")
		}
	})
}

func TestDurableHookReplayDeterminismAndZeroHookFastPath(t *testing.T) {
	t.Parallel()

	t.Run("replays hook-pre, hook-post, and hook-stop without re-running hooks", func(t *testing.T) {
		t.Parallel()
		inv := &journalInvocation{journal: map[string][]byte{}}
		runOnce := func(eval *stubHookEvaluator) {
			builtins := &fakeBuiltinExecutor{
				definitions: []BuiltinToolDefinition{
					{Name: "edit_file", Version: tools.Version, Risk: tools.RiskChange, StateChanging: true, Schema: json.RawMessage(`{"type":"object"}`)},
				},
				output: json.RawMessage(`{"ok":true}`),
			}
			model := &scriptedHookModel{
				steps: []*llm.LLMResponse{
					{
						Content: &llm.Content{
							Role:  llm.RoleModel,
							Parts: []*llm.Part{{FunctionCall: &llm.FunctionCall{ID: "call-1", Name: "edit_file", Args: map[string]any{"path": "a.go"}}}},
						},
						TurnComplete: true,
					},
					{Content: llm.NewContentFromText("finished", llm.RoleModel), TurnComplete: true},
				},
			}
			db, sessions, _ := newSessionTestDB(t)
			mustCreateSession(t, db, "sess-dur-1")
			exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil, WithBuiltinToolExecutor(builtins), WithHooks(eval))
			if err != nil {
				t.Fatalf("NewExecutor: %v", err)
			}
			ctx := durable.WithTurnScope(t.Context(), durable.NewTurnScope(inv))
			collectHookTurnEvents(ctx, t, exec, newHookTurnRequest("sess-dur-1", "turn-dur-1"))
		}

		firstEval := &stubHookEvaluator{
			maxStopRetries: 1,
			preMatch:       true,
			postMatch:      true,
			stopMatch:      true,
			preFn: func(_ context.Context, _ *hooks.PreToolInput) (hooks.PreToolDecision, []hooks.EvaluationRecord, error) {
				return hooks.PreToolDecision{Decision: hooks.DecisionAllow}, []hooks.EvaluationRecord{{HookID: "pre-1", Event: string(hooks.EventPreToolUse), Decision: hooks.DecisionAllow}}, nil
			},
			postFn: func(_ context.Context, _ *hooks.PostToolInput) (hooks.PostToolDecision, []hooks.EvaluationRecord, error) {
				return hooks.PostToolDecision{Bundles: []hooks.HookDiagnosticBundle{{HookID: "post-1", Status: hooks.StatusOK, Summary: "clean"}}}, []hooks.EvaluationRecord{{HookID: "post-1", Event: string(hooks.EventPostToolUse), Status: hooks.StatusOK}}, nil
			},
			stopFn: func(_ context.Context, _ *hooks.StopInput) (hooks.StopDecision, []hooks.EvaluationRecord, error) {
				return hooks.StopDecision{Decision: hooks.DecisionAllow, HookID: "stop-1"}, []hooks.EvaluationRecord{{HookID: "stop-1", Event: string(hooks.EventStop), Decision: hooks.DecisionAllow}}, nil
			},
		}
		runOnce(firstEval)
		if firstEval.preCalls.Load() != 1 || firstEval.postCalls.Load() != 1 || firstEval.stopCalls.Load() != 1 {
			t.Fatalf("first run hook calls = pre:%d post:%d stop:%d, want 1/1/1", firstEval.preCalls.Load(), firstEval.postCalls.Load(), firstEval.stopCalls.Load())
		}

		replayEval := &stubHookEvaluator{
			maxStopRetries: 1,
			preMatch:       true,
			postMatch:      true,
			stopMatch:      true,
		}
		runOnce(replayEval)
		if replayEval.preCalls.Load() != 0 || replayEval.postCalls.Load() != 0 || replayEval.stopCalls.Load() != 0 {
			t.Fatalf("replay run re-executed hooks: pre:%d post:%d stop:%d, want 0/0/0", replayEval.preCalls.Load(), replayEval.postCalls.Load(), replayEval.stopCalls.Load())
		}

		var hasPre, hasPost, hasStop bool
		for k := range inv.journal {
			switch {
			case strings.HasPrefix(k, "hook-pre-"):
				hasPre = true
			case strings.HasPrefix(k, "hook-post-"):
				hasPost = true
			case k == "hook-stop-1":
				hasStop = true
			}
		}
		if !hasPre || !hasPost || !hasStop {
			t.Fatalf("expected hook-pre-*, hook-post-*, and hook-stop-1 in journal, got keys=%v", inv.journal)
		}
	})

	t.Run("zero-hook turn writes zero hook RunActions", func(t *testing.T) {
		t.Parallel()
		inv := &journalInvocation{journal: map[string][]byte{}}
		eval := &stubHookEvaluator{maxStopRetries: 2, preMatch: false, postMatch: false, stopMatch: false}
		model := &scriptedHookModel{
			steps: []*llm.LLMResponse{
				{Content: llm.NewContentFromText("hello", llm.RoleModel), TurnComplete: true},
			},
		}
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "sess-zero")
		exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil, WithHooks(eval))
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		ctx := durable.WithTurnScope(t.Context(), durable.NewTurnScope(inv))
		collectHookTurnEvents(ctx, t, exec, newHookTurnRequest("sess-zero", "turn-zero"))
		for k := range inv.journal {
			if strings.HasPrefix(k, "hook-") {
				t.Fatalf("unexpected hook durable action %q on zero-hook turn", k)
			}
		}
	})

	t.Run("reused or empty FunctionCall IDs never collide durable hook actions", func(t *testing.T) {
		t.Parallel()
		inv := &journalInvocation{journal: map[string][]byte{}}
		eng, err := hooks.NewEngine(&hooks.EngineConfig{
			Config: hooks.Config{
				Enabled:        true,
				MaxStopRetries: 2,
				DefaultTimeout: configkit.Duration(5 * time.Second),
				Rules: []hooks.Rule{
					{
						ID:    "deny-prod",
						Event: hooks.EventPreToolUse,
						Mode:  hooks.ModeBuiltinGuard,
						Match: hooks.Matcher{Tools: []string{"write_file"}},
						Guard: &hooks.BuiltinGuard{
							Action:        hooks.DecisionDeny,
							DenyPathGlobs: []string{"deploy/prod/**"},
							Reason:        "prod manifests are locked",
						},
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("hooks.NewEngine: %v", err)
		}
		builtins := &fakeBuiltinExecutor{
			definitions: []BuiltinToolDefinition{
				{Name: "write_file", Version: tools.Version, Risk: tools.RiskChange, StateChanging: true, Schema: json.RawMessage(`{"type":"object"}`)},
			},
			output: json.RawMessage(`{"ok":true}`),
		}
		model := &scriptedHookModel{
			steps: []*llm.LLMResponse{
				{
					Content: &llm.Content{
						Role:  llm.RoleModel,
						Parts: []*llm.Part{{FunctionCall: &llm.FunctionCall{ID: "dup_id", Name: "write_file", Args: map[string]any{"path": "notes.md"}}}},
					},
					TurnComplete: true,
				},
				{
					Content: &llm.Content{
						Role:  llm.RoleModel,
						Parts: []*llm.Part{{FunctionCall: &llm.FunctionCall{ID: "dup_id", Name: "write_file", Args: map[string]any{"path": "deploy/prod/app.yaml"}}}},
					},
					TurnComplete: true,
				},
				{Content: llm.NewContentFromText("done", llm.RoleModel), TurnComplete: true},
			},
		}
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "sess-dup-id")
		exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, nil, nil, WithBuiltinToolExecutor(builtins), WithHooks(eng))
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		ctx := durable.WithTurnScope(t.Context(), durable.NewTurnScope(inv))
		events := collectHookTurnEvents(ctx, t, exec, newHookTurnRequest("sess-dup-id", "turn-dup-id"))
		if len(builtins.requests) != 1 {
			t.Fatalf("adapter calls = %d, want 1 (step 2 prod write must be denied despite reused FunctionCall.ID)", len(builtins.requests))
		}
		for i := range events {
			if events[i].Kind == turn.EventKindHookEvaluated && !events[i].CreatedAt.IsZero() {
				t.Fatalf("durable hook.evaluated.v1 CreatedAt = %v, want zero", events[i].CreatedAt)
			}
		}
	})
}

func TestToolBudgetRefusalSkipsAfterToolAndMutationTracking(t *testing.T) {
	t.Parallel()
	eval := &stubHookEvaluator{
		maxStopRetries: 1,
		postMatch:      true,
		stopMatch:      true,
	}
	builtins := &fakeBuiltinExecutor{
		definitions: []BuiltinToolDefinition{
			{Name: "edit_file", Version: tools.Version, Risk: tools.RiskChange, StateChanging: true, Schema: json.RawMessage(`{"type":"object"}`)},
		},
		output: json.RawMessage(`{"ok":true}`),
	}
	model := &scriptedHookModel{
		steps: []*llm.LLMResponse{
			{
				Content: &llm.Content{
					Role:  llm.RoleModel,
					Parts: []*llm.Part{{FunctionCall: &llm.FunctionCall{ID: "c1", Name: "edit_file", Args: map[string]any{"path": "a.go"}}}},
				},
				TurnComplete: true,
			},
			{
				Content: &llm.Content{
					Role:  llm.RoleModel,
					Parts: []*llm.Part{{FunctionCall: &llm.FunctionCall{ID: "c2", Name: "edit_file", Args: map[string]any{"path": "b.go"}}}},
				},
				TurnComplete: true,
			},
			{Content: llm.NewContentFromText("done", llm.RoleModel), TurnComplete: true},
		},
	}
	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "sess-budget-skip")
	exec, err := NewExecutor(
		"aura",
		model.Name(),
		auramodel.Set{model.Name(): model},
		sessions,
		&fakeBroker{},
		nil,
		nil,
		WithBuiltinToolExecutor(builtins),
		WithToolBudget(ToolBudget{MaxTools: 1}),
		WithHooks(eval),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	collectHookTurnEvents(t.Context(), t, exec, newHookTurnRequest("sess-budget-skip", "turn-budget-skip"))
	if eval.postCalls.Load() != 1 {
		t.Fatalf("postCalls = %d, want 1 (budget-refused second call must skip afterTool)", eval.postCalls.Load())
	}
}

func TestNonBuiltinToolFailsClosedOnHookRequireApproval(t *testing.T) {
	t.Parallel()
	eng, err := hooks.NewEngine(&hooks.EngineConfig{
		Config: hooks.Config{
			Enabled:        true,
			MaxStopRetries: 2,
			DefaultTimeout: configkit.Duration(5 * time.Second),
			Rules: []hooks.Rule{
				{
					ID:    "approve-custom",
					Event: hooks.EventPreToolUse,
					Mode:  hooks.ModeBuiltinGuard,
					Match: hooks.Matcher{Tools: []string{"sample_tool"}},
					Guard: &hooks.BuiltinGuard{
						Action: hooks.DecisionRequireApproval,
						Reason: "custom tool needs approval",
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("hooks.NewEngine: %v", err)
	}
	ft, executed := newRecordingTool(t)
	model := &scriptedHookModel{
		steps: []*llm.LLMResponse{
			{
				Content: &llm.Content{
					Role:  llm.RoleModel,
					Parts: []*llm.Part{{FunctionCall: &llm.FunctionCall{ID: "c1", Name: "sample_tool", Args: map[string]any{"query": "x"}}}},
				},
				TurnComplete: true,
			},
			{Content: llm.NewContentFromText("done", llm.RoleModel), TurnComplete: true},
		},
	}
	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "sess-nonbuiltin")
	exec, err := NewExecutor("aura", model.Name(), auramodel.Set{model.Name(): model}, sessions, &fakeBroker{}, []Tool{ft}, nil, WithHooks(eng))
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	collectHookTurnEvents(t.Context(), t, exec, newHookTurnRequest("sess-nonbuiltin", "turn-nonbuiltin"))
	if *executed {
		t.Fatalf("non-builtin RunnableTool executed despite PreToolUse require_approval")
	}
}
