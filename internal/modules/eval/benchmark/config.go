package benchmark

import (
	"errors"
	"math"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	DefaultTrials            = 3
	MinTrials                = 1
	MaxTrials                = 10
	DefaultBudgetMicros      = int64(2000000)
	MaxBudgetMicros          = int64(50000000)
	DefaultMaxFixturesPerRun = 50
	MaxFixturesPerRunLimit   = 200
	DefaultJudgeRoute        = "auxiliary"
	DefaultRubricMinScore    = 0.8

	DefaultMaxPassAt1Drop          = 0.00
	DefaultMaxPassPowKDrop         = 0.05
	DefaultMaxLoopRateIncrease     = 0.00
	DefaultMaxCacheHitRatioDrop    = 0.05
	DefaultMaxCostIncreaseRatio    = 0.20
	DefaultMinCostDeltaMicros      = int64(500)
	DefaultOfflineMinTargetPassAt1 = 1.00
	DefaultLiveMinTargetPassAt1    = 0.67
	MaxCostDeltaFloorMicros        = int64(1000000)
)

type GatePolicy struct {
	MaxPassAt1Drop       float64  `json:"max_pass_at_1_drop"`
	MaxPassPowKDrop      float64  `json:"max_pass_pow_k_drop"`
	MaxLoopRateIncrease  float64  `json:"max_loop_rate_increase"`
	MaxCacheHitRatioDrop float64  `json:"max_cache_hit_ratio_drop"`
	MaxCostIncreaseRatio float64  `json:"max_cost_increase_ratio"`
	MinCostDeltaMicros   int64    `json:"min_cost_delta_micros"`
	MinTargetPassAt1     *float64 `json:"min_target_pass_at_1,omitempty"`
}

func DefaultGatePolicy() GatePolicy {
	return GatePolicy{
		MaxPassAt1Drop:       DefaultMaxPassAt1Drop,
		MaxPassPowKDrop:      DefaultMaxPassPowKDrop,
		MaxLoopRateIncrease:  DefaultMaxLoopRateIncrease,
		MaxCacheHitRatioDrop: DefaultMaxCacheHitRatioDrop,
		MaxCostIncreaseRatio: DefaultMaxCostIncreaseRatio,
		MinCostDeltaMicros:   DefaultMinCostDeltaMicros,
	}
}

func (p *GatePolicy) EffectiveMinTargetPassAt1(mode string) float64 {
	if p.MinTargetPassAt1 != nil {
		return *p.MinTargetPassAt1
	}
	if mode == ModeLiveAB {
		return DefaultLiveMinTargetPassAt1
	}
	return DefaultOfflineMinTargetPassAt1
}

func (p *GatePolicy) Validate() error {
	if p == nil {
		return nil
	}
	var problems []error
	if invalidNonNegFloat(p.MaxPassAt1Drop, 0.5) {
		problems = append(problems, configkit.Invalid("max_pass_at_1_drop", "must be between 0.0 and 0.5"))
	}
	if invalidNonNegFloat(p.MaxPassPowKDrop, 0.5) {
		problems = append(problems, configkit.Invalid("max_pass_pow_k_drop", "must be between 0.0 and 0.5"))
	}
	if invalidNonNegFloat(p.MaxLoopRateIncrease, 0.5) {
		problems = append(problems, configkit.Invalid("max_loop_rate_increase", "must be between 0.0 and 0.5"))
	}
	if invalidNonNegFloat(p.MaxCacheHitRatioDrop, 0.5) {
		problems = append(problems, configkit.Invalid("max_cache_hit_ratio_drop", "must be between 0.0 and 0.5"))
	}
	if invalidNonNegFloat(p.MaxCostIncreaseRatio, 2.0) {
		problems = append(problems, configkit.Invalid("max_cost_increase_ratio", "must be between 0.0 and 2.0"))
	}
	if p.MinCostDeltaMicros < 0 || p.MinCostDeltaMicros > MaxCostDeltaFloorMicros {
		problems = append(problems, configkit.Invalid("min_cost_delta_micros", "must be between 0 and 1000000"))
	}
	if p.MinTargetPassAt1 != nil {
		v := *p.MinTargetPassAt1
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0.0 || v > 1.0 {
			problems = append(problems, configkit.Invalid("min_target_pass_at_1", "must be in (0.0, 1.0]"))
		}
	}
	return errors.Join(problems...)
}

type Config struct {
	Enabled             bool       `json:"enabled"`
	DefaultTrials       int        `json:"default_trials"`
	DefaultBudgetMicros int64      `json:"default_budget_micros"`
	MaxFixturesPerRun   int        `json:"max_fixtures_per_run"`
	Gate                GatePolicy `json:"gate"`
}

func DefaultConfig() Config {
	return Config{
		Enabled:             true,
		DefaultTrials:       DefaultTrials,
		DefaultBudgetMicros: DefaultBudgetMicros,
		MaxFixturesPerRun:   DefaultMaxFixturesPerRun,
		Gate:                DefaultGatePolicy(),
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	var problems []error
	if c.DefaultTrials < MinTrials || c.DefaultTrials > MaxTrials {
		problems = append(problems, configkit.Invalid("default_trials", "must be between 1 and 10"))
	}
	if c.DefaultBudgetMicros < 0 || c.DefaultBudgetMicros > MaxBudgetMicros {
		problems = append(problems, configkit.Invalid("default_budget_micros", "must be between 0 and 50000000"))
	}
	if c.MaxFixturesPerRun < 1 || c.MaxFixturesPerRun > MaxFixturesPerRunLimit {
		problems = append(problems, configkit.Invalid("max_fixtures_per_run", "must be between 1 and 200"))
	}
	if err := c.Gate.Validate(); err != nil {
		problems = append(problems, configkit.Under("gate", err))
	}
	return errors.Join(problems...)
}

func (c *Config) normalized() Config {
	def := DefaultConfig()
	if c == nil {
		return def
	}
	out := *c
	if out.DefaultTrials < MinTrials || out.DefaultTrials > MaxTrials {
		out.DefaultTrials = def.DefaultTrials
	}
	if out.DefaultBudgetMicros < 0 || out.DefaultBudgetMicros > MaxBudgetMicros {
		out.DefaultBudgetMicros = def.DefaultBudgetMicros
	}
	if out.MaxFixturesPerRun < 1 || out.MaxFixturesPerRun > MaxFixturesPerRunLimit {
		out.MaxFixturesPerRun = def.MaxFixturesPerRun
	}
	if out.Gate.Validate() != nil {
		out.Gate = def.Gate
	}
	return out
}

func invalidNonNegFloat(v, maxVal float64) bool {
	return math.IsNaN(v) || math.IsInf(v, 0) || v < 0.0 || v > maxVal
}
