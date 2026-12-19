package ambient

import (
	"errors"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	minPayloadBytes       = 1024
	maxPayloadBytes       = 262144
	minPerNodeRatePerSec  = 1
	maxPerNodeRatePerSec  = 100
	minPerNodeBurst       = 1
	maxPerNodeBurst       = 500
	minGlobalQueueCap     = 64
	maxGlobalQueueCap     = 16384
	minEscalationsPerHour = 1
	maxEscalationsPerHour = 1000
	minEventRetentionTTL  = time.Hour
	maxEventRetentionTTL  = 168 * time.Hour
	minClockSkew          = 5 * time.Second
	maxClockSkew          = 300 * time.Second
	minActuationTimeout   = time.Second
	maxActuationTimeout   = 30 * time.Second
	minLeaseMaxTTL        = 5 * time.Second
	maxLeaseMaxTTL        = 60 * time.Second
)

type Config struct {
	Enabled               bool               `json:"enabled"`
	MaxPayloadBytes       int                `json:"max_payload_bytes"`
	PerNodeRatePerSec     int                `json:"per_node_rate_per_sec"`
	PerNodeBurst          int                `json:"per_node_burst"`
	GlobalQueueCap        int                `json:"global_queue_cap"`
	MaxEscalationsPerHour int                `json:"max_escalations_per_hour"`
	EventRetentionTTL     configkit.Duration `json:"event_retention_ttl"`
	MaxClockSkew          configkit.Duration `json:"max_clock_skew"`
	ActuationTimeout      configkit.Duration `json:"actuation_timeout"`
	LeaseMaxTTL           configkit.Duration `json:"lease_max_ttl"`
}

func Default() Config {
	return Config{
		Enabled:               false,
		MaxPayloadBytes:       65536,
		PerNodeRatePerSec:     5,
		PerNodeBurst:          20,
		GlobalQueueCap:        1024,
		MaxEscalationsPerHour: 60,
		EventRetentionTTL:     configkit.Duration(24 * time.Hour),
		MaxClockSkew:          configkit.Duration(60 * time.Second),
		ActuationTimeout:      configkit.Duration(10 * time.Second),
		LeaseMaxTTL:           configkit.Duration(60 * time.Second),
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("ambient", "must not be nil")
	}
	var errs []error
	if c.MaxPayloadBytes < minPayloadBytes || c.MaxPayloadBytes > maxPayloadBytes {
		errs = append(errs, configkit.Invalid("max_payload_bytes", "must be between 1024 and 262144"))
	}
	if c.PerNodeRatePerSec < minPerNodeRatePerSec || c.PerNodeRatePerSec > maxPerNodeRatePerSec {
		errs = append(errs, configkit.Invalid("per_node_rate_per_sec", "must be between 1 and 100"))
	}
	if c.PerNodeBurst < minPerNodeBurst || c.PerNodeBurst > maxPerNodeBurst {
		errs = append(errs, configkit.Invalid("per_node_burst", "must be between 1 and 500"))
	}
	if c.GlobalQueueCap < minGlobalQueueCap || c.GlobalQueueCap > maxGlobalQueueCap {
		errs = append(errs, configkit.Invalid("global_queue_cap", "must be between 64 and 16384"))
	}
	if c.MaxEscalationsPerHour < minEscalationsPerHour || c.MaxEscalationsPerHour > maxEscalationsPerHour {
		errs = append(errs, configkit.Invalid("max_escalations_per_hour", "must be between 1 and 1000"))
	}
	if d := time.Duration(c.EventRetentionTTL); d < minEventRetentionTTL || d > maxEventRetentionTTL {
		errs = append(errs, configkit.Invalid("event_retention_ttl", "must be between 1h and 168h"))
	}
	if d := time.Duration(c.MaxClockSkew); d < minClockSkew || d > maxClockSkew {
		errs = append(errs, configkit.Invalid("max_clock_skew", "must be between 5s and 300s"))
	}
	if d := time.Duration(c.ActuationTimeout); d < minActuationTimeout || d > maxActuationTimeout {
		errs = append(errs, configkit.Invalid("actuation_timeout", "must be between 1s and 30s"))
	}
	if d := time.Duration(c.LeaseMaxTTL); d < minLeaseMaxTTL || d > maxLeaseMaxTTL {
		errs = append(errs, configkit.Invalid("lease_max_ttl", "must be between 5s and 60s"))
	}
	return errors.Join(errs...)
}
