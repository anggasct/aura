package compaction

import (
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

type Config struct {
	Enabled                    bool               `json:"enabled"`
	RecentCompleteTurns        int                `json:"recent_complete_turns"`
	SafetyMarginTokens         int                `json:"safety_margin_tokens"`
	ConservativeEstimatorRatio float64            `json:"conservative_estimator_ratio"`
	HighWaterRatio             float64            `json:"high_water_ratio"`
	MaxToolExcerptBytes        int                `json:"max_tool_excerpt_bytes"`
	Summary                    SummaryConfig      `json:"summary"`
	AutoCompact                AutoCompactConfig  `json:"auto_compact"`
	MicroCompact               MicroCompactConfig `json:"micro_compact"`
}

type MicroCompactConfig struct {
	Enabled                bool    `json:"enabled"`
	TriggerRatio           float64 `json:"trigger_ratio"`
	MinStridePressureRatio float64 `json:"min_stride_pressure_ratio"`
	KeepRecentToolSteps    int     `json:"keep_recent_tool_steps"`
	BatchStride            int     `json:"batch_stride"`
	MinMaskBytes           int     `json:"min_mask_bytes"`
	HeadPreviewBytes       int     `json:"head_preview_bytes"`
}

type SummaryConfig struct {
	Task            string `json:"task"`
	MaxSourceTokens int    `json:"max_source_tokens"`
	MaxOutputTokens int    `json:"max_output_tokens"`
	MaxConcurrency  int    `json:"max_concurrency"`
	MaxRetries      int    `json:"max_retries"`
}

type AutoCompactConfig struct {
	Enabled              bool               `json:"enabled"`
	MinUncompactedTokens int                `json:"min_uncompacted_tokens"`
	Workers              int                `json:"workers"`
	QueueCapacity        int                `json:"queue_capacity"`
	FailureCooldown      configkit.Duration `json:"failure_cooldown"`
}

func Default() Config {
	return Config{
		Enabled:                    true,
		RecentCompleteTurns:        10,
		SafetyMarginTokens:         1024,
		ConservativeEstimatorRatio: 0.80,
		HighWaterRatio:             0.90,
		MaxToolExcerptBytes:        2048,
		Summary: SummaryConfig{
			Task:            "compression",
			MaxSourceTokens: 32768,
			MaxOutputTokens: 2048,
			MaxConcurrency:  4,
			MaxRetries:      1,
		},
		AutoCompact: AutoCompactConfig{
			Enabled:              true,
			MinUncompactedTokens: 0,
			Workers:              1,
			QueueCapacity:        64,
			FailureCooldown:      configkit.Duration(5 * time.Minute),
		},
		MicroCompact: MicroCompactConfig{
			Enabled:                true,
			TriggerRatio:           0.65,
			MinStridePressureRatio: 0.50,
			KeepRecentToolSteps:    4,
			BatchStride:            4,
			MinMaskBytes:           2048,
			HeadPreviewBytes:       256,
		},
	}
}

func (c *MicroCompactConfig) Validate() error {
	if c == nil {
		return nil
	}
	var problems []error
	if c.TriggerRatio <= 0 || c.TriggerRatio >= 1 {
		problems = append(problems, configkit.Invalid("trigger_ratio", "must be in (0,1)"))
	}
	if c.MinStridePressureRatio < 0 || c.MinStridePressureRatio >= 1 {
		problems = append(problems, configkit.Invalid("min_stride_pressure_ratio", "must be in [0,1)"))
	} else if c.TriggerRatio > 0 && c.TriggerRatio < 1 && c.MinStridePressureRatio > c.TriggerRatio {
		problems = append(problems, configkit.Invalid("min_stride_pressure_ratio", "must not exceed micro_compact.trigger_ratio"))
	}
	if c.KeepRecentToolSteps < 1 || c.KeepRecentToolSteps > 32 {
		problems = append(problems, configkit.Invalid("keep_recent_tool_steps", "must be in [1,32]"))
	}
	if c.BatchStride < 1 || c.BatchStride > 16 {
		problems = append(problems, configkit.Invalid("batch_stride", "must be in [1,16]"))
	}
	if c.MinMaskBytes < 512 || c.MinMaskBytes > 65536 {
		problems = append(problems, configkit.Invalid("min_mask_bytes", "must be in [512,65536]"))
	}
	if c.HeadPreviewBytes < 64 || c.HeadPreviewBytes > 1024 {
		problems = append(problems, configkit.Invalid("head_preview_bytes", "must be in [64,1024]"))
	} else if c.MinMaskBytes > 0 && c.HeadPreviewBytes >= c.MinMaskBytes {
		problems = append(problems, configkit.Invalid("head_preview_bytes", "must be less than micro_compact.min_mask_bytes"))
	}
	return errors.Join(problems...)
}

func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	var problems []error
	if c.RecentCompleteTurns <= 0 {
		problems = append(problems, configkit.Invalid("recent_complete_turns", "must be positive"))
	}
	if c.SafetyMarginTokens <= 0 {
		problems = append(problems, configkit.Invalid("safety_margin_tokens", "must be positive"))
	}
	if c.ConservativeEstimatorRatio <= 0 || c.ConservativeEstimatorRatio >= 1 {
		problems = append(problems, configkit.Invalid("conservative_estimator_ratio", "must be in (0,1)"))
	}
	if c.HighWaterRatio <= 0 || c.HighWaterRatio >= 1 {
		problems = append(problems, configkit.Invalid("high_water_ratio", "must be in (0,1)"))
	}
	if c.ConservativeEstimatorRatio > c.HighWaterRatio {
		problems = append(problems, configkit.Invalid("conservative_estimator_ratio", "must not exceed context.high_water_ratio"))
	}
	if c.MaxToolExcerptBytes <= 0 {
		problems = append(problems, configkit.Invalid("max_tool_excerpt_bytes", "must be positive"))
	}
	if strings.TrimSpace(c.Summary.Task) == "" {
		problems = append(problems, configkit.Invalid("summary.task", "must not be empty"))
	}
	if c.Summary.MaxSourceTokens <= 0 {
		problems = append(problems, configkit.Invalid("summary.max_source_tokens", "must be positive"))
	}
	if c.Summary.MaxOutputTokens <= 0 {
		problems = append(problems, configkit.Invalid("summary.max_output_tokens", "must be positive"))
	}
	if c.Summary.MaxConcurrency < 1 || c.Summary.MaxConcurrency > 8 {
		problems = append(problems, configkit.Invalid("summary.max_concurrency", "must be in [1,8]"))
	}
	if c.Summary.MaxRetries < 0 || c.Summary.MaxRetries > 2 {
		problems = append(problems, configkit.Invalid("summary.max_retries", "must be in [0,2]"))
	}
	if c.AutoCompact.MinUncompactedTokens < 0 {
		problems = append(problems, configkit.Invalid("auto_compact.min_uncompacted_tokens", "must not be negative"))
	}
	if c.AutoCompact.Workers < 1 || c.AutoCompact.Workers > 4 {
		problems = append(problems, configkit.Invalid("auto_compact.workers", "must be in [1,4]"))
	}
	if c.AutoCompact.QueueCapacity < 1 || c.AutoCompact.QueueCapacity > 1024 {
		problems = append(problems, configkit.Invalid("auto_compact.queue_capacity", "must be in [1,1024]"))
	}
	if c.AutoCompact.FailureCooldown < 0 {
		problems = append(problems, configkit.Invalid("auto_compact.failure_cooldown", "must not be negative"))
	}
	if err := configkit.Under("micro_compact", c.MicroCompact.Validate()); err != nil {
		problems = append(problems, err)
	}
	if c.MicroCompact.TriggerRatio > 0 && c.MicroCompact.TriggerRatio < 1 &&
		c.HighWaterRatio > 0 && c.HighWaterRatio < 1 &&
		c.MicroCompact.TriggerRatio > c.HighWaterRatio {
		problems = append(problems, configkit.Invalid("micro_compact.trigger_ratio", "must not exceed context.high_water_ratio"))
	}
	return errors.Join(problems...)
}
