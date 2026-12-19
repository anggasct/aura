package turnops

import (
	"encoding/json"
	"testing"

	"github.com/anggasct/aura/internal/platform/turn"
)

func TestSessionReplayCanvasInteractionEvent(t *testing.T) {
	t.Parallel()

	validEv := &turn.Event{
		ID:      "ev-canvas-1",
		Kind:    turn.EventKindCanvasInteraction,
		Payload: json.RawMessage(`{"interaction_id":"int_1","panel_id":"pnl_1","panel_version":2,"action_id":"apply_filters","tainted":true,"taint_source":"canvas_interaction"}`),
	}
	proj, err := validateAndProjectEvent(validEv, "owner-1")
	if err != nil {
		t.Fatalf("validateAndProjectEvent valid: %v", err)
	}
	if !proj.recognized || !proj.tainted {
		t.Fatalf("expected recognized and tainted projection, got %+v", proj)
	}

	invalidEv := &turn.Event{
		ID:      "ev-canvas-2",
		Kind:    turn.EventKindCanvasInteraction,
		Payload: json.RawMessage(`{"panel_id":"pnl_1","panel_version":0}`),
	}
	if _, err := validateAndProjectEvent(invalidEv, "owner-1"); err == nil {
		t.Fatalf("expected error for invalid canvas.interaction.v1 payload")
	}
}
