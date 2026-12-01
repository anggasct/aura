package turn_test

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestTaintSourceExecBackground(t *testing.T) {
	t.Parallel()
	if !turn.IsValidTaintSource(turn.TaintSourceExecBackground) {
		t.Fatal("TaintSourceExecBackground must be valid")
	}
	if !turn.IsRequestTaintSource(turn.TaintSourceExecBackground) {
		t.Fatal("TaintSourceExecBackground must be a request taint source")
	}
	if got := (turn.TaintMark{Source: turn.TaintSourceExecBackground}).Label(); got != "a background exec job" {
		t.Fatalf("Label() = %q, want %q", got, "a background exec job")
	}
	req := &turn.TurnRequest{
		Origin:           turn.OriginTerminal,
		PrincipalID:      principal.OwnerID,
		PrincipalClass:   principal.ClassOwner,
		InputTainted:     true,
		InputTaintSource: turn.TaintSourceExecBackground,
	}
	mark, ok := req.AdmissionTaint()
	if !ok || mark.Source != turn.TaintSourceExecBackground {
		t.Fatalf("AdmissionTaint() = (%+v, %v), want (%s, true)", mark, ok, turn.TaintSourceExecBackground)
	}
}

func TestTaintSourceTriggerPayload(t *testing.T) {
	t.Parallel()
	if !turn.IsValidTaintSource(turn.TaintSourceTriggerPayload) {
		t.Fatal("TaintSourceTriggerPayload must be valid")
	}
	if !turn.IsRequestTaintSource(turn.TaintSourceTriggerPayload) {
		t.Fatal("TaintSourceTriggerPayload must be a request taint source")
	}
	if got := (turn.TaintMark{Source: turn.TaintSourceTriggerPayload}).Label(); got != "a trigger pre-check script payload" {
		t.Fatalf("Label() = %q, want %q", got, "a trigger pre-check script payload")
	}
	req := &turn.TurnRequest{
		Origin:           turn.OriginSchedule,
		PrincipalID:      principal.OwnerID,
		PrincipalClass:   principal.ClassOwner,
		InputTainted:     true,
		InputTaintSource: turn.TaintSourceTriggerPayload,
	}
	mark, ok := req.AdmissionTaint()
	if !ok || mark.Source != turn.TaintSourceTriggerPayload {
		t.Fatalf("AdmissionTaint() = (%+v, %v), want (%s, true)", mark, ok, turn.TaintSourceTriggerPayload)
	}
}
