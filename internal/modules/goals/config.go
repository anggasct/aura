package goals

import (
	"errors"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	minCheckInterval      = 15 * time.Second
	maxCheckInterval      = time.Hour
	minReminderAfter      = time.Hour
	maxReminderAfter      = 168 * time.Hour
	minDeadlineRiskRatio  = 0.05
	maxDeadlineRiskRatio  = 0.50
	minActiveGoals        = 1
	maxActiveGoals        = 100
	minGoalBudgetMicros   = int64(100_000)
	maxGoalBudgetCeiling  = int64(1_000_000_000)
	defaultBudgetMicros   = int64(5_000_000)
	defaultMaxBudgetMicro = int64(50_000_000)
	maxEnvelopeRuns       = 100
	maxEnvelopeSteps      = 50
)

type Config struct {
	Enabled                 bool               `json:"enabled"`
	CheckInterval           configkit.Duration `json:"check_interval"`
	ApprovalReminderAfter   configkit.Duration `json:"approval_reminder_after"`
	DeadlineRiskRatio       float64            `json:"deadline_risk_ratio"`
	MaxActiveGoals          int                `json:"max_active_goals"`
	DefaultGoalBudgetMicros int64              `json:"default_goal_budget_micros"`
	MaxGoalBudgetMicros     int64              `json:"max_goal_budget_micros"`
	DestinationAlias        string             `json:"destination_alias"`
}

func Default() Config {
	return Config{
		Enabled:                 false,
		CheckInterval:           configkit.Duration(2 * time.Minute),
		ApprovalReminderAfter:   configkit.Duration(24 * time.Hour),
		DeadlineRiskRatio:       0.20,
		MaxActiveGoals:          20,
		DefaultGoalBudgetMicros: defaultBudgetMicros,
		MaxGoalBudgetMicros:     defaultMaxBudgetMicro,
		DestinationAlias:        "",
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("goals", "must not be nil")
	}
	var errs []error
	interval := time.Duration(c.CheckInterval)
	if interval < minCheckInterval || interval > maxCheckInterval {
		errs = append(errs, configkit.Invalid("check_interval", "must be between 15s and 1h"))
	}
	reminder := time.Duration(c.ApprovalReminderAfter)
	if reminder < minReminderAfter || reminder > maxReminderAfter {
		errs = append(errs, configkit.Invalid("approval_reminder_after", "must be between 1h and 168h"))
	}
	if c.DeadlineRiskRatio < minDeadlineRiskRatio || c.DeadlineRiskRatio > maxDeadlineRiskRatio {
		errs = append(errs, configkit.Invalid("deadline_risk_ratio", "must be between 0.05 and 0.50"))
	}
	if c.MaxActiveGoals < minActiveGoals || c.MaxActiveGoals > maxActiveGoals {
		errs = append(errs, configkit.Invalid("max_active_goals", "must be between 1 and 100"))
	}
	if c.DefaultGoalBudgetMicros < minGoalBudgetMicros || c.DefaultGoalBudgetMicros > maxGoalBudgetCeiling {
		errs = append(errs, configkit.Invalid("default_goal_budget_micros", "must be between 100000 and 1000000000"))
	}
	if c.MaxGoalBudgetMicros < minGoalBudgetMicros || c.MaxGoalBudgetMicros > maxGoalBudgetCeiling {
		errs = append(errs, configkit.Invalid("max_goal_budget_micros", "must be between 100000 and 1000000000"))
	}
	if c.MaxGoalBudgetMicros < c.DefaultGoalBudgetMicros {
		errs = append(errs, configkit.Invalid("max_goal_budget_micros", "must be greater than or equal to default_goal_budget_micros"))
	}
	return errors.Join(errs...)
}
