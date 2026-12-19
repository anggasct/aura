package limitation

import (
	"errors"
	"math"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	DefaultAgentReportsPerHour        = 20
	DefaultAgentReportsPerSessionHour = 5
	DefaultApprovalFrictionThreshold  = 5
	DefaultApprovalFrictionWindow     = 168 * time.Hour
	DefaultMaxOccurrencesPerEntry     = 50
	DefaultRetention                  = 2160 * time.Hour

	DefaultEvalBudgetMicros            = 500000
	DefaultEvalMaxCasesPerRun          = 50
	DefaultEvalJudgeRoute              = "auxiliary"
	DefaultEvalMinScore                = 0.8
	DefaultEvalRegressionTolerance     = 0.10
	DefaultEvalAgentProposalsPerHour   = 10
	DefaultEvalAgentProposalsPerSessHr = 3
	MaxEvalBudgetMicros                = 50000000

	DefaultBenchmarkTrials               = 3
	DefaultBenchmarkBudgetMicros         = 2000000
	DefaultBenchmarkMaxFixturesPerRun    = 50
	DefaultBenchmarkMaxPassAt1Drop       = 0.00
	DefaultBenchmarkMaxPassPowKDrop      = 0.05
	DefaultBenchmarkMaxLoopRateIncrease  = 0.00
	DefaultBenchmarkMaxCacheHitRatioDrop = 0.05
	DefaultBenchmarkMaxCostIncreaseRatio = 0.20
	DefaultBenchmarkMinCostDeltaMicros   = 500
	MaxBenchmarkCostDeltaMicros          = 1000000
)

type BenchmarkGateConfig struct {
	MaxPassAt1Drop       float64  `json:"max_pass_at_1_drop"`
	MaxPassPowKDrop      float64  `json:"max_pass_pow_k_drop"`
	MaxLoopRateIncrease  float64  `json:"max_loop_rate_increase"`
	MaxCacheHitRatioDrop float64  `json:"max_cache_hit_ratio_drop"`
	MaxCostIncreaseRatio float64  `json:"max_cost_increase_ratio"`
	MinCostDeltaMicros   int64    `json:"min_cost_delta_micros"`
	MinTargetPassAt1     *float64 `json:"min_target_pass_at_1,omitempty"`
}

func DefaultBenchmarkGateConfig() BenchmarkGateConfig {
	return BenchmarkGateConfig{
		MaxPassAt1Drop:       DefaultBenchmarkMaxPassAt1Drop,
		MaxPassPowKDrop:      DefaultBenchmarkMaxPassPowKDrop,
		MaxLoopRateIncrease:  DefaultBenchmarkMaxLoopRateIncrease,
		MaxCacheHitRatioDrop: DefaultBenchmarkMaxCacheHitRatioDrop,
		MaxCostIncreaseRatio: DefaultBenchmarkMaxCostIncreaseRatio,
		MinCostDeltaMicros:   DefaultBenchmarkMinCostDeltaMicros,
	}
}

func (g *BenchmarkGateConfig) Validate() error {
	if g == nil {
		return nil
	}
	var problems []error
	if math.IsNaN(g.MaxPassAt1Drop) || math.IsInf(g.MaxPassAt1Drop, 0) || g.MaxPassAt1Drop < 0 || g.MaxPassAt1Drop > 0.5 {
		problems = append(problems, configkit.Invalid("max_pass_at_1_drop", "must be between 0.0 and 0.5"))
	}
	if math.IsNaN(g.MaxPassPowKDrop) || math.IsInf(g.MaxPassPowKDrop, 0) || g.MaxPassPowKDrop < 0 || g.MaxPassPowKDrop > 0.5 {
		problems = append(problems, configkit.Invalid("max_pass_pow_k_drop", "must be between 0.0 and 0.5"))
	}
	if math.IsNaN(g.MaxLoopRateIncrease) || math.IsInf(g.MaxLoopRateIncrease, 0) || g.MaxLoopRateIncrease < 0 || g.MaxLoopRateIncrease > 0.5 {
		problems = append(problems, configkit.Invalid("max_loop_rate_increase", "must be between 0.0 and 0.5"))
	}
	if math.IsNaN(g.MaxCacheHitRatioDrop) || math.IsInf(g.MaxCacheHitRatioDrop, 0) || g.MaxCacheHitRatioDrop < 0 || g.MaxCacheHitRatioDrop > 0.5 {
		problems = append(problems, configkit.Invalid("max_cache_hit_ratio_drop", "must be between 0.0 and 0.5"))
	}
	if math.IsNaN(g.MaxCostIncreaseRatio) || math.IsInf(g.MaxCostIncreaseRatio, 0) || g.MaxCostIncreaseRatio < 0 || g.MaxCostIncreaseRatio > 2.0 {
		problems = append(problems, configkit.Invalid("max_cost_increase_ratio", "must be between 0.0 and 2.0"))
	}
	if g.MinCostDeltaMicros < 0 || g.MinCostDeltaMicros > MaxBenchmarkCostDeltaMicros {
		problems = append(problems, configkit.Invalid("min_cost_delta_micros", "must be between 0 and 1000000"))
	}
	if g.MinTargetPassAt1 != nil {
		v := *g.MinTargetPassAt1
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v > 1 {
			problems = append(problems, configkit.Invalid("min_target_pass_at_1", "must be in (0.0, 1.0]"))
		}
	}
	return errors.Join(problems...)
}

