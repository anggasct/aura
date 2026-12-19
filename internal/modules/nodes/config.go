package nodes

import (
	"errors"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	minCommandTimeout = 5 * time.Second
	maxCommandTimeout = 60 * time.Second
	minEventsPerMin   = 10
	maxEventsPerMin   = 1200
	minEventBatch     = 1
	maxEventBatch     = 200
	minEventRetention = 24 * time.Hour
	maxEventRetention = 720 * time.Hour
	minAuditRetention = 168 * time.Hour
	maxAuditRetention = 8760 * time.Hour
	defaultPhotoBytes = 10 * 1024 * 1024
	defaultClipBytes  = 25 * 1024 * 1024
	defaultClipSecs   = 15
	maxPhotoCeiling   = 25 * 1024 * 1024
	maxClipCeiling    = 50 * 1024 * 1024
	maxClipSecCeiling = 30
)

type Config struct {
	Enabled            bool               `json:"enabled"`
	CommandTimeout     configkit.Duration `json:"command_timeout"`
	MaxEventsPerMinute int                `json:"max_events_per_minute"`
	MaxEventBatch      int                `json:"max_event_batch"`
	EventRetention     configkit.Duration `json:"event_retention"`
	AuditRetention     configkit.Duration `json:"audit_retention"`
	MaxPhotoBytes      int64              `json:"max_photo_bytes"`
	MaxClipBytes       int64              `json:"max_clip_bytes"`
	MaxClipSeconds     int                `json:"max_clip_seconds"`
}

func Default() Config {
	return Config{
		Enabled:            true,
		CommandTimeout:     configkit.Duration(20 * time.Second),
		MaxEventsPerMinute: 120,
		MaxEventBatch:      100,
		EventRetention:     configkit.Duration(168 * time.Hour),
		AuditRetention:     configkit.Duration(2160 * time.Hour),
		MaxPhotoBytes:      defaultPhotoBytes,
		MaxClipBytes:       defaultClipBytes,
		MaxClipSeconds:     defaultClipSecs,
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("nodes", "must not be nil")
	}
	var errs []error
	timeout := time.Duration(c.CommandTimeout)
	if timeout < minCommandTimeout || timeout > maxCommandTimeout {
		errs = append(errs, configkit.Invalid("command_timeout", "must be between 5s and 60s"))
	}
	if c.MaxEventsPerMinute < minEventsPerMin || c.MaxEventsPerMinute > maxEventsPerMin {
		errs = append(errs, configkit.Invalid("max_events_per_minute", "must be between 10 and 1200"))
	}
	if c.MaxEventBatch < minEventBatch || c.MaxEventBatch > maxEventBatch {
		errs = append(errs, configkit.Invalid("max_event_batch", "must be between 1 and 200"))
	}
	eventRet := time.Duration(c.EventRetention)
	if eventRet < minEventRetention || eventRet > maxEventRetention {
		errs = append(errs, configkit.Invalid("event_retention", "must be between 24h and 720h"))
	}
	auditRet := time.Duration(c.AuditRetention)
	if auditRet < minAuditRetention || auditRet > maxAuditRetention {
		errs = append(errs, configkit.Invalid("audit_retention", "must be between 168h and 8760h"))
	}
	if c.MaxPhotoBytes <= 0 || c.MaxPhotoBytes > maxPhotoCeiling {
		errs = append(errs, configkit.Invalid("max_photo_bytes", "must be between 1 and 26214400"))
	}
	if c.MaxClipBytes <= 0 || c.MaxClipBytes > maxClipCeiling {
		errs = append(errs, configkit.Invalid("max_clip_bytes", "must be between 1 and 52428800"))
	}
	if c.MaxClipSeconds < 1 || c.MaxClipSeconds > maxClipSecCeiling {
		errs = append(errs, configkit.Invalid("max_clip_seconds", "must be between 1 and 30"))
	}
	return errors.Join(errs...)
}

func (c *Config) EffectiveEnabled(appChannelEnabled bool) bool {
	return c != nil && appChannelEnabled && c.Enabled
}
