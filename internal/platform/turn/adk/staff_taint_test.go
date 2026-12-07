package runtimeadk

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