type BenchmarkConfig struct {
	Enabled             bool                `json:"enabled"`
	DefaultTrials       int                 `json:"default_trials"`
	DefaultBudgetMicros int64               `json:"default_budget_micros"`
	MaxFixturesPerRun   int                 `json:"max_fixtures_per_run"`
	Gate                BenchmarkGateConfig `json:"gate"`
}

func DefaultBenchmarkConfig() BenchmarkConfig {
	return BenchmarkConfig{
		Enabled:             true,
		DefaultTrials:       DefaultBenchmarkTrials,
		DefaultBudgetMicros: DefaultBenchmarkBudgetMicros,
		MaxFixturesPerRun:   DefaultBenchmarkMaxFixturesPerRun,
		Gate:                DefaultBenchmarkGateConfig(),
	}
}

func (c *BenchmarkConfig) Validate() error {
	if c == nil {
		return nil
	}
	var problems []error
	if c.DefaultTrials < 1 || c.DefaultTrials > 10 {
		problems = append(problems, configkit.Invalid("default_trials", "must be between 1 and 10"))
	}
	if c.DefaultBudgetMicros < 0 || c.DefaultBudgetMicros > MaxEvalBudgetMicros {
		problems = append(problems, configkit.Invalid("default_budget_micros", "must be between 0 and 50000000"))
	}
	if c.MaxFixturesPerRun < 1 || c.MaxFixturesPerRun > 200 {
		problems = append(problems, configkit.Invalid("max_fixtures_per_run", "must be between 1 and 200"))
	}
	if err := c.Gate.Validate(); err != nil {
		problems = append(problems, configkit.Under("gate", err))
	}
	return errors.Join(problems...)
}

type EvalConfig struct {
	DefaultBudgetMicros          int64   `json:"default_budget_micros"`
	MaxCasesPerRun               int     `json:"max_cases_per_run"`
	JudgeRoute                   string  `json:"judge_route"`
	MinScore                     float64 `json:"min_score"`
	RegressionTolerance          float64 `json:"regression_tolerance"`
	AgentProposalsPerHour        int     `json:"agent_proposals_per_hour"`
	AgentProposalsPerSessionHour int     `json:"agent_proposals_per_session_hour"`
}

func DefaultEvalConfig() EvalConfig {
	return EvalConfig{
		DefaultBudgetMicros:          DefaultEvalBudgetMicros,
		MaxCasesPerRun:               DefaultEvalMaxCasesPerRun,
		JudgeRoute:                   DefaultEvalJudgeRoute,
		MinScore:                     DefaultEvalMinScore,
		RegressionTolerance:          DefaultEvalRegressionTolerance,
		AgentProposalsPerHour:        DefaultEvalAgentProposalsPerHour,
		AgentProposalsPerSessionHour: DefaultEvalAgentProposalsPerSessHr,
	}
}

