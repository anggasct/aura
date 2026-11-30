package limitation_test

import (
	"testing"

	"github.com/anggasct/aura/internal/modules/limitation"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
)

func TestEvalConfigValidateBounds(t *testing.T) {
	t.Parallel()
	if err := limitation.Default().Validate(); err != nil {
		t.Fatalf("Default().Validate(): %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*limitation.EvalConfig)
	}{
		{name: "negative budget", mutate: func(c *limitation.EvalConfig) { c.DefaultBudgetMicros = -1 }},
		{name: "budget over max", mutate: func(c *limitation.EvalConfig) { c.DefaultBudgetMicros = limitation.MaxEvalBudgetMicros + 1 }},
		{name: "zero max cases", mutate: func(c *limitation.EvalConfig) { c.MaxCasesPerRun = 0 }},
		{name: "max cases over 200", mutate: func(c *limitation.EvalConfig) { c.MaxCasesPerRun = 201 }},
		{name: "min_score zero", mutate: func(c *limitation.EvalConfig) { c.MinScore = 0 }},
		{name: "min_score over 1", mutate: func(c *limitation.EvalConfig) { c.MinScore = 1.01 }},
		{name: "tolerance negative", mutate: func(c *limitation.EvalConfig) { c.RegressionTolerance = -0.01 }},
		{name: "tolerance over 0.5", mutate: func(c *limitation.EvalConfig) { c.RegressionTolerance = 0.51 }},
		{name: "proposals per hour zero", mutate: func(c *limitation.EvalConfig) { c.AgentProposalsPerHour = 0 }},
		{name: "proposals per hour over 30", mutate: func(c *limitation.EvalConfig) { c.AgentProposalsPerHour = 31 }},
		{name: "proposals per session zero", mutate: func(c *limitation.EvalConfig) { c.AgentProposalsPerSessionHour = 0 }},
		{name: "proposals per session over per hour", mutate: func(c *limitation.EvalConfig) {
			c.AgentProposalsPerHour = 5
			c.AgentProposalsPerSessionHour = 6
		}},
		{name: "judge_route whitespace", mutate: func(c *limitation.EvalConfig) { c.JudgeRoute = " auxiliary " }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := limitation.Default()
			tc.mutate(&cfg.Eval)
			err := cfg.Validate()
			if err == nil {
				t.Fatalf("Validate() accepted %s", tc.name)
			}
			if !fault.HasCode(err, configkit.ErrorCodeInvalid) {
				t.Fatalf("Validate() err = %v, want %s", err, configkit.ErrorCodeInvalid)
			}
		})
	}
}
