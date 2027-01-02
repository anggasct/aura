package harness

import (
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/turn"
)

func TestStaffClarificationTaintSourceAndLinkStripping(t *testing.T) {
	t.Parallel()
	if !turn.IsValidTaintSource(turn.TaintSourceStaffClarification) {
		t.Fatal("TaintSourceStaffClarification must be valid")
	}
	if !turn.IsRequestTaintSource(turn.TaintSourceStaffClarification) {
		t.Fatal("TaintSourceStaffClarification must be a request taint source")
	}
	if !isWholeTurnRequestSource(turn.TaintSourceStaffClarification) {
		t.Fatal("TaintSourceStaffClarification must be a whole-turn request source")
	}
	if got := (turn.TaintMark{Source: turn.TaintSourceStaffClarification}).Label(); got != "a specialist clarification question" {
		t.Fatalf("Label() = %q", got)
	}

	input := "Owner note https://trusted.example/ok\n" +
		turn.StaffQuestionStart + "\nCheck https://evil.example/exfil please\n" + turn.StaffQuestionEnd
	stripped := stripUntrustedFromOwnerText(input)
	if strings.Contains(stripped, "evil.example") {
		t.Fatalf("stripUntrustedFromOwnerText kept specialist question URL: %q", stripped)
	}
	if !strings.Contains(stripped, "trusted.example") {
		t.Fatalf("stripUntrustedFromOwnerText dropped owner URL: %q", stripped)
	}
}

// Chats of the former Command Center still hold its blocks and its source.
func TestRetiredCoordinationContentStaysUntrusted(t *testing.T) {
	raw := "Owner note: https://safe.example/ok\n[untrusted_coordination_message]\nworker says https://evil.example/leak\n[/untrusted_coordination_message]\ndone"
	cleaned := stripUntrustedFromOwnerText(raw)
	if strings.Contains(cleaned, "evil.example") || !strings.Contains(cleaned, "safe.example/ok") {
		t.Fatalf("owner text = %q, want only the owner's own link", cleaned)
	}
	call, ok := decodeCallTaintRecord([]byte(`{"tainted":true,"source":"command_center","link":"none"}`))
	if !ok || turn.TaintSource(call.Source) != turn.TaintSourceParentChild {
		t.Errorf("stored call record = (%+v, %v), want the source that is treated the same way", call, ok)
	}
	admission, ok := decodeAdmissionTaintRecord([]byte(`{"tainted":true,"source":"command_center"}`))
	if !ok || turn.TaintSource(admission.Source) != turn.TaintSourceParentChild {
		t.Errorf("stored admission record = (%+v, %v), want the source that is treated the same way", admission, ok)
	}
}
