package harness

import (
	"context"
	"encoding/json"
	"iter"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/llm"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type thoughtAndSpeechModel struct {
	step int
}

func (m *thoughtAndSpeechModel) Name() string { return "thought-speech" }

func (m *thoughtAndSpeechModel) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		m.step++
		if m.step == 1 {
			yield(&llm.LLMResponse{
				Content: &llm.Content{
					Role: llm.RoleModel,
					Parts: []*llm.Part{
						{Text: "internal chain of thought secret", Thought: true},
						{Text: "I will check the repository status now."},
						{FunctionCall: &llm.FunctionCall{
							ID:   "call-1",
							Name: "sample_tool",
							Args: map[string]any{"query": "status"},
						}},
					},
				},
			}, nil)
			return
		}
		yield(&llm.LLMResponse{
			Content: llm.NewContentFromText("done", llm.RoleModel),
		}, nil)
	}
}

func TestBuiltinToolRequestCarriesNonThoughtPreCallTextAndDropsOnTaint(t *testing.T) {
	t.Run("clean turn excludes thought parts", func(t *testing.T) {
		modelName := "thought-speech"
		models := auramodel.Set{modelName: &thoughtAndSpeechModel{}}
		builtin := &fakeBuiltinExecutor{
			definitions: []BuiltinToolDefinition{{
				Name: "sample_tool", Version: "v1", Description: "sample",
				Schema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"],"additionalProperties":false}`),
			}},
			output: json.RawMessage(`{"ok":true}`),
		}
		db, sessions, _ := newSessionTestDB(t)
		definition := auraagent.Definition{ID: "team", PrincipalTools: []string{"sample_tool"}}
		executor, err := NewExecutor("aura", modelName, models, sessions, &fakeBroker{}, nil, nil,
			WithBuiltinToolExecutor(builtin),
			WithAgentResolver(&stubResolver{definition: definition}, nil),
		)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		mustCreateSession(t, db, "session-clean")
		req := &turn.TurnRequest{
			TurnID: "turn-1", SessionID: "session-clean", PrincipalID: principal.OwnerID,
			PrincipalClass: principal.ClassOwner, Origin: turn.OriginApp,
			Parts: []runtimeingress.InputPart{{Text: "check status"}},
		}
		for _, err := range executor.Execute(t.Context(), req) {
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
		}
		if len(builtin.requests) != 1 {
			t.Fatalf("requests = %d, want 1", len(builtin.requests))
		}
		if builtin.requests[0].PreCallText != "I will check the repository status now." {
			t.Fatalf("PreCallText = %q, want %q", builtin.requests[0].PreCallText, "I will check the repository status now.")
		}
	})

	t.Run("tainted turn suppresses pre-call text", func(t *testing.T) {
		modelName := "thought-speech"
		models := auramodel.Set{modelName: &thoughtAndSpeechModel{}}
		builtin := &fakeBuiltinExecutor{
			definitions: []BuiltinToolDefinition{{
				Name: "sample_tool", Version: "v1", Description: "sample",
				Schema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"],"additionalProperties":false}`),
			}},
			output: json.RawMessage(`{"ok":true}`),
		}
		db, sessions, _ := newSessionTestDB(t)
		definition := auraagent.Definition{ID: "team", PrincipalTools: []string{"sample_tool"}}
		executor, err := NewExecutor("aura", modelName, models, sessions, &fakeBroker{}, nil, nil,
			WithBuiltinToolExecutor(builtin),
			WithAgentResolver(&stubResolver{definition: definition}, nil),
		)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		mustCreateSession(t, db, "session-tainted")
		req := &turn.TurnRequest{
			TurnID: "turn-2", SessionID: "session-tainted", PrincipalID: principal.OwnerID,
			PrincipalClass: principal.ClassOwner, Origin: turn.OriginApp,
			InputTainted: true,
			Parts:        []runtimeingress.InputPart{{Text: "check status"}},
		}
		for _, err := range executor.Execute(t.Context(), req) {
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
		}
		if len(builtin.requests) != 1 {
			t.Fatalf("requests = %d, want 1", len(builtin.requests))
		}
		if builtin.requests[0].PreCallText != "" {
			t.Fatalf("tainted PreCallText = %q, want empty", builtin.requests[0].PreCallText)
		}
	})
}
