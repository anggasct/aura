package harness

import (
	"context"
	"errors"
	"iter"
	"log/slog"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/llm"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type reasoningScriptModel struct {
	name      string
	reasoning bool
	reqs      []*llm.LLMRequest
	ctxs      []context.Context
	responses []*llm.LLMResponse
}

func (m *reasoningScriptModel) Name() string { return m.name }

func (m *reasoningScriptModel) Capabilities() (auramodel.Capabilities, bool) {
	return auramodel.Capabilities{
		Streaming:     true,
		Tools:         true,
		Reasoning:     m.reasoning,
		ContextTokens: 64000,
		Tokenizer:     "cl100k",
	}, true
}

func (m *reasoningScriptModel) GenerateContent(ctx context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		idx := len(m.reqs)
		m.reqs = append(m.reqs, req)
		m.ctxs = append(m.ctxs, ctx)
		var resp *llm.LLMResponse
		if idx < len(m.responses) {
			resp = m.responses[idx]
		} else {
			resp = &llm.LLMResponse{
				Content:      llm.NewContentFromText("done", llm.RoleModel),
				TurnComplete: true,
			}
		}
		yield(resp, nil)
	}
}

func TestTurnLoopDirectReasoningEffortAndStepEscalation(t *testing.T) {
	t.Parallel()
	model := &reasoningScriptModel{
		name:      "direct-reasoning",
		reasoning: true,
		responses: []*llm.LLMResponse{
			{
				Content: &llm.Content{
					Role: llm.RoleModel,
					Parts: []*llm.Part{{
						FunctionCall: &llm.FunctionCall{ID: "c1", Name: "flaky_tool", Args: map[string]any{}},
					}},
				},
				TurnComplete: true,
			},
			{
				Content: &llm.Content{
					Role: llm.RoleModel,
					Parts: []*llm.Part{{
						FunctionCall: &llm.FunctionCall{ID: "c2", Name: "flaky_tool", Args: map[string]any{}},
					}},
				},
				TurnComplete: true,
			},
			{
				Content:      llm.NewContentFromText("final answer", llm.RoleModel),
				TurnComplete: true,
			},
		},
	}

	flakyTool, err := NewFunctionTool("flaky_tool", "always fails", nil, func(context.Context, *CallMeta, map[string]any) (map[string]any, error) {
		return nil, errors.New("tool boom")
	})
	if err != nil {
		t.Fatalf("NewFunctionTool: %v", err)
	}

	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "sess-1")
	sessSvc, err := NewSessionService(sessions)
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}

	var observed []auramodel.EffortDecision
	effortState := &directEffortState{}
	loop := &turnLoop{
		agentName:   "main",
		instruction: "helpful",
		model:       model,
		tools:       []Tool{flakyTool},
		beforeModel: []BeforeModelCallback{
			withReasoningEffort(&directEffortConfig{
				reasoningSupported: true,
				observer: func(_ context.Context, d auramodel.EffortDecision) {
					observed = append(observed, d)
				},
			}, effortState),
		},
		sessions:    sessSvc,
		effortState: effortState,
	}

	signals := auramodel.NewEffortStepSignals()
	ctx := auramodel.WithAdaptiveHints(t.Context(), &auramodel.AdaptiveHints{
		StepSignals: signals,
	})

	var modelEvents []*llm.Event
	for ev, runErr := range loop.run(ctx, principal.OwnerID, "sess-1", llm.NewContentFromText("hello", llm.RoleUser)) {
		if runErr != nil {
			t.Fatalf("loop.run: %v", runErr)
		}
		if ev != nil && ev.Author == "main" && ev.Content != nil && ev.Content.Role == llm.RoleModel {
			modelEvents = append(modelEvents, ev)
		}
	}

	if len(model.reqs) != 3 {
		t.Fatalf("model calls = %d, want 3", len(model.reqs))
	}
	wantLevels := []string{"low", "medium", "high"}
	for i, want := range wantLevels {
		tc := model.reqs[i].Config.ThinkingConfig
		if tc == nil || tc.ThinkingLevel != want {
			t.Errorf("step %d ThinkingConfig = %+v, want level %q", i, tc, want)
		}
		if d, ok := auramodel.EffortDecisionFromContext(model.ctxs[i]); !ok || string(d.Level) != want {
			t.Errorf("step %d ctx EffortDecision = (%+v, %v), want %q", i, d, ok, want)
		}
	}
	if len(observed) != 3 {
		t.Fatalf("observed decisions = %d, want 3", len(observed))
	}
	if observed[0].Level != auramodel.EffortLow || observed[0].Escalated {
		t.Errorf("observed[0] = %+v, want low/false", observed[0])
	}
	if observed[1].Level != auramodel.EffortMedium || !observed[1].Escalated || observed[1].Reason != auramodel.EffortReasonToolErrorEscalate {
		t.Errorf("observed[1] = %+v, want medium/true/tool_error", observed[1])
	}
	if observed[2].Level != auramodel.EffortHigh || !observed[2].Escalated || observed[2].Reason != auramodel.EffortReasonToolErrorEscalate {
		t.Errorf("observed[2] = %+v, want high/true/tool_error", observed[2])
	}
	lastEv := modelEvents[len(modelEvents)-1]
	if lastEv.CustomMetadata["effort_level"] != "high" || lastEv.CustomMetadata["effort_reason"] != auramodel.EffortReasonToolErrorEscalate || lastEv.CustomMetadata["effort_escalated"] != true {
		t.Errorf("last event CustomMetadata = %+v, want high/effort_tool_error_escalate/true", lastEv.CustomMetadata)
	}
}

