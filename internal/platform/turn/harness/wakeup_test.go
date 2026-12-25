package harness

import (
	"encoding/json"
	"strings"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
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
	if sawUserWakeup == nil || *sawUserWakeup != *wakeupMeta {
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
