package limitation

import (
	"errors"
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
)

type Config struct {
	Enabled                    bool               `json:"enabled"`
	AgentReportsPerHour        int                `json:"agent_reports_per_hour"`
	AgentReportsPerSessionHour int                `json:"agent_reports_per_session_hour"`
	ApprovalFrictionThreshold  int                `json:"approval_friction_threshold"`
	ApprovalFrictionWindow     configkit.Duration `json:"approval_friction_window"`
	MaxOccurrencesPerEntry     int                `json:"max_occurrences_per_entry"`
	Retention                  configkit.Duration `json:"retention"`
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
	return errors.Join(problems...)
}
