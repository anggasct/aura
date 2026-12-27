package schedule

import (
	"errors"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/wallclock"
)

const (
	DefaultDayReminderTime       = "08:00"
	DefaultMaxCostPerRunMicros   = int64(500_000)
	DefaultMaxParkedRunsPerOwner = 10
	DefaultTestTimeout           = 2 * time.Minute
	minTestTimeout               = 5 * time.Second
	maxTestTimeout               = 10 * time.Minute
)

type Config struct {
	Enabled               bool               `json:"enabled"`
	DefaultTimezone       string             `json:"default_timezone,omitempty"`
	DefaultCatchUpGrace   configkit.Duration `json:"default_catch_up_grace"`
	OccurrenceRetention   configkit.Duration `json:"occurrence_retention"`
	DayReminderTime       string             `json:"day_reminder_time"`
	MaxCostPerRunMicros   int64              `json:"max_cost_per_run_micros"`
	MaxParkedRunsPerOwner int                `json:"max_parked_runs_per_owner"`
	TestTimeout           configkit.Duration `json:"test_timeout"`
}

func Default() Config {
	return Config{
		Enabled:               true,
		DefaultTimezone:       "",
		DefaultCatchUpGrace:   configkit.Duration(15 * time.Minute),
		OccurrenceRetention:   configkit.Duration(720 * time.Hour),
		DayReminderTime:       DefaultDayReminderTime,
		MaxCostPerRunMicros:   DefaultMaxCostPerRunMicros,
		MaxParkedRunsPerOwner: DefaultMaxParkedRunsPerOwner,
		TestTimeout:           configkit.Duration(DefaultTestTimeout),
	}
}

func (c *Config) EffectiveDayReminderTime() string {
	if c == nil || c.DayReminderTime == "" {
		return DefaultDayReminderTime
	}
	return c.DayReminderTime
}

func (c *Config) EffectiveMaxCostPerRunMicros() int64 {
	if c == nil || c.MaxCostPerRunMicros <= 0 {
		return DefaultMaxCostPerRunMicros
	}
	return c.MaxCostPerRunMicros
}

func (c *Config) EffectiveMaxParkedRunsPerOwner() int {
	if c == nil || c.MaxParkedRunsPerOwner <= 0 {
		return DefaultMaxParkedRunsPerOwner
	}
	return c.MaxParkedRunsPerOwner
}

func (c *Config) EffectiveTestTimeout() time.Duration {
	if c == nil || c.TestTimeout <= 0 {
		return DefaultTestTimeout
	}
	return time.Duration(c.TestTimeout)
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("", "must not be nil")
	}
	var problems []error
	if c.DefaultTimezone != "" {
		if _, err := time.LoadLocation(c.DefaultTimezone); err != nil {
			problems = append(problems, configkit.Invalid("default_timezone", "is not a valid IANA timezone"))
		}
	}
	if c.DefaultCatchUpGrace < 0 {
		problems = append(problems, configkit.Invalid("default_catch_up_grace", "must not be negative"))
	}
	if c.OccurrenceRetention <= 0 {
		problems = append(problems, configkit.Invalid("occurrence_retention", "must be positive"))
	}
	if _, _, ok := wallclock.ParseHourMinute(c.DayReminderTime); !ok {
		problems = append(problems, configkit.Invalid("day_reminder_time", "must be 24-hour HH:MM"))
	}
	if c.MaxCostPerRunMicros <= 0 {
		problems = append(problems, configkit.Invalid("max_cost_per_run_micros", "must be positive"))
	}
	if c.MaxParkedRunsPerOwner < 1 || c.MaxParkedRunsPerOwner > 100 {
		problems = append(problems, configkit.Invalid("max_parked_runs_per_owner", "must be between 1 and 100"))
	}
	if time.Duration(c.TestTimeout) < minTestTimeout || time.Duration(c.TestTimeout) > maxTestTimeout {
		problems = append(problems, configkit.Invalid("test_timeout", "must be between 5s and 10m"))
	}
	return errors.Join(problems...)
}
