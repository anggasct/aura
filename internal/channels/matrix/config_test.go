package matrix

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/secret/secrettest"
)

func validEnabledConfig() Config {
	cfg := Default()
	cfg.Enabled = true
	cfg.Instance = "owner"
	cfg.Homeserver = "https://matrix.example.org"
	cfg.UserID = "@aura:example.org"
	cfg.DeviceID = "AURA01"
	cfg.AccessTokenRef = secrettest.Ref("env://AURA_MATRIX_ACCESS_TOKEN")
	cfg.AllowedUserIDs = []string{"@owner:example.org"}
	cfg.AllowedRoomIDs = []string{"!room1:example.org"}
	cfg.RequireVerifiedDevices = true
	return cfg
}

func TestConfigDefaultIsValid(t *testing.T) {
	t.Parallel()
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate() = %v", err)
	}
	if !cfg.RequireVerifiedDevices {
		t.Fatal("RequireVerifiedDevices must default to true")
	}
}

func TestConfigValidEnabled(t *testing.T) {
	t.Parallel()
	cfg := validEnabledConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
}

func TestConfigValidationRejectsUnsafeInputs(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{
			name: "http homeserver rejected",
			mutate: func(c *Config) {
				c.Homeserver = "http://matrix.example.org"
			},
		},
		{
			name: "homeserver with path rejected",
			mutate: func(c *Config) {
				c.Homeserver = "https://matrix.example.org/subpath"
			},
		},
		{
			name: "homeserver with query rejected",
			mutate: func(c *Config) {
				c.Homeserver = "https://matrix.example.org?foo=bar"
			},
		},
		{
			name: "homeserver with credentials rejected",
			mutate: func(c *Config) {
				c.Homeserver = "https://user:pass@matrix.example.org"
			},
		},
		{
			name: "invalid user id rejected",
			mutate: func(c *Config) {
				c.UserID = "not-a-matrix-id"
			},
		},
		{
			name: "invalid device id rejected",
			mutate: func(c *Config) {
				c.DeviceID = "bad/device id"
			},
		},
		{
			name: "missing access token ref rejected",
			mutate: func(c *Config) {
				c.AccessTokenRef = validEnabledConfig().RefreshTokenRef
			},
		},
		{
			name: "empty allowed users rejected when enabled",
			mutate: func(c *Config) {
				c.AllowedUserIDs = nil
			},
		},
		{
			name: "duplicate allowed users rejected",
			mutate: func(c *Config) {
				c.AllowedUserIDs = []string{"@owner:example.org", "@owner:example.org"}
			},
		},
		{
			name: "empty allowed rooms rejected when enabled",
			mutate: func(c *Config) {
				c.AllowedRoomIDs = nil
			},
		},
		{
			name: "invalid room id rejected",
			mutate: func(c *Config) {
				c.AllowedRoomIDs = []string{"#public:example.org"}
			},
		},
		{
			name: "unverified devices flag false rejected when enabled",
			mutate: func(c *Config) {
				c.RequireVerifiedDevices = false
			},
		},
		{
			name: "max media bytes out of bounds",
			mutate: func(c *Config) {
				c.MaxMediaBytes = DefaultMaxMediaBytes + 1
			},
		},
		{
			name: "sync timeout out of bounds",
			mutate: func(c *Config) {
				c.SyncTimeout = configkit.Duration(500 * time.Millisecond)
			},
		},
		{
			name: "sync max backoff out of bounds",
			mutate: func(c *Config) {
				c.SyncMaxBackoff = configkit.Duration(20 * time.Minute)
			},
		},
		{
			name: "sync timeline limit out of bounds",
			mutate: func(c *Config) {
				c.SyncTimelineLimit = 0
			},
		},
		{
			name: "non-https allowed media origin rejected",
			mutate: func(c *Config) {
				c.AllowedMediaOrigins = []string{"http://cdn.example.org"}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := validEnabledConfig()
			tc.mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatalf("Validate() = nil, want error for %s", tc.name)
			}
		})
	}
}
