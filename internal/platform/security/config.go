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

func (m ApprovalMode) Label() string {
	switch m {
	case ApprovalModeStrict:
		return "Ask about everything"
	case ApprovalModeAutoSafe:
		return "Ask about risky things"
	case ApprovalModeBypass:
		return "Don't ask"
	default:
		return "Ask about risky things"
	}
}

func (m ApprovalMode) Description() string {
	switch m {
	case ApprovalModeStrict:
		return "You approve every command, change, and message. Reading stays free. Safest, but slow."
	case ApprovalModeAutoSafe:
		return "Aura reads and searches freely. It asks before changing your system, sending, or deleting."
	case ApprovalModeBypass:
		return "Aura does the whole job alone. It still asks before buying, and before sending or deleting when other people's text is involved."
	default:
		return "Aura reads and searches freely. It asks before changing your system, sending, or deleting."
	}
}

func ApprovalRank(m ApprovalMode) int {
	switch m {
	case ApprovalModeStrict:
		return 3
	case ApprovalModeAutoSafe:
		return 2
	case ApprovalModeBypass:
		return 1
	default:
		return 2
	}
}

func IsApprovalLoosening(before, after ApprovalMode) bool {
	return ApprovalRank(after) < ApprovalRank(before)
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

func (m SandboxMode) Label() string {
	switch m {
	case SandboxModeNone:
		return "Full access"
	default:
		return "Protected area"
	}
}

func SandboxRank(m SandboxMode) int {
	switch m {
	case SandboxModeEnforce:
		return 2
	case SandboxModeNone:
		return 1
	default:
		return 2
	}
}

func IsSandboxLoosening(before, after SandboxMode) bool {
	return SandboxRank(after) < SandboxRank(before)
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
