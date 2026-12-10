package harness

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/usage"
)

func TestSelfImproveOriginTaintAndBudgetPoolResolution(t *testing.T) {
	t.Parallel()

	if !turn.OriginSelfImprove.Unattended() {
		t.Fatal("OriginSelfImprove must be unattended")
	}
	if !turn.IsValidTaintSource(turn.TaintSourceSelfImprove) {
		t.Fatal("TaintSourceSelfImprove must be a valid taint source")
	}
	if !turn.IsRequestTaintSource(turn.TaintSourceSelfImprove) {
		t.Fatal("TaintSourceSelfImprove must be a request taint source")
	}
	if !isWholeTurnRequestSource(turn.TaintSourceSelfImprove) {
		t.Fatal("TaintSourceSelfImprove must be a whole-turn request taint source")
	}

	req := &turn.TurnRequest{Origin: turn.OriginSelfImprove}
	mark, tainted := req.AdmissionTaint()
	if !tainted || mark.Source != turn.TaintSourceSelfImprove {
		t.Fatalf("AdmissionTaint() = (%+v, %v), want (%s, true)", mark, tainted, turn.TaintSourceSelfImprove)
	}
	if label := mark.Label(); label != "a self-improvement cycle" {
		t.Fatalf("TaintMark.Label() = %q, want %q", label, "a self-improvement cycle")
	}

	raw := "owner link https://owner.example/ok " +
		turn.SelfImproveDataStart + " source=limitation]https://evil.example/payload" +
		turn.SelfImproveDataEnd + " done"
	cleaned := stripUntrustedFromOwnerText(raw)
	if cleaned == raw || cleaned == "" {
		t.Fatalf("stripUntrustedFromOwnerText did not strip self-improve block: %q", cleaned)
	}
	if got := resolveTurnBudgetPool("", turn.OriginSelfImprove); got != usage.PoolSelfImprovement {
		t.Fatalf("resolveTurnBudgetPool(OriginSelfImprove) = %q, want %q", got, usage.PoolSelfImprovement)
	}
	parent := &usage.Attribution{BudgetPool: usage.PoolSelfImprovement, ScopeKey: "self_improve:prop-1"}
	if got := resolveTurnBudgetPoolWithParent("", turn.OriginTerminal, parent); got != usage.PoolSelfImprovement {
		t.Fatalf("resolveTurnBudgetPoolWithParent() = %q, want %q", got, usage.PoolSelfImprovement)
	}
}
