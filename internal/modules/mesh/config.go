package mesh

import (
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	RolePrimary    = "primary"
	RoleStandby    = "standby"
	RoleMobileEdge = "mobile_edge"
	RoleWitness    = "witness"

	DefaultNodeName          = "home-server"
	DefaultRole              = RolePrimary
	DefaultSyncInterval      = 30 * time.Second
	DefaultLeaderLeaseTTL    = 90 * time.Second
	DefaultClockSkewMargin   = 15 * time.Second
	DefaultMaxClockSkew      = 15 * time.Second
	DefaultMaxHLCDrift       = 60 * time.Second
	MinMaxHLCDrift           = 10 * time.Second
	MaxMaxHLCDrift           = 300 * time.Second
	DefaultWithholdingGrace  = 2 * time.Minute
	DefaultMaxPendingEntries = 4096
	DefaultMaxFrameBytes     = 1048576
	DefaultPadBucketBytes    = 4096
)

type Config struct {
	Enabled           bool               `json:"enabled"`
	NodeName          string             `json:"node_name"`
	Role              string             `json:"role"`
	RelayURL          string             `json:"relay_url"`
	RelayCASWitness   bool               `json:"relay_cas_witness"`
	SyncInterval      configkit.Duration `json:"sync_interval"`
	LeaderLeaseTTL    configkit.Duration `json:"leader_lease_ttl"`
	ClockSkewMargin   configkit.Duration `json:"clock_skew_margin"`
	MaxClockSkew      configkit.Duration `json:"max_clock_skew"`
	MaxHLCDrift       configkit.Duration `json:"max_hlc_drift"`
	WithholdingGrace  configkit.Duration `json:"withholding_grace"`
	MaxPendingEntries int                `json:"max_pending_entries"`
	MaxFrameBytes     int                `json:"max_frame_bytes"`
	PadBucketBytes    int                `json:"pad_bucket_bytes"`
}

func Default() Config {
	return Config{
		Enabled:           false,
		NodeName:          DefaultNodeName,
		Role:              DefaultRole,
		RelayURL:          "",
		RelayCASWitness:   false,
		SyncInterval:      configkit.Duration(DefaultSyncInterval),
		LeaderLeaseTTL:    configkit.Duration(DefaultLeaderLeaseTTL),
		ClockSkewMargin:   configkit.Duration(DefaultClockSkewMargin),
		MaxClockSkew:      configkit.Duration(DefaultMaxClockSkew),
		MaxHLCDrift:       configkit.Duration(DefaultMaxHLCDrift),
		WithholdingGrace:  configkit.Duration(DefaultWithholdingGrace),
		MaxPendingEntries: DefaultMaxPendingEntries,
		MaxFrameBytes:     DefaultMaxFrameBytes,
		PadBucketBytes:    DefaultPadBucketBytes,
	}
}

func validRole(role string) bool {
	switch role {
	case RolePrimary, RoleStandby, RoleMobileEdge, RoleWitness:
		return true
	default:
		return false
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("", "must not be nil")
	}
	var problems []error
	if strings.TrimSpace(c.NodeName) == "" {
		problems = append(problems, configkit.Invalid("node_name", "must not be empty"))
	}
	if !validRole(c.Role) {
		problems = append(problems, configkit.Invalid("role", "must be primary, standby, mobile_edge, or witness"))
	}
	if raw := strings.TrimSpace(c.RelayURL); raw != "" {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
			problems = append(problems, configkit.Invalid("relay_url", "must be a valid http or https URL"))
		}
	}
	if time.Duration(c.SyncInterval) <= 0 {
		problems = append(problems, configkit.Invalid("sync_interval", "must be positive"))
	}
	if time.Duration(c.LeaderLeaseTTL) <= 0 {
		problems = append(problems, configkit.Invalid("leader_lease_ttl", "must be positive"))
	}
	if time.Duration(c.ClockSkewMargin) < 0 {
		problems = append(problems, configkit.Invalid("clock_skew_margin", "must not be negative"))
	}
	if time.Duration(c.MaxClockSkew) < 0 {
		problems = append(problems, configkit.Invalid("max_clock_skew", "must not be negative"))
	}
	if time.Duration(c.ClockSkewMargin) < time.Duration(c.MaxClockSkew) {
		problems = append(problems, configkit.Invalid("clock_skew_margin", "must be greater than or equal to max_clock_skew"))
	}
	if time.Duration(c.LeaderLeaseTTL) <= time.Duration(c.ClockSkewMargin)+time.Duration(c.MaxClockSkew) {
		problems = append(problems, configkit.Invalid("leader_lease_ttl", "must exceed clock_skew_margin + max_clock_skew"))
	}
	if d := time.Duration(c.MaxHLCDrift); d < MinMaxHLCDrift || d > MaxMaxHLCDrift {
		problems = append(problems, configkit.Invalid("max_hlc_drift", "must be between 10s and 300s"))
	}
	if time.Duration(c.WithholdingGrace) <= 0 {
		problems = append(problems, configkit.Invalid("withholding_grace", "must be positive"))
	}
	if c.MaxPendingEntries < 1 || c.MaxPendingEntries > 65536 {
		problems = append(problems, configkit.Invalid("max_pending_entries", "must be between 1 and 65536"))
	}
	if c.MaxFrameBytes < 4096 || c.MaxFrameBytes > 16*1024*1024 {
		problems = append(problems, configkit.Invalid("max_frame_bytes", "must be between 4096 and 16777216"))
	}
	if c.PadBucketBytes < 256 || c.PadBucketBytes > c.MaxFrameBytes {
		problems = append(problems, configkit.Invalid("pad_bucket_bytes", "must be between 256 and max_frame_bytes"))
	}
	return errors.Join(problems...)
}
