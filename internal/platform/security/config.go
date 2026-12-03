package security

import (
	"errors"

	"github.com/anggasct/aura/internal/platform/configkit"
)

type ApprovalMode string

const (
	ApprovalModeStrict   ApprovalMode = "strict"
	ApprovalModeAutoSafe ApprovalMode = "auto_safe"
	ApprovalModeBypass   ApprovalMode = "bypass"
)

func (m ApprovalMode) Valid() bool {
	switch m {
	case ApprovalModeStrict, ApprovalModeAutoSafe, ApprovalModeBypass:
		return true
	}
	return false
}

type SandboxMode string

const (
	SandboxModeEnforce SandboxMode = "enforce"
	SandboxModeNone    SandboxMode = "none"
)

func (m SandboxMode) Valid() bool {
	switch m {
	case SandboxModeEnforce, SandboxModeNone:
		return true
	}
	return false
}

type Config struct {
	ApprovalMode ApprovalMode `json:"approval_mode"`
	SandboxMode  SandboxMode  `json:"sandbox_mode"`
}

func Default() Config {
	return Config{
		ApprovalMode: ApprovalModeAutoSafe,
		SandboxMode:  SandboxModeEnforce,
	}
}

func (c Config) Validate() error {
	var problems []error
	if !c.ApprovalMode.Valid() {
		problems = append(problems, configkit.Invalid("approval_mode", "must be strict, auto_safe, or bypass"))
	}
	if !c.SandboxMode.Valid() {
		problems = append(problems, configkit.Invalid("sandbox_mode", "must be enforce or none"))
	}
	return errors.Join(problems...)
}
