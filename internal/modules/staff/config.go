package staff

import (
	"errors"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	defaultMaxFanOut               = 4
	maxFanOutCap                   = 8
	defaultClarificationTimeout    = 10 * time.Minute
	minClarificationTimeout        = 30 * time.Second
	maxClarificationTimeout        = time.Hour
	defaultMaxClarificationsPerRun = 3
	maxClarificationsPerRunCap     = 10
	defaultRetentionTTL            = 336 * time.Hour
	minRetentionTTL                = 24 * time.Hour
	maxRetentionTTLCap             = 2160 * time.Hour
	defaultStaffBudgetTokens       = 64000
	minStaffBudgetTokens           = 16000
	maxStaffBudgetTokens           = 1000000
	defaultMinBudgetTokensFloor    = 32000
	minBudgetTokensFloorLower      = 4000
	maxBudgetTokensFloorUpper      = 256000
)

type Config struct {
	Enabled                   bool               `json:"enabled"`
	MaxFanOut                 int                `json:"max_fan_out"`
	ClarificationTimeout      configkit.Duration `json:"clarification_timeout"`
	MaxClarificationsPerChild int                `json:"max_clarifications_per_child"`
	RetentionTTL              configkit.Duration `json:"retention_ttl"`
	IncludeRosterInContext    bool               `json:"include_roster_in_context"`
	DefaultBudgetTokens       int64              `json:"default_budget_tokens"`
	MinBudgetTokensFloor      int64              `json:"min_budget_tokens_floor"`
}

func Default() *Config {
	return &Config{
		Enabled:                   false,
		MaxFanOut:                 defaultMaxFanOut,
		ClarificationTimeout:      configkit.Duration(defaultClarificationTimeout),
		MaxClarificationsPerChild: defaultMaxClarificationsPerRun,
		RetentionTTL:              configkit.Duration(defaultRetentionTTL),
		IncludeRosterInContext:    true,
		DefaultBudgetTokens:       defaultStaffBudgetTokens,
		MinBudgetTokensFloor:      defaultMinBudgetTokensFloor,
	}
}

func (c *Config) Validate() error {
	if c == nil || !c.Enabled {
		return nil
	}
	var problems []error
	if c.MaxFanOut < 1 || c.MaxFanOut > maxFanOutCap {
		problems = append(problems, configkit.Invalid("staff.max_fan_out", "must be between 1 and 8"))
	}
	timeout := time.Duration(c.ClarificationTimeout)
	if timeout < minClarificationTimeout || timeout > maxClarificationTimeout {
		problems = append(problems, configkit.Invalid("staff.clarification_timeout", "must be between 30s and 1h"))
	}
	if c.MaxClarificationsPerChild < 1 || c.MaxClarificationsPerChild > maxClarificationsPerRunCap {
		problems = append(problems, configkit.Invalid("staff.max_clarifications_per_child", "must be between 1 and 10"))
	}
	ttl := time.Duration(c.RetentionTTL)
	if ttl < minRetentionTTL || ttl > maxRetentionTTLCap {
		problems = append(problems, configkit.Invalid("staff.retention_ttl", "must be between 24h and 2160h"))
	}
	if c.DefaultBudgetTokens < minStaffBudgetTokens || c.DefaultBudgetTokens > maxStaffBudgetTokens {
		problems = append(problems, configkit.Invalid("staff.default_budget_tokens", "must be between 16000 and 1000000"))
	}
	if c.MinBudgetTokensFloor < minBudgetTokensFloorLower || c.MinBudgetTokensFloor > maxBudgetTokensFloorUpper {
		problems = append(problems, configkit.Invalid("staff.min_budget_tokens_floor", "must be between 4000 and 256000"))
	} else if c.DefaultBudgetTokens >= minStaffBudgetTokens && c.MinBudgetTokensFloor > c.DefaultBudgetTokens {
		problems = append(problems, configkit.Invalid("staff.min_budget_tokens_floor", "must be less than or equal to staff.default_budget_tokens"))
	}
	return errors.Join(problems...)
}
