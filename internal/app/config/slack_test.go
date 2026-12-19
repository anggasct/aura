package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/channels/slack"
	"github.com/anggasct/aura/internal/platform/capability"
)

func writeSlackConfig(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestSlackConfigLoadModesAndRejectsLegacyInlineTokens(t *testing.T) {
	t.Run("socket mode loads with bot and app refs only", func(t *testing.T) {
		path := writeSlackConfig(t, `version: 1
channels:
  slack:
    enabled: true
    instance: owner
    mode: socket
    team_id: T01234567
    bot_token_ref: env://AURA_SLACK_BOT_TOKEN
    app_token_ref: env://AURA_SLACK_APP_TOKEN
    allowed_user_ids:
      - U01234567
    allowed_conversation_ids:
      - C01234567
`)
		res, err := Load(path)
		if err != nil {
			t.Fatalf("Load() = %v, want nil", err)
		}
		if !res.Config.Channels.Slack.Enabled || res.Config.Channels.Slack.Mode != slack.ModeSocket {
			t.Fatalf("unexpected slack config: %+v", res.Config.Channels.Slack)
		}
	})

	t.Run("http mode loads with bot and signing refs only", func(t *testing.T) {
		path := writeSlackConfig(t, `version: 1
channels:
  slack:
    enabled: true
    instance: owner
    mode: http
    bot_token_ref: env://AURA_SLACK_BOT_TOKEN
    signing_secret_ref: env://AURA_SLACK_SIGNING_SECRET
    allowed_user_ids:
      - U01234567
    webhook_route: /webhooks/slack/owner
`)
		res, err := Load(path)
		if err != nil {
			t.Fatalf("Load() = %v, want nil", err)
		}
		if !res.Config.Channels.Slack.HTTPMode() {
			t.Fatalf("expected http mode: %+v", res.Config.Channels.Slack)
		}
	})

	t.Run("inline legacy token keys are rejected", func(t *testing.T) {
		for _, legacyKey := range []string{"bot_token: xoxb-inline-secret", "app_token: xapp-inline-secret", "signing_secret: inline-secret"} {
			path := writeSlackConfig(t, "version: 1\nchannels:\n  slack:\n    "+legacyKey+"\n")
			if _, err := Load(path); err == nil {
				t.Fatalf("Load() with legacy key %q succeeded, want error", legacyKey)
			}
		}
	})

	t.Run("secrets never appear in inspect output", func(t *testing.T) {
		botSecret := "xoxb-canary-bot-secret-998877"
		appSecret := "xapp-canary-app-secret-665544"
		signSecret := "canary-signing-secret-332211"
		t.Setenv("AURA_SLACK_BOT_TOKEN_TEST", botSecret)
		t.Setenv("AURA_SLACK_APP_TOKEN_TEST", appSecret)
		t.Setenv("AURA_SLACK_SIGNING_SECRET_TEST", signSecret)

		path := writeSlackConfig(t, `version: 1
channels:
  slack:
    enabled: true
    instance: owner
    mode: socket
    bot_token_ref: env://AURA_SLACK_BOT_TOKEN_TEST
    app_token_ref: env://AURA_SLACK_APP_TOKEN_TEST
    signing_secret_ref: env://AURA_SLACK_SIGNING_SECRET_TEST
    allowed_user_ids:
      - U01234567
`)
		res, err := Load(path)
		if err != nil {
			t.Fatalf("Load() = %v", err)
		}
		inspected, err := Inspect(res.Config, capability.Report{}, "all")
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		encoded, err := json.Marshal(inspected)
		if err != nil {
			t.Fatalf("json.Marshal(Inspect): %v", err)
		}
		text := string(encoded)
		for _, secretVal := range []string{botSecret, appSecret, signSecret} {
			if strings.Contains(text, secretVal) {
				t.Fatalf("Inspect output leaked secret %q", secretVal)
			}
		}
		values := configuredSecretValues(res.Config)
		joined := strings.Join(values, "\n")
		for _, secretVal := range []string{botSecret, appSecret, signSecret} {
			if !strings.Contains(joined, secretVal) {
				t.Fatalf("configuredSecretValues missing secret for redaction")
			}
		}
	})
}
