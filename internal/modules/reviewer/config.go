package reviewer

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	minReviewTimeout   = time.Second
	maxReviewTimeout   = 30 * time.Second
	minAdvisoryTimeout = 500 * time.Millisecond
	maxAdvisoryTimeout = 10 * time.Second
	minOutputTokens    = 64
	maxOutputTokens    = 4096
	minSuggestThresh   = 1
	maxSuggestThresh   = 100
	minSuggestWindow   = 1
	maxSuggestWindow   = 365
)

type BudgetConfig struct {
	DailyCapMicros   int64 `json:"daily_cap_micros"`
	MonthlyCapMicros int64 `json:"monthly_cap_micros"`
}

type DigestConfig struct {
	Enabled       bool   `json:"enabled"`
	ScheduleTime  string `json:"schedule_time"`
	Timezone      string `json:"timezone"`
	SendWhenEmpty bool   `json:"send_when_empty"`
}

type SuggestionsConfig struct {
	Enabled    bool `json:"enabled"`
	Threshold  int  `json:"threshold"`
	WindowDays int  `json:"window_days"`
}

type Config struct {
	Enabled             bool               `json:"enabled"`
	ModelRoute          string             `json:"model_route"`
	Timeout             configkit.Duration `json:"timeout"`
	AdvisoryOnEscalated bool               `json:"advisory_on_escalated"`
	AdvisoryTimeout     configkit.Duration `json:"advisory_timeout"`
	MaxOutputTokens     int                `json:"max_output_tokens"`
	Budget              BudgetConfig       `json:"budget"`
	Digest              DigestConfig       `json:"digest"`
	Suggestions         SuggestionsConfig  `json:"suggestions"`
}

func Default() Config {
	return Config{
		Enabled:             false,
		ModelRoute:          "",
		Timeout:             configkit.Duration(5 * time.Second),
		AdvisoryOnEscalated: true,
		AdvisoryTimeout:     configkit.Duration(3 * time.Second),
		MaxOutputTokens:     512,
		Budget: BudgetConfig{
			DailyCapMicros:   500000,
			MonthlyCapMicros: 10000000,
		},
		Digest: DigestConfig{
			Enabled:       true,
			ScheduleTime:  "09:00",
			Timezone:      "",
			SendWhenEmpty: false,
		},
		Suggestions: SuggestionsConfig{
			Enabled:    true,
			Threshold:  3,
			WindowDays: 14,
		},
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("reviewer", "must not be nil")
	}
	var errs []error
	timeout := time.Duration(c.Timeout)
	if timeout < minReviewTimeout || timeout > maxReviewTimeout {
		errs = append(errs, configkit.Invalid("timeout", "must be between 1s and 30s"))
	}
	advTimeout := time.Duration(c.AdvisoryTimeout)
	if advTimeout < minAdvisoryTimeout || advTimeout > maxAdvisoryTimeout {
		errs = append(errs, configkit.Invalid("advisory_timeout", "must be between 500ms and 10s"))
	}
	if c.MaxOutputTokens < minOutputTokens || c.MaxOutputTokens > maxOutputTokens {
		errs = append(errs, configkit.Invalid("max_output_tokens", "must be between 64 and 4096"))
	}
	if c.Budget.DailyCapMicros < 0 {
		errs = append(errs, configkit.Invalid("budget.daily_cap_micros", "must not be negative"))
	}
	if c.Budget.MonthlyCapMicros < 0 {
		errs = append(errs, configkit.Invalid("budget.monthly_cap_micros", "must not be negative"))
	}
	if c.Digest.ScheduleTime != "" {
		if _, _, err := parseClockTime(c.Digest.ScheduleTime); err != nil {
			errs = append(errs, configkit.Invalid("digest.schedule_time", "must be HH:MM in 24-hour format"))
		}
	}
	if tz := strings.TrimSpace(c.Digest.Timezone); tz != "" {
		if _, err := time.LoadLocation(tz); err != nil {
			errs = append(errs, configkit.Invalid("digest.timezone", "must be a valid IANA timezone"))
		}
	}
	if c.Suggestions.Threshold < minSuggestThresh || c.Suggestions.Threshold > maxSuggestThresh {
		errs = append(errs, configkit.Invalid("suggestions.threshold", "must be between 1 and 100"))
	}
	if c.Suggestions.WindowDays < minSuggestWindow || c.Suggestions.WindowDays > maxSuggestWindow {
		errs = append(errs, configkit.Invalid("suggestions.window_days", "must be between 1 and 365"))
	}
	return errors.Join(errs...)
}

func (c *Config) EffectiveLocation(fallback string) *time.Location {
	for _, candidate := range []string{strings.TrimSpace(c.Digest.Timezone), strings.TrimSpace(fallback)} {
		if candidate == "" {
			continue
		}
		if loc, err := time.LoadLocation(candidate); err == nil {
			return loc
		}
	}
	return time.UTC
}

func parseClockTime(raw string) (hour, minute int, err error) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) != 2 || len(parts[0]) != 2 || len(parts[1]) != 2 {
		return 0, 0, errf(ErrorCodeInvalidArgument, "clock time must be HH:MM")
	}
	h, hErr := strconv.Atoi(parts[0])
	m, mErr := strconv.Atoi(parts[1])
	if hErr != nil || mErr != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, errf(ErrorCodeInvalidArgument, "clock time out of range")
	}
	return h, m, nil
}
