package resilience

import (
	"fmt"
	"math"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	defaultMaxAttempts    = 3
	minMaxAttempts        = 1
	maxMaxAttempts        = 5
	defaultInitialBackoff = 250 * time.Millisecond
	minInitialBackoff     = 10 * time.Millisecond
	maxInitialBackoff     = 10 * time.Second
	defaultMaxBackoff     = 4 * time.Second
	maxAllowedMaxBackoff  = 30 * time.Second
	defaultMultiplier     = 2.0
	minMultiplier         = 1.0
	maxMultiplier         = 4.0
	defaultJitter         = 0.25
	maxJitter             = 0.5

	defaultFailureThreshold   = 5
	minFailureThreshold       = 1
	maxFailureThreshold       = 50
	defaultOpenDuration       = 30 * time.Second
	minOpenDuration           = 5 * time.Second
	maxOpenDuration           = 15 * time.Minute
	defaultMaxOpenDuration    = 5 * time.Minute
	maxAllowedMaxOpenDuration = time.Hour
	defaultMaxRestarts        = 5
	minMaxRestarts            = 1
	maxMaxRestarts            = 20
	defaultCrashWindow        = 5 * time.Minute
	minCrashWindow            = 10 * time.Second
	maxCrashWindow            = time.Hour
	defaultQuarantineCooldown = 15 * time.Minute
	minQuarantineCooldown     = time.Minute
	maxQuarantineCooldown     = 24 * time.Hour
	defaultRestartInitial     = time.Second
	minRestartInitial         = 100 * time.Millisecond
	maxRestartInitial         = 30 * time.Second
	defaultRestartMax         = 30 * time.Second
	maxAllowedRestartMax      = 5 * time.Minute
)

type Config struct {
	ToolRetry         ToolRetryConfig        `json:"tool_retry"`
	DependencyCircuit CircuitConfig          `json:"dependency_circuit"`
	QuarantineAlerts  QuarantineAlertsConfig `json:"quarantine_alerts"`
}

type ToolRetryConfig struct {
	Enabled        bool               `json:"enabled"`
	MaxAttempts    int                `json:"max_attempts"`
	InitialBackoff configkit.Duration `json:"initial_backoff"`
	MaxBackoff     configkit.Duration `json:"max_backoff"`
	Multiplier     float64            `json:"multiplier"`
	Jitter         float64            `json:"jitter"`
}

type CircuitConfig struct {
	FailureThreshold   int                `json:"failure_threshold"`
	OpenDuration       configkit.Duration `json:"open_duration"`
	MaxOpenDuration    configkit.Duration `json:"max_open_duration"`
	MaxRestarts        int                `json:"max_restarts"`
	CrashWindow        configkit.Duration `json:"crash_window"`
	QuarantineCooldown configkit.Duration `json:"quarantine_cooldown"`
	RestartInitial     configkit.Duration `json:"restart_initial_backoff"`
	RestartMax         configkit.Duration `json:"restart_max_backoff"`
}

type QuarantineAlertsConfig struct {
	Enabled bool `json:"enabled"`
}

func DefaultToolRetryConfig() ToolRetryConfig {
	return ToolRetryConfig{
		Enabled:        true,
		MaxAttempts:    defaultMaxAttempts,
		InitialBackoff: configkit.Duration(defaultInitialBackoff),
		MaxBackoff:     configkit.Duration(defaultMaxBackoff),
		Multiplier:     defaultMultiplier,
		Jitter:         defaultJitter,
	}
}

func DefaultCircuitConfig() CircuitConfig {
	return CircuitConfig{
		FailureThreshold:   defaultFailureThreshold,
		OpenDuration:       configkit.Duration(defaultOpenDuration),
		MaxOpenDuration:    configkit.Duration(defaultMaxOpenDuration),
		MaxRestarts:        defaultMaxRestarts,
		CrashWindow:        configkit.Duration(defaultCrashWindow),
		QuarantineCooldown: configkit.Duration(defaultQuarantineCooldown),
		RestartInitial:     configkit.Duration(defaultRestartInitial),
		RestartMax:         configkit.Duration(defaultRestartMax),
	}
}

