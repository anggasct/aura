package constitution

import (
	"errors"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	DefaultDeadManGraceHours = 72
	MinDeadManGraceHours     = 72
	MaxDeadManGraceHours     = 24 * 30
)

type Config struct {
	Enabled           bool   `json:"enabled"`
	Required          bool   `json:"required"`
	AnchorPath        string `json:"anchor_path"`
	DeadManGraceHours int    `json:"dead_man_grace_hours"`
}

func Default() Config {
	return Config{
		Enabled:           false,
		Required:          false,
		AnchorPath:        "",
		DeadManGraceHours: DefaultDeadManGraceHours,
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("", "must not be nil")
	}
	var problems []error
	if c.DeadManGraceHours < MinDeadManGraceHours || c.DeadManGraceHours > MaxDeadManGraceHours {
		problems = append(problems, configkit.Invalid("dead_man_grace_hours", "must be between 72 and 720"))
	}
	return errors.Join(problems...)
}
