package goals

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	auratools "github.com/anggasct/aura/internal/platform/tools"
)

type purchaseCategoryInspector struct{}

func (purchaseCategoryInspector) InspectToolRisk(name string) (ToolRiskInfo, bool) {
	if name == "custom_buy_tool" {
		return ToolRiskInfo{
			Exists:         true,
			ActionCategory: auratools.ActionCategoryPurchase,
		}, true
	}
	return ToolRiskInfo{Exists: true}, true
}

func TestGoalEnvelopeBansAllPurchaseTools(t *testing.T) {
	cfg := Default()
	goal := &Goal{ID: "g1", Title: "Buy supplies", BudgetMicros: 500_000}

	cases := []string{
		"purchase_checkout",
		"aura_purchases_checkout",
		"custom_buy_tool",
	}
	for _, toolName := range cases {
		_, err := CompileProposedEnvelope(&cfg, goal, &ProposedEnvelope{
			AllowedTools:    []string{toolName},
			MaxBudgetMicros: 500_000,
			MaxRuns:         1,
			MaxStepsPerRun:  5,
		}, nil, purchaseCategoryInspector{})
		if !fault.HasCode(err, ErrorCodeEnvelopeForbidden) {
			t.Fatalf("expected envelope_forbidden for %q, got %v", toolName, err)
		}
	}
}
