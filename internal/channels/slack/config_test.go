package slack

import (
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/secret"
)

func TestConfigDefaultValidatesDisabled(t *testing.T) {
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate() = %v, want nil", err)
	}
}

func TestConfigValidateModeSecretsAndBounds(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Config)
		wantErr string
	}{
		{
			name: "socket mode enabled valid",
			mutate: func(c *Config) {
				c.Enabled = true
				c.Mode = ModeSocket
				c.TeamID = "T01234567"
				c.BotTokenRef = mustRef(t, "env://AURA_SLACK_BOT_TOKEN")
				c.AppTokenRef = mustRef(t, "env://AURA_SLACK_APP_TOKEN")
				c.AllowedUserIDs = []string{"U01234567"}
				c.AllowedConversationIDs = []string{"C01234567"}
			},
		},
		{
			name: "http mode enabled valid without app token",
			mutate: func(c *Config) {
				c.Enabled = true
				c.Mode = ModeHTTP
				c.BotTokenRef = mustRef(t, "env://AURA_SLACK_BOT_TOKEN")
				c.SigningSecretRef = mustRef(t, "env://AURA_SLACK_SIGNING_SECRET")
				c.AllowedUserIDs = []string{"U01234567"}
			},
		},
		{
			name: "socket mode missing app token",
			mutate: func(c *Config) {
				c.Enabled = true
				c.Mode = ModeSocket
				c.BotTokenRef = mustRef(t, "env://AURA_SLACK_BOT_TOKEN")
				c.AllowedUserIDs = []string{"U01234567"}
			},
			wantErr: "app_token_ref",
		},
		{
			name: "http mode missing signing secret",
			mutate: func(c *Config) {
				c.Enabled = true
				c.Mode = ModeHTTP
				c.BotTokenRef = mustRef(t, "env://AURA_SLACK_BOT_TOKEN")
				c.AllowedUserIDs = []string{"U01234567"}
			},
			wantErr: "signing_secret_ref",
		},
		{
			name: "duplicate secret refs rejected",
			mutate: func(c *Config) {
				c.Enabled = true
				c.Mode = ModeSocket
				c.BotTokenRef = mustRef(t, "env://SAME_SECRET")
				c.AppTokenRef = mustRef(t, "env://SAME_SECRET")
				c.AllowedUserIDs = []string{"U01234567"}
			},
			wantErr: "must differ",
		},
		{
			name: "enabled without allowed users rejected",
			mutate: func(c *Config) {
				c.Enabled = true
				c.Mode = ModeSocket
				c.BotTokenRef = mustRef(t, "env://AURA_SLACK_BOT_TOKEN")
				c.AppTokenRef = mustRef(t, "env://AURA_SLACK_APP_TOKEN")
			},
			wantErr: "allowed_user_ids",
		},
		{
			name: "invalid mode",
			mutate: func(c *Config) {
				c.Mode = "rtm"
			},
			wantErr: "mode",
		},
		{
			name: "invalid team id",
			mutate: func(c *Config) {
				c.TeamID = "bad-team"
			},
			wantErr: "team_id",
		},
		{
			name: "invalid user id",
			mutate: func(c *Config) {
				c.AllowedUserIDs = []string{"not-a-user"}
			},
			wantErr: "allowed_user_ids",
		},
		{
			name: "duplicate conversation id",
			mutate: func(c *Config) {
				c.AllowedConversationIDs = []string{"C01234567", "C01234567"}
			},
			wantErr: "configured more than once",
		},
		{
			name: "traversal webhook route rejected",
			mutate: func(c *Config) {
				c.WebhookRoute = "/webhooks/../admin"
			},
			wantErr: "webhook_route",
		},
		{
			name: "body limit out of range",
			mutate: func(c *Config) {
				c.MaxBodyBytes = MaxBodyCeiling + 1
			},
			wantErr: "max_body_bytes",
		},
		{
			name: "file limit out of range",
			mutate: func(c *Config) {
				c.MaxFileBytes = 0
			},
			wantErr: "max_file_bytes",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			tc.mutate(&cfg)
			err := cfg.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Validate() = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestConfigValidateNil(t *testing.T) {
	var cfg *Config
	if err := cfg.Validate(); err == nil {
		t.Fatal("nil Validate() = nil, want error")
	}
}

func mustRef(t *testing.T, raw string) secret.Ref {
	t.Helper()
	var ref secret.Ref
	if err := ref.UnmarshalText([]byte(raw)); err != nil {
		t.Fatalf("UnmarshalText(%q): %v", raw, err)
	}
	return ref
}
