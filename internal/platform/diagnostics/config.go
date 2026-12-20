package diagnostics

import (
	"errors"
	"fmt"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	DefaultRetentionDays     = 30
	MinRetentionDays         = 1
	MaxRetentionDays         = 365
	DefaultMaxGroups         = 500
	MinMaxGroups             = 50
	MaxMaxGroups             = 2000
	DefaultMaxEventsPerGroup = 20
)

type Config struct {
	Enabled       bool       `json:"enabled"`
	RetentionDays int        `json:"retention_days"`
	MaxGroups     int        `json:"max_groups"`
	SentryDSNRef  secret.Ref `json:"sentry_dsn_ref,omitzero"`
}

func Default() Config {
	return Config{
		Enabled:       true,
		RetentionDays: DefaultRetentionDays,
		MaxGroups:     DefaultMaxGroups,
	}
}

func (c Config) Validate() error {
	var problems []error
	if c.RetentionDays < MinRetentionDays || c.RetentionDays > MaxRetentionDays {
		problems = append(problems, configkit.Invalid("retention_days", fmt.Sprintf("must be between %d and %d", MinRetentionDays, MaxRetentionDays)))
	}
	if c.MaxGroups < MinMaxGroups || c.MaxGroups > MaxMaxGroups {
		problems = append(problems, configkit.Invalid("max_groups", fmt.Sprintf("must be between %d and %d", MinMaxGroups, MaxMaxGroups)))
	}
	if !c.SentryDSNRef.IsZero() {
		if _, err := secret.ParseRef(c.SentryDSNRef.String()); err != nil {
			problems = append(problems, configkit.Field("sentry_dsn_ref", err))
		}
	}
	return errors.Join(problems...)
}
