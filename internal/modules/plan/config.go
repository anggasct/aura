package plan

import (
	"fmt"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	DefaultMaxSteps          = 32
	MinMaxSteps              = 1
	MaxMaxSteps              = 128
	DefaultApprovalTTL       = 10 * time.Minute
	MaxApprovalTTL           = 24 * time.Hour
	DefaultMaxStepTitleBytes = 256
	MinMaxStepTitleBytes     = 16
	MaxMaxStepTitleBytes     = 1024
)

type Config struct {
	Enabled           bool               `json:"enabled"`
	MaxSteps          int                `json:"max_steps"`
	ApprovalTTL       configkit.Duration `json:"approval_ttl"`
	MaxStepTitleBytes int                `json:"max_step_title_bytes"`
}

func Default() Config {
	return Config{
		Enabled:           true,
		MaxSteps:          DefaultMaxSteps,
		ApprovalTTL:       configkit.Duration(DefaultApprovalTTL),
		MaxStepTitleBytes: DefaultMaxStepTitleBytes,
	}
}

func (c Config) Validate() error {
	if c.MaxSteps < MinMaxSteps || c.MaxSteps > MaxMaxSteps {
		return fmt.Errorf("plan.max_steps must be between %d and %d", MinMaxSteps, MaxMaxSteps)
	}
	ttl := time.Duration(c.ApprovalTTL)
	if ttl <= 0 || ttl > MaxApprovalTTL {
		return fmt.Errorf("plan.approval_ttl must be positive and at most %s", MaxApprovalTTL)
	}
	if c.MaxStepTitleBytes < MinMaxStepTitleBytes || c.MaxStepTitleBytes > MaxMaxStepTitleBytes {
		return fmt.Errorf("plan.max_step_title_bytes must be between %d and %d", MinMaxStepTitleBytes, MaxMaxStepTitleBytes)
	}
	return nil
}
