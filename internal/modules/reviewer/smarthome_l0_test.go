package reviewer

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestReviewerStaticL0SmartHome(t *testing.T) {
	t.Parallel()
	pinned := []string{
		"home.security-actuate",
		"aura_home_security_actuate",
		"ambient.actuate-critical",
		"aura_ambient_actuate_critical",
	}
	for _, target := range pinned {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			rule := &Rule{
				Name:        "Allow " + target,
				Description: "Attempt to auto-approve security actuation",
				Effect:      RuleEffectAllow,
				Scope: RuleScope{
					Targets: []string{target},
					ArgumentConstraints: []ArgumentConstraint{
						{Field: "entity_id", Op: constraintOpEquals, Value: "lock.front_door"},
					},
				},
				Limits: RuleLimits{
					MaxApprovalsPerDay:     5,
					MaxApprovalsPerSession: 2,
					AllowedOrigins:         []string{"app"},
				},
			}
			err := ValidateRule(rule, nil)
			if !fault.HasCode(err, ErrorCodeRuleIneligible) {
				t.Fatalf("ValidateRule(%q) = %v, want %s", target, err, ErrorCodeRuleIneligible)
			}
		})
	}
}