func TestExecutorDirectReasoningEffortPersonaAndOverride(t *testing.T) {
	t.Parallel()
	reg, err := auraagent.Build([]auraagent.Persona{{ID: "effort-bot", Description: "d", Instructions: "i", ReasoningEffort: "medium"}}, nil, nil, nil, "")
	if err != nil {
		t.Fatalf("agent.Build: %v", err)
	}

	t.Run("persona default medium applied to direct reasoning model", func(t *testing.T) {
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "s1")
		model := &reasoningScriptModel{name: "direct-r", reasoning: true}
		var observed []auramodel.EffortDecision
		exec, err := NewExecutor("aura", "direct-r", auramodel.Set{"direct-r": model}, sessions, &fakeBroker{}, nil, slog.New(slog.DiscardHandler),
			WithAgentResolver(reg, nil),
			WithEffortObserver(func(_ context.Context, d auramodel.EffortDecision) { observed = append(observed, d) }),
		)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		req := &turn.TurnRequest{
			TurnID:         "t1",
			SessionID:      "s1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			AgentID:        "effort-bot",
			Parts:          []runtimeingress.InputPart{{Text: "hi"}},
		}
		for _, runErr := range exec.Execute(t.Context(), req) {
			if runErr != nil {
				t.Fatalf("Execute: %v", runErr)
			}
		}
		if len(model.reqs) != 1 || model.reqs[0].Config.ThinkingConfig == nil || model.reqs[0].Config.ThinkingConfig.ThinkingLevel != "medium" {
			t.Fatalf("reqs = %+v, want medium", model.reqs)
		}
		if len(observed) != 1 || observed[0].Level != auramodel.EffortMedium || observed[0].Reason != auramodel.EffortReasonPersonaDefault {
			t.Fatalf("observed = %+v, want medium/effort_persona_default", observed)
		}
	})

	t.Run("explicit /effort off overrides persona default", func(t *testing.T) {
		db, sessions, _ := newSessionTestDB(t)
		mustCreateSession(t, db, "s2")
		model := &reasoningScriptModel{name: "direct-r", reasoning: true}
		exec, err := NewExecutor("aura", "direct-r", auramodel.Set{"direct-r": model}, sessions, &fakeBroker{}, nil, slog.New(slog.DiscardHandler),
			WithAgentResolver(reg, nil),
		)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		req := &turn.TurnRequest{
			TurnID:         "t2",
			SessionID:      "s2",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			AgentID:        "effort-bot",
			EffortHint:     runtimeingress.EffortOff,
			Parts:          []runtimeingress.InputPart{{Text: "hi"}},
		}
		for _, runErr := range exec.Execute(t.Context(), req) {
			if runErr != nil {
				t.Fatalf("Execute: %v", runErr)
			}
		}
		if len(model.reqs) != 1 || model.reqs[0].Config.ThinkingConfig == nil || model.reqs[0].Config.ThinkingConfig.ThinkingLevel != "off" {
			t.Fatalf("reqs = %+v, want off", model.reqs)
		}
	})
}