func (c *EvalConfig) Validate() error {
	if c == nil {
		return nil
	}
	var problems []error
	if c.DefaultBudgetMicros < 0 || c.DefaultBudgetMicros > MaxEvalBudgetMicros {
		problems = append(problems, configkit.Invalid("default_budget_micros", "must be between 0 and 50000000"))
	}
	if c.MaxCasesPerRun < 1 || c.MaxCasesPerRun > 200 {
		problems = append(problems, configkit.Invalid("max_cases_per_run", "must be between 1 and 200"))
	}
	if strings.TrimSpace(c.JudgeRoute) != c.JudgeRoute {
		problems = append(problems, configkit.Invalid("judge_route", "must not have leading or trailing whitespace"))
	}
	if math.IsNaN(c.MinScore) || math.IsInf(c.MinScore, 0) || c.MinScore <= 0 || c.MinScore > 1 {
		problems = append(problems, configkit.Invalid("min_score", "must be in (0, 1]"))
	}
	if math.IsNaN(c.RegressionTolerance) || math.IsInf(c.RegressionTolerance, 0) || c.RegressionTolerance < 0 || c.RegressionTolerance > 0.5 {
		problems = append(problems, configkit.Invalid("regression_tolerance", "must be between 0 and 0.5"))
	}
	if c.AgentProposalsPerHour < 1 || c.AgentProposalsPerHour > 30 {
		problems = append(problems, configkit.Invalid("agent_proposals_per_hour", "must be between 1 and 30"))
	}
	if c.AgentProposalsPerSessionHour < 1 || c.AgentProposalsPerSessionHour > 30 {
		problems = append(problems, configkit.Invalid("agent_proposals_per_session_hour", "must be between 1 and 30"))
	}
	if c.AgentProposalsPerSessionHour > c.AgentProposalsPerHour {
		problems = append(problems, configkit.Invalid("agent_proposals_per_session_hour", "must not exceed agent_proposals_per_hour"))
	}
	return errors.Join(problems...)
}

type Config struct {
	Enabled                    bool               `json:"enabled"`
	AgentReportsPerHour        int                `json:"agent_reports_per_hour"`
	AgentReportsPerSessionHour int                `json:"agent_reports_per_session_hour"`
	ApprovalFrictionThreshold  int                `json:"approval_friction_threshold"`
	ApprovalFrictionWindow     configkit.Duration `json:"approval_friction_window"`
	MaxOccurrencesPerEntry     int                `json:"max_occurrences_per_entry"`
	Retention                  configkit.Duration `json:"retention"`
	Eval                       EvalConfig         `json:"eval"`
	Benchmark                  BenchmarkConfig    `json:"benchmark"`
}

func Default() *Config {
	return &Config{
		Enabled:                    true,
		AgentReportsPerHour:        DefaultAgentReportsPerHour,
		AgentReportsPerSessionHour: DefaultAgentReportsPerSessionHour,
		ApprovalFrictionThreshold:  DefaultApprovalFrictionThreshold,
		ApprovalFrictionWindow:     configkit.Duration(DefaultApprovalFrictionWindow),
		MaxOccurrencesPerEntry:     DefaultMaxOccurrencesPerEntry,
		Retention:                  configkit.Duration(DefaultRetention),
		Eval:                       DefaultEvalConfig(),
		Benchmark:                  DefaultBenchmarkConfig(),
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	var problems []error
	if c.AgentReportsPerHour < 1 || c.AgentReportsPerHour > 60 {
		problems = append(problems, configkit.Invalid("agent_reports_per_hour", "must be between 1 and 60"))
	}
	if c.AgentReportsPerSessionHour < 1 || c.AgentReportsPerSessionHour > 60 {
		problems = append(problems, configkit.Invalid("agent_reports_per_session_hour", "must be between 1 and 60"))
	}
	if c.AgentReportsPerSessionHour > c.AgentReportsPerHour {
		problems = append(problems, configkit.Invalid("agent_reports_per_session_hour", "must not exceed agent_reports_per_hour"))
	}
	if c.ApprovalFrictionThreshold < 2 || c.ApprovalFrictionThreshold > 50 {
		problems = append(problems, configkit.Invalid("approval_friction_threshold", "must be between 2 and 50"))
	}
	window := time.Duration(c.ApprovalFrictionWindow)
	if window < time.Hour || window > 720*time.Hour {
		problems = append(problems, configkit.Invalid("approval_friction_window", "must be between 1h and 720h"))
	}
	if c.MaxOccurrencesPerEntry < 5 || c.MaxOccurrencesPerEntry > 500 {
		problems = append(problems, configkit.Invalid("max_occurrences_per_entry", "must be between 5 and 500"))
	}
	retention := time.Duration(c.Retention)
	if retention < 24*time.Hour || retention > 8760*time.Hour {
		problems = append(problems, configkit.Invalid("retention", "must be between 24h and 8760h"))
	}
	if err := c.Eval.Validate(); err != nil {
		problems = append(problems, configkit.Under("eval", err))
	}
	if err := c.Benchmark.Validate(); err != nil {
		problems = append(problems, configkit.Under("benchmark", err))
	}
	return errors.Join(problems...)
}
