package meetings

import (
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	minRollingNotesInterval  = 15 * time.Second
	maxRollingNotesInterval  = 5 * time.Minute
	minMaxDuration           = 5 * time.Minute
	maxMaxDuration           = 4 * time.Hour
	minWarningBeforeLimit    = 30 * time.Second
	minRetentionDuration     = time.Hour
	maxRetentionDuration     = 365 * 24 * time.Hour
	minSessionCostMicros     = 1000
	maxSessionCostMicros     = 100000000
	defaultBotDisplayNameTpl = "{{.OwnerName}}'s Aura Assistant (Notes)"
)

type Config struct {
	Enabled                 bool               `json:"enabled"`
	DefaultJurisdictionMode string             `json:"default_jurisdiction_mode"`
	BotDisplayNameTemplate  string             `json:"bot_display_name_template"`
	LocalSTTProvider        string             `json:"local_stt_provider"`
	AllowCloudSTTFallback   bool               `json:"allow_cloud_stt_fallback"`
	MinSegmentConfidence    float64            `json:"min_segment_confidence"`
	RollingNotesInterval    configkit.Duration `json:"rolling_notes_interval"`
	MaxDuration             configkit.Duration `json:"max_duration"`
	WarningBeforeLimit      configkit.Duration `json:"warning_before_limit"`
	MaxSessionCostMicros    int64              `json:"max_session_cost_micros"`
	DefaultRetention        configkit.Duration `json:"default_retention"`
	ConfidentialRetention   configkit.Duration `json:"confidential_retention"`
	RetainAudioAllowed      bool               `json:"retain_audio_allowed"`
}

func Default() Config {
	return Config{
		Enabled:                 false,
		DefaultJurisdictionMode: JurisdictionAllParty,
		BotDisplayNameTemplate:  defaultBotDisplayNameTpl,
		LocalSTTProvider:        "",
		AllowCloudSTTFallback:   false,
		MinSegmentConfidence:    0.45,
		RollingNotesInterval:    configkit.Duration(45 * time.Second),
		MaxDuration:             configkit.Duration(2 * time.Hour),
		WarningBeforeLimit:      configkit.Duration(5 * time.Minute),
		MaxSessionCostMicros:    500000,
		DefaultRetention:        configkit.Duration(90 * 24 * time.Hour),
		ConfidentialRetention:   configkit.Duration(7 * 24 * time.Hour),
		RetainAudioAllowed:      false,
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("meetings", "must not be nil")
	}
	var errs []error
	if !ValidJurisdictionMode(c.DefaultJurisdictionMode) {
		errs = append(errs, configkit.Invalid("default_jurisdiction_mode", "must be one_party or all_party"))
	}
	if strings.TrimSpace(c.BotDisplayNameTemplate) == "" {
		errs = append(errs, configkit.Invalid("bot_display_name_template", "must not be empty"))
	}
	if c.MinSegmentConfidence < 0 || c.MinSegmentConfidence > 1 {
		errs = append(errs, configkit.Invalid("min_segment_confidence", "must be between 0.0 and 1.0"))
	}
	if d := time.Duration(c.RollingNotesInterval); d < minRollingNotesInterval || d > maxRollingNotesInterval {
		errs = append(errs, configkit.Invalid("rolling_notes_interval", "must be between 15s and 5m"))
	}
	maxDur := time.Duration(c.MaxDuration)
	if maxDur < minMaxDuration || maxDur > maxMaxDuration {
		errs = append(errs, configkit.Invalid("max_duration", "must be between 5m and 4h"))
	}
	warnBefore := time.Duration(c.WarningBeforeLimit)
	if warnBefore < minWarningBeforeLimit || (maxDur >= minMaxDuration && warnBefore >= maxDur) {
		errs = append(errs, configkit.Invalid("warning_before_limit", "must be at least 30s and less than max_duration"))
	}
	if c.MaxSessionCostMicros < minSessionCostMicros || c.MaxSessionCostMicros > maxSessionCostMicros {
		errs = append(errs, configkit.Invalid("max_session_cost_micros", "must be between 1000 and 100000000"))
	}
	if d := time.Duration(c.DefaultRetention); d < minRetentionDuration || d > maxRetentionDuration {
		errs = append(errs, configkit.Invalid("default_retention", "must be between 1h and 8760h"))
	}
	if d := time.Duration(c.ConfidentialRetention); d < minRetentionDuration || d > maxRetentionDuration {
		errs = append(errs, configkit.Invalid("confidential_retention", "must be between 1h and 8760h"))
	}
	return errors.Join(errs...)
}
