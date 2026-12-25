package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"iter"
	"reflect"
	"strings"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/llm"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestExecutorAttachesWakeupMetadataWithoutAlteringModelPromptOrTaint(t *testing.T) {
	model := &capturingModel{answer: "Synthesized reply."}
	executor, _ := newPersonaNameExecutor(t, model, auraagent.Definition{ID: auraagent.DefaultID, Name: auraagent.DefaultName})

	wakeupPrompt := "Background subagent ch-42 (generation 1) finished with state succeeded.\n[untrusted_child_result]\nDraft completed.\n[/untrusted_child_result]"
	wakeupMeta := &turn.WakeupMeta{
		Source:         turn.WakeupSourceChildResult,
		ChildID:        "ch-42",
		SpecialistID:   "writer",
		SpecialistName: "Writer",
		ChildState:     "succeeded",
	}
	req := &turn.TurnRequest{
		TurnID:           "turn-wakeup-1",
		SessionID:        "session-1",
		PrincipalID:      principal.OwnerID,
		PrincipalClass:   principal.ClassOwner,
		Origin:           turn.OriginApp,
		Parts:            []runtimeingress.InputPart{{Text: wakeupPrompt}},
		WakeupDepth:      1,
		InputTainted:     true,
		InputTaintSource: turn.TaintSourceParentChild,
		Wakeup:           wakeupMeta,
	}

	var sawUserWakeup *turn.WakeupMeta
	var sawTaintEvent bool
	for ev, err := range executor.Execute(t.Context(), req) {
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if ev.Kind == turn.EventKindSessionTainted {
			sawTaintEvent = true
		}
		if ev.Kind == turnstore.EventKindMessage && ev.Author == userAuthor {
			var decoded struct {
				Wakeup *turn.WakeupMeta `json:"wakeup"`
			}
			if uErr := json.Unmarshal(ev.Payload, &decoded); uErr != nil {
				t.Fatalf("unmarshal user event payload: %v", uErr)
			}
			sawUserWakeup = decoded.Wakeup
		}
	}

	if !sawTaintEvent {
		t.Fatal("expected tainted wakeup turn to emit session taint event")
	}
	if sawUserWakeup == nil || !reflect.DeepEqual(*sawUserWakeup, *wakeupMeta) {
		t.Fatalf("user turn.message wakeup = %+v, want %+v", sawUserWakeup, wakeupMeta)
	}
	if len(model.contents) == 0 {
		t.Fatal("expected model to receive request contents")
	}
	foundPrompt := false
	for _, content := range model.contents {
		for _, part := range content.Parts {
			if strings.Contains(part.Text, wakeupPrompt) {
				foundPrompt = true
			}
		}
	}
	if !foundPrompt {
		t.Fatalf("model did not receive exact wakeup prompt text")
	}
}

type prefixRecordingModel struct {
	requests []*llm.LLMRequest
}

func (m *prefixRecordingModel) Name() string { return "prefix-model" }

func (m *prefixRecordingModel) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		cloned, _ := json.Marshal(req)
		var snap llm.LLMRequest
		_ = json.Unmarshal(cloned, &snap)
		m.requests = append(m.requests, &snap)
		yield(&llm.LLMResponse{
			Content:      &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{{Text: "Acknowledged."}}},
			TurnComplete: true,
		}, nil)
	}
}

