package commandcenter

import (
	"errors"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	defaultMaxActiveRunsPerSession = 1
	maxActiveRunsPerSessionCap     = 3

	defaultMaxActiveRunsGlobal = 4
	maxActiveRunsGlobalCap     = 16

	defaultMaxWorkersPerRun = 4
	maxWorkersPerRunCap     = 12

	defaultMaxMessagesPerRun = 64
	minMessagesPerRun        = 8
	maxMessagesPerRunCap     = 512

	defaultMaxStepsPerRun = 12
	minStepsPerRun        = 3
	maxStepsPerRunCap     = 24

	defaultMaxRunDuration = 30 * time.Minute
	minRunDuration        = time.Minute
	maxRunDurationCap     = 4 * time.Hour

	defaultMaxTokensPerRun = int64(250000)
	minTokensPerRun        = int64(1000)
	maxTokensPerRunCap     = int64(10000000)

	defaultMaxCostMicrosPerRun = int64(5000000)
	maxCostMicrosPerRunCap     = int64(500000000)

	defaultMaxWakeupDepth = 4
	maxWakeupDepthCap     = 8

	defaultMaxVerificationRounds = 2
	maxVerificationRoundsCap     = 5

	defaultRetentionTTL = 336 * time.Hour
	minRetentionTTL     = 24 * time.Hour
	maxRetentionTTLCap  = 2160 * time.Hour
)

type Config struct {
	Enabled                 bool               `json:"enabled"`
	MaxActiveRunsPerSession int                `json:"max_active_runs_per_session"`
	MaxActiveRunsGlobal     int                `json:"max_active_runs_global"`
	MaxWorkersPerRun        int                `json:"max_workers_per_run"`
	MaxMessagesPerRun       int                `json:"max_messages_per_run"`
	MaxStepsPerRun          int                `json:"max_steps_per_run"`
	MaxRunDuration          configkit.Duration `json:"max_run_duration"`
	MaxTokensPerRun         int64              `json:"max_tokens_per_run"`
	MaxCostMicrosPerRun     int64              `json:"max_cost_micros_per_run"`
	MaxWakeupDepth          int                `json:"max_wakeup_depth"`
	MaxVerificationRounds   int                `json:"max_verification_rounds"`
	RetentionTTL            configkit.Duration `json:"retention_ttl"`
}

func Default() *Config {
	return &Config{
		Enabled:                 false,
		MaxActiveRunsPerSession: defaultMaxActiveRunsPerSession,
		MaxActiveRunsGlobal:     defaultMaxActiveRunsGlobal,
		MaxWorkersPerRun:        defaultMaxWorkersPerRun,
		MaxMessagesPerRun:       defaultMaxMessagesPerRun,
		MaxStepsPerRun:          defaultMaxStepsPerRun,
		MaxRunDuration:          configkit.Duration(defaultMaxRunDuration),
		MaxTokensPerRun:         defaultMaxTokensPerRun,
		MaxCostMicrosPerRun:     defaultMaxCostMicrosPerRun,
		MaxWakeupDepth:          defaultMaxWakeupDepth,
		MaxVerificationRounds:   defaultMaxVerificationRounds,
		RetentionTTL:            configkit.Duration(defaultRetentionTTL),
	}
}

func (c *Config) Validate() error {
	if c == nil || !c.Enabled {
		return nil
	}
	var problems []error
	if c.MaxActiveRunsPerSession < 1 || c.MaxActiveRunsPerSession > maxActiveRunsPerSessionCap {
		problems = append(problems, configkit.Invalid("command_center.max_active_runs_per_session", "must be between 1 and 3"))
	}
	if c.MaxActiveRunsGlobal < 1 || c.MaxActiveRunsGlobal > maxActiveRunsGlobalCap {
		problems = append(problems, configkit.Invalid("command_center.max_active_runs_global", "must be between 1 and 16"))
	}
	if c.MaxWorkersPerRun < 1 || c.MaxWorkersPerRun > maxWorkersPerRunCap {
		problems = append(problems, configkit.Invalid("command_center.max_workers_per_run", "must be between 1 and 12"))
	}
	if c.MaxMessagesPerRun < minMessagesPerRun || c.MaxMessagesPerRun > maxMessagesPerRunCap {
		problems = append(problems, configkit.Invalid("command_center.max_messages_per_run", "must be between 8 and 512"))
	}
	if c.MaxStepsPerRun < minStepsPerRun || c.MaxStepsPerRun > maxStepsPerRunCap {
		problems = append(problems, configkit.Invalid("command_center.max_steps_per_run", "must be between 3 and 24"))
	}
	runDur := time.Duration(c.MaxRunDuration)
	if runDur < minRunDuration || runDur > maxRunDurationCap {
		problems = append(problems, configkit.Invalid("command_center.max_run_duration", "must be between 1m and 4h"))
	}
	if c.MaxTokensPerRun < minTokensPerRun || c.MaxTokensPerRun > maxTokensPerRunCap {
		problems = append(problems, configkit.Invalid("command_center.max_tokens_per_run", "must be between 1000 and 10000000"))
	}
	if c.MaxCostMicrosPerRun < 0 || c.MaxCostMicrosPerRun > maxCostMicrosPerRunCap {
		problems = append(problems, configkit.Invalid("command_center.max_cost_micros_per_run", "must be between 0 and 500000000"))
	}
	if c.MaxWakeupDepth < 1 || c.MaxWakeupDepth > maxWakeupDepthCap {
		problems = append(problems, configkit.Invalid("command_center.max_wakeup_depth", "must be between 1 and 8"))
	}
	if c.MaxVerificationRounds < 1 || c.MaxVerificationRounds > maxVerificationRoundsCap {
		problems = append(problems, configkit.Invalid("command_center.max_verification_rounds", "must be between 1 and 5"))
	}
	retTTL := time.Duration(c.RetentionTTL)
	if retTTL < minRetentionTTL || retTTL > maxRetentionTTLCap {
		problems = append(problems, configkit.Invalid("command_center.retention_ttl", "must be between 24h and 2160h"))
	}
	return errors.Join(problems...)
}
