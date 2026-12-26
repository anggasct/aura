package smarthome

import (
	"errors"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	minRequestTimeout        = time.Second
	maxRequestTimeout        = 60 * time.Second
	minWSPingInterval        = 5 * time.Second
	maxWSPingInterval        = 5 * time.Minute
	minWSReconnectMax        = 5 * time.Second
	maxWSReconnectMax        = 10 * time.Minute
	minEventRateLimit        = 1
	maxEventRateLimit        = 120
	minEventRateBurst        = 1
	maxEventRateBurst        = 60
	minEventLogRetention     = time.Hour
	maxEventLogRetention     = 720 * time.Hour
	minRuleOverrideCooldown  = time.Minute
	maxRuleOverrideCooldown  = 24 * time.Hour
	minComfortTempMinC       = 5.0
	maxComfortTempMinC       = 30.0
	minComfortTempMaxC       = 10.0
	maxComfortTempMaxC       = 35.0
	minCanvasRefreshInterval = time.Second
	maxCanvasRefreshInterval = 5 * time.Minute
)

type Config struct {
	Enabled                  bool               `json:"enabled"`
	BaseURL                  string             `json:"base_url"`
	TokenRef                 secret.Ref         `json:"token_ref"`
	AllowPrivateEndpoint     bool               `json:"allow_private_endpoint"`
	TLSCAFile                string             `json:"tls_ca_file"`
	RequestTimeout           configkit.Duration `json:"request_timeout"`
	WSPingInterval           configkit.Duration `json:"ws_ping_interval"`
	WSReconnectMax           configkit.Duration `json:"ws_reconnect_max"`
	EventRateLimitPerEntity  int                `json:"event_rate_limit_per_entity"`
	EventRateBurst           int                `json:"event_rate_burst"`
	EventLogRetention        configkit.Duration `json:"event_log_retention"`
	RuleOverrideCooldown     configkit.Duration `json:"rule_override_cooldown"`
	ComfortTempMinC          float64            `json:"comfort_temp_min_c"`
	ComfortTempMaxC          float64            `json:"comfort_temp_max_c"`
	CanvasPanelEnabled       bool               `json:"canvas_panel_enabled"`
	CanvasRefreshMinInterval configkit.Duration `json:"canvas_refresh_min_interval"`
	DestinationAlias         string             `json:"destination_alias"`
	SyncPresenceToHAEntity   string             `json:"sync_presence_to_ha_entity"`
}

