package usage

import (
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

type Config struct {
	Currency                           string             `json:"currency"`
	DailyBudgetMicros                  int64              `json:"daily_budget_micros"`
	MonthlyBudgetMicros                int64              `json:"monthly_budget_micros"`
	ProactiveDailyBudgetMicros         int64              `json:"proactive_daily_budget_micros"`
	ProactiveMonthlyBudgetMicros       int64              `json:"proactive_monthly_budget_micros"`
	SelfImprovementDailyBudgetMicros   int64              `json:"self_improvement_daily_budget_micros"`
	SelfImprovementMonthlyBudgetMicros int64              `json:"self_improvement_monthly_budget_micros"`
	ConsolidationDailyBudgetMicros     int64              `json:"consolidation_daily_budget_micros"`
	ConsolidationMonthlyBudgetMicros   int64              `json:"consolidation_monthly_budget_micros"`
	ReservationTTL                     configkit.Duration `json:"reservation_ttl"`
}

func Default() Config {
	return Config{
		Currency:                           "USD",
		DailyBudgetMicros:                  10000000,
		MonthlyBudgetMicros:                200000000,
		ProactiveDailyBudgetMicros:         1000000,
		ProactiveMonthlyBudgetMicros:       20000000,
		SelfImprovementDailyBudgetMicros:   1000000,
		SelfImprovementMonthlyBudgetMicros: 15000000,
		ConsolidationDailyBudgetMicros:     500000,
		ConsolidationMonthlyBudgetMicros:   10000000,
		ReservationTTL:                     configkit.Duration(time.Hour),
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("", "must not be nil")
	}
	if c.Currency == "" {
		return configkit.Invalid("currency", "must not be empty")
	}
	if c.DailyBudgetMicros < 0 {
		return configkit.Invalid("daily_budget_micros", "must not be negative")
	}
	if c.MonthlyBudgetMicros < 0 {
		return configkit.Invalid("monthly_budget_micros", "must not be negative")
	}
	if c.ProactiveDailyBudgetMicros < 0 {
		return configkit.Invalid("proactive_daily_budget_micros", "must not be negative")
	}
	if c.ProactiveMonthlyBudgetMicros < 0 {
		return configkit.Invalid("proactive_monthly_budget_micros", "must not be negative")
	}
	if c.SelfImprovementDailyBudgetMicros < 0 {
		return configkit.Invalid("self_improvement_daily_budget_micros", "must not be negative")
	}
	if c.SelfImprovementMonthlyBudgetMicros < 0 {
		return configkit.Invalid("self_improvement_monthly_budget_micros", "must not be negative")
	}
	if c.ConsolidationDailyBudgetMicros < 0 {
		return configkit.Invalid("consolidation_daily_budget_micros", "must not be negative")
	}
	if c.ConsolidationMonthlyBudgetMicros < 0 {
		return configkit.Invalid("consolidation_monthly_budget_micros", "must not be negative")
	}
	if c.ReservationTTL <= 0 {
		return configkit.Invalid("reservation_ttl", "must be positive")
	}
	return nil
}
