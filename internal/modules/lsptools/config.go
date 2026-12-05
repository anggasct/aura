package lsptools

import (
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	DefaultStartupTimeout  = 10 * time.Second
	DefaultRequestTimeout  = 10 * time.Second
	DefaultIdleTimeout     = 5 * time.Minute
	MaxStartupTimeout      = 2 * time.Minute
	MaxRequestTimeout      = 2 * time.Minute
	MaxIdleTimeout         = 1 * time.Hour
	DefaultMaxMessageBytes = 1 << 20
	MinMaxMessageBytes     = 64 << 10
	MaxMaxMessageBytes     = 16 << 20
	DefaultMaxResults      = 100
	MinMaxResults          = 1
	MaxMaxResults          = 500
)

type ProfileConfig struct {
	BinarySHA256 string `json:"binary_sha256,omitempty"`
}

type Config struct {
	Enabled         bool                     `json:"enabled"`
	Profiles        map[string]ProfileConfig `json:"profiles"`
	StartupTimeout  configkit.Duration       `json:"startup_timeout"`
	RequestTimeout  configkit.Duration       `json:"request_timeout"`
	IdleTimeout     configkit.Duration       `json:"idle_timeout"`
	MaxMessageBytes int                      `json:"max_message_bytes"`
	MaxResults      int                      `json:"max_results"`
}

func Default() Config {
	return Config{
		Enabled: false,
		Profiles: map[string]ProfileConfig{
			"go":         {},
			"typescript": {},
			"python":     {},
			"rust":       {},
		},
		StartupTimeout:  configkit.Duration(DefaultStartupTimeout),
		RequestTimeout:  configkit.Duration(DefaultRequestTimeout),
		IdleTimeout:     configkit.Duration(DefaultIdleTimeout),
		MaxMessageBytes: DefaultMaxMessageBytes,
		MaxResults:      DefaultMaxResults,
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	var errs []error
	if len(c.Profiles) == 0 {
		errs = append(errs, configkit.Invalid("profiles", "must configure at least one reviewed language server profile: "+strings.Join(ReviewedProfileNames(), ", ")))
	} else {
		unknownReported := false
		for _, name := range slices.Sorted(maps.Keys(c.Profiles)) {
			if _, ok := LookupProfileExact(name); !ok {
				if !unknownReported {
					errs = append(errs, configkit.Invalid("profiles", "must contain only reviewed language server profiles: "+strings.Join(ReviewedProfileNames(), ", ")))
					unknownReported = true
				}
				continue
			}
			pcfg := c.Profiles[name]
			if pcfg.BinarySHA256 != "" && !isValidSHA256Hex(pcfg.BinarySHA256) {
				errs = append(errs, configkit.Invalid("profiles."+name+".binary_sha256", "must be a 64-character lowercase or uppercase hexadecimal SHA-256 digest"))
			}
		}
	}
	if d := time.Duration(c.StartupTimeout); d <= 0 || d > MaxStartupTimeout {
		errs = append(errs, configkit.Invalid("startup_timeout", fmt.Sprintf("must be positive and at most %s", MaxStartupTimeout)))
	}
	if d := time.Duration(c.RequestTimeout); d <= 0 || d > MaxRequestTimeout {
		errs = append(errs, configkit.Invalid("request_timeout", fmt.Sprintf("must be positive and at most %s", MaxRequestTimeout)))
	}
	if d := time.Duration(c.IdleTimeout); d <= 0 || d > MaxIdleTimeout {
		errs = append(errs, configkit.Invalid("idle_timeout", fmt.Sprintf("must be positive and at most %s", MaxIdleTimeout)))
	}
	if c.MaxMessageBytes < MinMaxMessageBytes || c.MaxMessageBytes > MaxMaxMessageBytes {
		errs = append(errs, configkit.Invalid("max_message_bytes", fmt.Sprintf("must be between %d and %d", MinMaxMessageBytes, MaxMaxMessageBytes)))
	}
	if c.MaxResults < MinMaxResults || c.MaxResults > MaxMaxResults {
		errs = append(errs, configkit.Invalid("max_results", fmt.Sprintf("must be between %d and %d", MinMaxResults, MaxMaxResults)))
	}
	return errors.Join(errs...)
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