func Default() Config {
	return Config{
		ToolRetry:         DefaultToolRetryConfig(),
		DependencyCircuit: DefaultCircuitConfig(),
		QuarantineAlerts:  QuarantineAlertsConfig{Enabled: true},
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	if err := c.ToolRetry.Validate(); err != nil {
		return err
	}
	return c.DependencyCircuit.Validate()
}

func (c ToolRetryConfig) Validate() error {
	if c.MaxAttempts < minMaxAttempts || c.MaxAttempts > maxMaxAttempts {
		return fault.New(configkit.ErrorCodeInvalid, fmt.Sprintf("resilience.tool_retry.max_attempts must be between %d and %d", minMaxAttempts, maxMaxAttempts))
	}
	initWait := time.Duration(c.InitialBackoff)
	if initWait < minInitialBackoff || initWait > maxInitialBackoff {
		return fault.New(configkit.ErrorCodeInvalid, fmt.Sprintf("resilience.tool_retry.initial_backoff must be between %s and %s", minInitialBackoff, maxInitialBackoff))
	}
	maxWait := time.Duration(c.MaxBackoff)
	if maxWait < initWait || maxWait > maxAllowedMaxBackoff {
		return fault.New(configkit.ErrorCodeInvalid, fmt.Sprintf("resilience.tool_retry.max_backoff must be between initial_backoff and %s", maxAllowedMaxBackoff))
	}
	if math.IsNaN(c.Multiplier) || math.IsInf(c.Multiplier, 0) || c.Multiplier < minMultiplier || c.Multiplier > maxMultiplier {
		return fault.New(configkit.ErrorCodeInvalid, fmt.Sprintf("resilience.tool_retry.multiplier must be between %.1f and %.1f", minMultiplier, maxMultiplier))
	}
	if math.IsNaN(c.Jitter) || math.IsInf(c.Jitter, 0) || c.Jitter < 0 || c.Jitter > maxJitter {
		return fault.New(configkit.ErrorCodeInvalid, fmt.Sprintf("resilience.tool_retry.jitter must be between 0.0 and %.1f", maxJitter))
	}
	return nil
}

func (c CircuitConfig) Validate() error {
	if c.FailureThreshold < minFailureThreshold || c.FailureThreshold > maxFailureThreshold {
		return fault.New(configkit.ErrorCodeInvalid, fmt.Sprintf("resilience.dependency_circuit.failure_threshold must be between %d and %d", minFailureThreshold, maxFailureThreshold))
	}
	openDur := time.Duration(c.OpenDuration)
	if openDur < minOpenDuration || openDur > maxOpenDuration {
		return fault.New(configkit.ErrorCodeInvalid, fmt.Sprintf("resilience.dependency_circuit.open_duration must be between %s and %s", minOpenDuration, maxOpenDuration))
	}
	maxOpen := time.Duration(c.MaxOpenDuration)
	if maxOpen < openDur || maxOpen > maxAllowedMaxOpenDuration {
		return fault.New(configkit.ErrorCodeInvalid, fmt.Sprintf("resilience.dependency_circuit.max_open_duration must be between open_duration and %s", maxAllowedMaxOpenDuration))
	}
	if c.MaxRestarts < minMaxRestarts || c.MaxRestarts > maxMaxRestarts {
		return fault.New(configkit.ErrorCodeInvalid, fmt.Sprintf("resilience.dependency_circuit.max_restarts must be between %d and %d", minMaxRestarts, maxMaxRestarts))
	}
	crashWin := time.Duration(c.CrashWindow)
	if crashWin < minCrashWindow || crashWin > maxCrashWindow {
		return fault.New(configkit.ErrorCodeInvalid, fmt.Sprintf("resilience.dependency_circuit.crash_window must be between %s and %s", minCrashWindow, maxCrashWindow))
	}
	cooldown := time.Duration(c.QuarantineCooldown)
	if cooldown < minQuarantineCooldown || cooldown > maxQuarantineCooldown {
		return fault.New(configkit.ErrorCodeInvalid, fmt.Sprintf("resilience.dependency_circuit.quarantine_cooldown must be between %s and %s", minQuarantineCooldown, maxQuarantineCooldown))
	}
	restartInit := time.Duration(c.RestartInitial)
	if restartInit < minRestartInitial || restartInit > maxRestartInitial {
		return fault.New(configkit.ErrorCodeInvalid, fmt.Sprintf("resilience.dependency_circuit.restart_initial_backoff must be between %s and %s", minRestartInitial, maxRestartInitial))
	}
	restartMax := time.Duration(c.RestartMax)
	if restartMax < restartInit || restartMax > maxAllowedRestartMax {
		return fault.New(configkit.ErrorCodeInvalid, fmt.Sprintf("resilience.dependency_circuit.restart_max_backoff must be between restart_initial_backoff and %s", maxAllowedRestartMax))
	}
	return nil
}
