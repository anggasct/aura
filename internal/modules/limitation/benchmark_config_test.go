package limitation

import "testing"

func TestBenchmarkConfigValidationBounds(t *testing.T) {
	t.Parallel()

	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate() = %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{name: "trials_zero", mutate: func(c *Config) { c.Benchmark.DefaultTrials = 0 }},
		{name: "trials_too_high", mutate: func(c *Config) { c.Benchmark.DefaultTrials = 11 }},
		{name: "budget_negative", mutate: func(c *Config) { c.Benchmark.DefaultBudgetMicros = -1 }},
		{name: "max_fixtures_zero", mutate: func(c *Config) { c.Benchmark.MaxFixturesPerRun = 0 }},
		{name: "max_pass_at_1_drop_too_high", mutate: func(c *Config) { c.Benchmark.Gate.MaxPassAt1Drop = 0.6 }},
		{name: "max_pass_pow_k_drop_negative", mutate: func(c *Config) { c.Benchmark.Gate.MaxPassPowKDrop = -0.01 }},
		{name: "max_loop_rate_increase_too_high", mutate: func(c *Config) { c.Benchmark.Gate.MaxLoopRateIncrease = 0.51 }},
		{name: "max_cache_hit_ratio_drop_too_high", mutate: func(c *Config) { c.Benchmark.Gate.MaxCacheHitRatioDrop = 0.75 }},
		{name: "max_cost_increase_ratio_too_high", mutate: func(c *Config) { c.Benchmark.Gate.MaxCostIncreaseRatio = 2.5 }},
		{name: "min_cost_delta_negative", mutate: func(c *Config) { c.Benchmark.Gate.MinCostDeltaMicros = -10 }},
		{name: "min_target_pass_at_1_zero", mutate: func(c *Config) {
			v := 0.0
			c.Benchmark.Gate.MinTargetPassAt1 = &v
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := Default()
			tc.mutate(c)
			if err := c.Validate(); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}
