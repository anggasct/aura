package plugin

import (
	"errors"
	"fmt"
	"regexp"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	MaxVersionLength = 64
	MaxDesired       = 256

	DefaultHotReloadPollInterval = 2 * time.Second
	MinHotReloadPollInterval     = 500 * time.Millisecond
	MaxHotReloadPollInterval     = 60 * time.Second

	DefaultHotReloadDrainGrace = 15 * time.Second
	MinHotReloadDrainGrace     = 1 * time.Second
	MaxHotReloadDrainGrace     = 120 * time.Second
)

var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-((0|[1-9][0-9]*|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*)(\.(0|[1-9][0-9]*|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*))*))?(\+[0-9a-zA-Z-]+(\.[0-9a-zA-Z-]+)*)?$`)

type HotReloadConfig struct {
	Enabled      bool               `json:"enabled"`
	PollInterval configkit.Duration `json:"poll_interval,omitempty"`
	DrainGrace   configkit.Duration `json:"drain_grace,omitempty"`
}

func EffectiveHotReload(cfg *Config) HotReloadConfig {
	out := HotReloadConfig{
		Enabled:      true,
		PollInterval: configkit.Duration(DefaultHotReloadPollInterval),
		DrainGrace:   configkit.Duration(DefaultHotReloadDrainGrace),
	}
	if cfg == nil || cfg.HotReload == nil {
		return out
	}
	out.Enabled = cfg.HotReload.Enabled
	if cfg.HotReload.PollInterval != 0 {
		out.PollInterval = cfg.HotReload.PollInterval
	}
	if cfg.HotReload.DrainGrace != 0 {
		out.DrainGrace = cfg.HotReload.DrainGrace
	}
	return out
}

func (c *HotReloadConfig) Validate() error {
	if c == nil || !c.Enabled {
		return nil
	}
	var errs []error
	if c.PollInterval != 0 {
		d := time.Duration(c.PollInterval)
		if d < MinHotReloadPollInterval || d > MaxHotReloadPollInterval {
			errs = append(errs, configkit.Invalid("hot_reload.poll_interval", fmt.Sprintf("must be between %s and %s", MinHotReloadPollInterval, MaxHotReloadPollInterval)))
		}
	}
	if c.DrainGrace != 0 {
		d := time.Duration(c.DrainGrace)
		if d < MinHotReloadDrainGrace || d > MaxHotReloadDrainGrace {
			errs = append(errs, configkit.Invalid("hot_reload.drain_grace", fmt.Sprintf("must be between %s and %s", MinHotReloadDrainGrace, MaxHotReloadDrainGrace)))
		}
	}
	return errors.Join(errs...)
}

type Config struct {
	Desired   []Desired        `json:"desired"`
	HotReload *HotReloadConfig `json:"hot_reload,omitempty"`
}

type Desired struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Enabled bool   `json:"enabled"`
}

func ValidVersion(version string) bool {
	return len(version) <= MaxVersionLength && versionPattern.MatchString(version)
}

func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	var errs []error
	if len(c.Desired) > MaxDesired {
		errs = append(errs, configkit.Invalid("desired", fmt.Sprintf("lists more than %d plugins", MaxDesired)))
	}
	seen := make(map[string]struct{}, len(c.Desired))
	for i := range c.Desired {
		entry := &c.Desired[i]
		if !auraagent.ValidPluginID(entry.ID) {
			errs = append(errs, configkit.Invalid(fmt.Sprintf("desired[%d].id", i), "must match [a-z][a-z0-9-]{1,47}"))
		}
		if !ValidVersion(entry.Version) {
			errs = append(errs, configkit.Invalid(fmt.Sprintf("desired[%d].version", i), "must be a semantic version"))
		}
		if _, duplicate := seen[entry.ID]; duplicate {
			errs = append(errs, configkit.Invalid("desired", fmt.Sprintf("lists plugin %q twice", entry.ID)))
		}
		seen[entry.ID] = struct{}{}
	}
	if err := c.HotReload.Validate(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