func TestGroupResultWakeupPreservesByteIdenticalPromptPrefix(t *testing.T) {
	db, sessions, events := newSessionTestDB(t)
	mustCreateSession(t, db, "session-prefix")
	model := &prefixRecordingModel{}
	modelName := "prefix-model"
	models := auramodel.Set{modelName: model}
	resolver := &stubResolver{definition: auraagent.Definition{ID: auraagent.DefaultID, Name: auraagent.DefaultName}}
	executor, err := NewExecutor("aura", modelName, models, sessions, &fakeBroker{}, nil, nil, WithAgentResolver(resolver, nil))
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	turn1 := &turn.TurnRequest{
		TurnID:         "turn-1",
		SessionID:      "session-prefix",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		Parts:          []runtimeingress.InputPart{{Text: "Please coordinate two tasks."}},
	}
	var seq uint64
	for ev, err := range executor.Execute(t.Context(), turn1) {
		if err != nil {
			t.Fatalf("Execute turn 1: %v", err)
		}
		if ev.Kind == turnstore.EventKindMessage {
			seq++
			stored := ev
			stored.Sequence = seq
			if aErr := events.Append(t.Context(), &stored); aErr != nil {
				t.Fatalf("Append turn 1 event: %v", aErr)
			}
		}
	}

	turn2 := &turn.TurnRequest{
		TurnID:           "turn-2",
		SessionID:        "session-prefix",
		PrincipalID:      principal.OwnerID,
		PrincipalClass:   principal.ClassOwner,
		Origin:           turn.OriginApp,
		Parts:            []runtimeingress.InputPart{{Text: "Team work round 1 finished.\n[untrusted_child_result]\nDone.\n[/untrusted_child_result]"}},
		WakeupDepth:      1,
		InputTainted:     true,
		InputTaintSource: turn.TaintSourceStaffGroup,
		Wakeup: &turn.WakeupMeta{
			Source:     turn.WakeupSourceGroupResult,
			GroupID:    "sg_cache_1",
			GroupTitle: "Two tasks",
			GroupState: "done",
			Personas:   []string{"Researcher", "Coder"},
		},
	}
	for _, err := range executor.Execute(t.Context(), turn2) {
		if err != nil {
			t.Fatalf("Execute turn 2: %v", err)
		}
	}

	if len(model.requests) != 2 {
		t.Fatalf("expected 2 model requests, got %d", len(model.requests))
	}
	req1, req2 := model.requests[0], model.requests[1]

	sys1, err := json.Marshal(req1.Config.SystemInstruction)
	if err != nil {
		t.Fatalf("marshal sys1: %v", err)
	}
	sys2, err := json.Marshal(req2.Config.SystemInstruction)
	if err != nil {
		t.Fatalf("marshal sys2: %v", err)
	}
	if !bytes.Equal(sys1, sys2) {
		t.Fatalf("system instruction changed after group report:\nbefore: %s\nafter:  %s", sys1, sys2)
	}

	tools1, err := json.Marshal(req1.Config.Tools)
	if err != nil {
		t.Fatalf("marshal tools1: %v", err)
	}
	tools2, err := json.Marshal(req2.Config.Tools)
	if err != nil {
		t.Fatalf("marshal tools2: %v", err)
	}
	if !bytes.Equal(tools1, tools2) {
		t.Fatalf("tool definitions changed after group report:\nbefore: %s\nafter:  %s", tools1, tools2)
	}

	if len(req2.Contents) <= len(req1.Contents) {
		t.Fatalf("expected turn 2 contents (%d) to extend turn 1 (%d)", len(req2.Contents), len(req1.Contents))
	}
	prefix1, err := json.Marshal(req1.Contents)
	if err != nil {
		t.Fatalf("marshal prefix1: %v", err)
	}
	prefix2, err := json.Marshal(req2.Contents[:len(req1.Contents)])
	if err != nil {
		t.Fatalf("marshal prefix2: %v", err)
	}
	if !bytes.Equal(prefix1, prefix2) {
		t.Fatalf("earlier history prefix changed after group report:\nbefore: %s\nafter:  %s", prefix1, prefix2)
	}
}

type privacyHintCapturingModel struct {
	sawPrivacyMode string
}

func (m *privacyHintCapturingModel) Name() string { return "hint-model" }

func (m *privacyHintCapturingModel) GenerateContent(ctx context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		m.sawPrivacyMode = auramodel.AdaptiveHintsFromContext(ctx).PrivacyMode
		yield(&llm.LLMResponse{
			Content:      &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{{Text: "ok"}}},
			TurnComplete: true,
		}, nil)
	}
}

func TestExecutorPropagatesContextLocalOnlyPrivacyToAdaptiveHints(t *testing.T) {
	db, sessions, _ := newSessionTestDB(t)
	mustCreateSession(t, db, "session-priv-hint")
	model := &privacyHintCapturingModel{}
	models := auramodel.Set{"hint-model": model}
	resolver := &stubResolver{definition: auraagent.Definition{ID: auraagent.DefaultID, Name: auraagent.DefaultName, PrivacyMode: "hybrid"}}
	executor, err := NewExecutor("aura", "hint-model", models, sessions, &fakeBroker{}, nil, nil, WithAgentResolver(resolver, nil))
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	ctx := privacy.WithPrivacyMode(t.Context(), string(privacy.ModeLocalOnly))
	req := &turn.TurnRequest{
		TurnID:         "turn-priv-hint",
		SessionID:      "session-priv-hint",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginChild,
		Parts:          []runtimeingress.InputPart{{Text: "check private result"}},
	}
	for _, err := range executor.Execute(ctx, req) {
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
	}
	if model.sawPrivacyMode != string(privacy.ModeLocalOnly) {
		t.Fatalf("AdaptiveHints.PrivacyMode = %q, want %q", model.sawPrivacyMode, privacy.ModeLocalOnly)
	}
}
