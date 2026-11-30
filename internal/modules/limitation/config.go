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
)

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
	return errors.Join(problems...)
}
