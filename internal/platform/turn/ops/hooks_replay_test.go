package turnops

import (
	"encoding/json"
	"testing"

	"github.com/anggasct/aura/internal/platform/turn"
)

func TestReplayRecognizesAndValidatesHookEvaluatedEvent(t *testing.T) {
	t.Parallel()

	validEv := &turn.Event{
		ID:      "ev-hook-1",
		Kind:    turn.EventKindHookEvaluated,
		Payload: json.RawMessage(`{"hook_id":"deny-prod","event":"pre_tool_use","mode":"builtin_guard","decision":"deny","duration_ms":1}`),
	}
	proj, err := validateAndProjectEvent(validEv, "owner-1")
	if err != nil {
		t.Fatalf("validateAndProjectEvent valid: %v", err)
	}
	if !proj.recognized {
		t.Fatalf("expected %q to be recognized", turn.EventKindHookEvaluated)
	}

	invalidEv := &turn.Event{
		ID:      "ev-hook-2",
		Kind:    turn.EventKindHookEvaluated,
		Payload: json.RawMessage(`{"decision":"deny"}`),
	}
	if _, err := validateAndProjectEvent(invalidEv, "owner-1"); err == nil {
		t.Fatalf("expected error for invalid hook.evaluated.v1 payload")
	}
}
