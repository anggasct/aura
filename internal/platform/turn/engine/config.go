package runtimeengine

import (
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	MinRunRetention = 24 * time.Hour

	maxActiveTurnsKey           = "runtime.max_active_turns"
	turnTimeoutKey              = "runtime.turn_timeout"
	maxConsecutiveToolErrorsKey = "runtime.max_consecutive_tool_errors"
)

type Config struct {
	MaxActiveTurns           int                `json:"max_active_turns"`
	MaxPendingTurns          int                `json:"max_pending_turns"`
	DeliveryMode             turn.DeliveryMode  `json:"delivery_mode"`
	MaxPendingSteers         int                `json:"max_pending_steers"`
	TurnTimeout              configkit.Duration `json:"turn_timeout"`
	AnswerReserve            configkit.Duration `json:"answer_reserve"`
	MaxConsecutiveToolErrors int                `json:"max_consecutive_tool_errors"`
	MaxToolErrorsPerTurn     int                `json:"max_tool_errors_per_turn"`
	MaxRepeatedToolCalls     int                `json:"max_repeated_tool_calls"`
	LoopOscillationCycles    int                `json:"loop_oscillation_cycles"`
	MaxLoopNudges            int                `json:"max_loop_nudges"`
	ShutdownTimeout          configkit.Duration `json:"shutdown_timeout"`
	RunRetention             configkit.Duration `json:"run_retention"`
}

func Default() Config {
	return Config{
		MaxActiveTurns:           4,
		MaxPendingTurns:          64,
		DeliveryMode:             turn.DeliveryModeQueue,
		MaxPendingSteers:         turn.DefaultMaxPendingSteers,
		TurnTimeout:              configkit.Duration(5 * time.Minute),
		AnswerReserve:            configkit.Duration(30 * time.Second),
		MaxConsecutiveToolErrors: 3,
		MaxToolErrorsPerTurn:     8,
		MaxRepeatedToolCalls:     3,
		LoopOscillationCycles:    2,
		MaxLoopNudges:            1,
		ShutdownTimeout:          configkit.Duration(30 * time.Second),
		RunRetention:             configkit.Duration(720 * time.Hour),
	}
}

func (c *Config) Validate() error {
	if c.MaxActiveTurns <= 0 {
		return configkit.Invalid("max_active_turns", "must be positive")
	}
	if c.MaxPendingTurns < c.MaxActiveTurns {
		return configkit.Invalid("max_pending_turns", "must be at least "+maxActiveTurnsKey)
	}
	if c.DeliveryMode != "" && !turn.IsValidDeliveryMode(c.DeliveryMode) {
		return configkit.Invalid("delivery_mode", "must be one of queue, steer, interrupt")
	}
	if c.MaxPendingSteers < 0 || c.MaxPendingSteers > turn.MaxPendingSteersLimit {
		return configkit.Invalid("max_pending_steers", "must be between 1 and 64")
	}
	if c.TurnTimeout <= 0 {
		return configkit.Invalid("turn_timeout", "must be positive")
	}
	if c.AnswerReserve <= 0 {
		return configkit.Invalid("answer_reserve", "must be positive")
	}
	if c.AnswerReserve >= c.TurnTimeout {
		return configkit.Invalid("answer_reserve", "must be less than "+turnTimeoutKey)
	}
	if c.MaxConsecutiveToolErrors < 1 {
		return configkit.Invalid("max_consecutive_tool_errors", "must be at least 1")
	}
	if c.MaxToolErrorsPerTurn < c.MaxConsecutiveToolErrors {
		return configkit.Invalid("max_tool_errors_per_turn", "must be at least "+maxConsecutiveToolErrorsKey)
	}
	if c.MaxRepeatedToolCalls < 0 || c.MaxRepeatedToolCalls == 1 {
		return configkit.Invalid("max_repeated_tool_calls", "must be 0 or at least 2")
	}
	if c.LoopOscillationCycles < 0 || c.LoopOscillationCycles == 1 {
		return configkit.Invalid("loop_oscillation_cycles", "must be 0 or at least 2")
	}
	if c.MaxLoopNudges < 0 || c.MaxLoopNudges > 3 {
		return configkit.Invalid("max_loop_nudges", "must be between 0 and 3")
	}
	if c.ShutdownTimeout <= 0 {
		return configkit.Invalid("shutdown_timeout", "must be positive")
	}
	if time.Duration(c.RunRetention) < MinRunRetention {
		return configkit.Invalid("run_retention", "must be at least 24h")
	}
	return nil
}
