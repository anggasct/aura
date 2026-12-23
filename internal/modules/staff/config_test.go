package staff

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

func TestConfigDefaultAndValidate(t *testing.T) {
	t.Parallel()

	cfg := Default()
	if !cfg.Enabled {
		t.Fatal("default config must be enabled")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default enabled config failed validation: %v", err)
	}

	cfg.Enabled = false
	if err := cfg.Validate(); err != nil {
		t.Fatalf("disabled opt-out config failed validation: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{name: "fan_out_zero", mutate: func(c *Config) { c.MaxFanOut = 0 }},
		{name: "fan_out_too_high", mutate: func(c *Config) { c.MaxFanOut = 9 }},
		{name: "timeout_too_low", mutate: func(c *Config) { c.ClarificationTimeout = configkit.Duration(5 * time.Second) }},
		{name: "timeout_too_high", mutate: func(c *Config) { c.ClarificationTimeout = configkit.Duration(2 * time.Hour) }},
		{name: "clarifications_zero", mutate: func(c *Config) { c.MaxClarificationsPerChild = 0 }},
		{name: "clarifications_too_high", mutate: func(c *Config) { c.MaxClarificationsPerChild = 11 }},
		{name: "retention_too_low", mutate: func(c *Config) { c.RetentionTTL = configkit.Duration(12 * time.Hour) }},
		{name: "retention_too_high", mutate: func(c *Config) { c.RetentionTTL = configkit.Duration(3000 * time.Hour) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := Default()
			c.Enabled = true
			tc.mutate(c)
			if err := c.Validate(); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}