func Default() Config {
	return Config{
		Enabled:                  false,
		BaseURL:                  "",
		AllowPrivateEndpoint:     true,
		TLSCAFile:                "",
		RequestTimeout:           configkit.Duration(10 * time.Second),
		WSPingInterval:           configkit.Duration(30 * time.Second),
		WSReconnectMax:           configkit.Duration(60 * time.Second),
		EventRateLimitPerEntity:  10,
		EventRateBurst:           5,
		EventLogRetention:        configkit.Duration(168 * time.Hour),
		RuleOverrideCooldown:     configkit.Duration(30 * time.Minute),
		ComfortTempMinC:          16.0,
		ComfortTempMaxC:          28.0,
		CanvasPanelEnabled:       false,
		CanvasRefreshMinInterval: configkit.Duration(5 * time.Second),
		DestinationAlias:         "",
		SyncPresenceToHAEntity:   "",
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("smarthome", "must not be nil")
	}
	var errs []error
	if d := time.Duration(c.RequestTimeout); d < minRequestTimeout || d > maxRequestTimeout {
		errs = append(errs, configkit.Invalid("request_timeout", "must be between 1s and 60s"))
	}
	if d := time.Duration(c.WSPingInterval); d < minWSPingInterval || d > maxWSPingInterval {
		errs = append(errs, configkit.Invalid("ws_ping_interval", "must be between 5s and 5m"))
	}
	if d := time.Duration(c.WSReconnectMax); d < minWSReconnectMax || d > maxWSReconnectMax {
		errs = append(errs, configkit.Invalid("ws_reconnect_max", "must be between 5s and 10m"))
	}
	if c.EventRateLimitPerEntity < minEventRateLimit || c.EventRateLimitPerEntity > maxEventRateLimit {
		errs = append(errs, configkit.Invalid("event_rate_limit_per_entity", "must be between 1 and 120"))
	}
	if c.EventRateBurst < minEventRateBurst || c.EventRateBurst > maxEventRateBurst {
		errs = append(errs, configkit.Invalid("event_rate_burst", "must be between 1 and 60"))
	}
	if d := time.Duration(c.EventLogRetention); d < minEventLogRetention || d > maxEventLogRetention {
		errs = append(errs, configkit.Invalid("event_log_retention", "must be between 1h and 720h"))
	}
	if d := time.Duration(c.RuleOverrideCooldown); d < minRuleOverrideCooldown || d > maxRuleOverrideCooldown {
		errs = append(errs, configkit.Invalid("rule_override_cooldown", "must be between 1m and 24h"))
	}
	if math.IsNaN(c.ComfortTempMinC) || math.IsInf(c.ComfortTempMinC, 0) || c.ComfortTempMinC < minComfortTempMinC || c.ComfortTempMinC > maxComfortTempMinC {
		errs = append(errs, configkit.Invalid("comfort_temp_min_c", "must be between 5.0 and 30.0"))
	}
	if math.IsNaN(c.ComfortTempMaxC) || math.IsInf(c.ComfortTempMaxC, 0) || c.ComfortTempMaxC < minComfortTempMaxC || c.ComfortTempMaxC > maxComfortTempMaxC {
		errs = append(errs, configkit.Invalid("comfort_temp_max_c", "must be between 10.0 and 35.0"))
	}
	if c.ComfortTempMaxC <= c.ComfortTempMinC {
		errs = append(errs, configkit.Invalid("comfort_temp_max_c", "must be greater than comfort_temp_min_c"))
	}
	if d := time.Duration(c.CanvasRefreshMinInterval); d < minCanvasRefreshInterval || d > maxCanvasRefreshInterval {
		errs = append(errs, configkit.Invalid("canvas_refresh_min_interval", "must be between 1s and 5m"))
	}
	if trimmedCA := strings.TrimSpace(c.TLSCAFile); trimmedCA != "" {
		if !filepath.IsAbs(trimmedCA) || filepath.Clean(trimmedCA) != trimmedCA {
			errs = append(errs, configkit.Invalid("tls_ca_file", "must be an absolute clean path"))
		}
	}
	if syncEnt := strings.TrimSpace(c.SyncPresenceToHAEntity); syncEnt != "" {
		if !IsValidEntityID(syncEnt) {
			errs = append(errs, configkit.Invalid("sync_presence_to_ha_entity", "must be a valid entity id"))
		} else if dom := entityDomain(syncEnt); dom != "input_boolean" && dom != "input_select" {
			errs = append(errs, configkit.Invalid("sync_presence_to_ha_entity", "must be an input_boolean or input_select entity"))
		}
	}
	if c.Enabled {
		if strings.TrimSpace(c.BaseURL) == "" {
			errs = append(errs, configkit.Invalid("base_url", "must be set when smarthome is enabled"))
		} else {
			if _, err := parseConfiguredEndpoint(c.BaseURL, c.AllowPrivateEndpoint); err != nil {
				errs = append(errs, configkit.Invalid("base_url", err.Error()))
			}
		}
		if c.TokenRef.IsZero() {
			errs = append(errs, configkit.Invalid("token_ref", "must be set when smarthome is enabled"))
		}
	} else if strings.TrimSpace(c.BaseURL) != "" {
		if _, err := parseConfiguredEndpoint(c.BaseURL, c.AllowPrivateEndpoint); err != nil {
			errs = append(errs, configkit.Invalid("base_url", err.Error()))
		}
	}
	return errors.Join(errs...)
}

func parseConfiguredEndpoint(raw string, allowPrivate bool) (egress.ServiceEndpoint, error) {
	if allowPrivate {
		return egress.ParsePrivateServiceEndpoint(raw)
	}
	return egress.ParseServiceEndpoint(raw)
}
