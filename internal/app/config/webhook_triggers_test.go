package config

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/trigger"
	platformwebhook "github.com/anggasct/aura/internal/platform/webhook"
)

func TestWebhookTriggerConfigValidation(t *testing.T) {
	t.Parallel()
	validDigest := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	base := func() Config {
		cfg := Default()
		cfg.Webhook.Keys = []platformwebhook.Key{{ID: "k1", SecretEnv: "AURA_WH_SECRET"}}
		cfg.Broadcast.Destinations = map[string]string{"ops": "telegram:owner"}
		cfg.Channels.Telegram.Enabled = true
		cfg.Channels.Telegram.Accounts = append(cfg.Channels.Telegram.Accounts, cfg.Channels.Telegram.Accounts...)
		return cfg
	}

	t.Run("valid_routes", func(t *testing.T) {
		t.Parallel()
		cfg := base()
		cfg.Webhook.Triggers = []platformwebhook.TriggerRoute{
			{
				KeyID:        "k1",
				EventType:    "alert",
				SkillID:      "ops/filter",
				Script:       "scripts/filter.sh",
				ScriptSHA256: validDigest,
				Mode:         trigger.ModeDirectBroadcast,
				Destination:  "ops",
				Timeout:      configkit.Duration(5 * time.Second),
			},
			{
				KeyID:        "k1",
				SkillID:      "ops/filter",
				Script:       "scripts/filter.sh",
				ScriptSHA256: validDigest,
				Mode:         trigger.ModeLLMTurn,
			},
		}
		if err := cfg.Webhook.Validate(); err != nil {
			t.Fatalf("Webhook.Validate valid = %v", err)
		}
		if err := webhookTriggerProblems(&cfg.Webhook, &cfg.Broadcast); err != nil {
			t.Fatalf("webhookTriggerProblems valid = %v", err)
		}
	})

	t.Run("unknown_key_and_destination", func(t *testing.T) {
		t.Parallel()
		cfg := base()
		cfg.Webhook.Triggers = []platformwebhook.TriggerRoute{{
			KeyID:        "missing",
			SkillID:      "ops/filter",
			Script:       "scripts/filter.sh",
			ScriptSHA256: validDigest,
			Mode:         trigger.ModeDirectBroadcast,
			Destination:  "missing_dest",
		}}
		if err := webhookTriggerProblems(&cfg.Webhook, &cfg.Broadcast); err == nil {
			t.Fatal("expected unknown key_id and destination to fail reference validation")
		}
	})

	t.Run("bad_digest_duplicate_and_mode_destination_mismatch", func(t *testing.T) {
		t.Parallel()
		cfg := base()
		cfg.Webhook.Triggers = []platformwebhook.TriggerRoute{
			{KeyID: "k1", EventType: "ev", SkillID: "ops/a", Script: "scripts/a.sh", ScriptSHA256: "short", Mode: trigger.ModeLLMTurn, Destination: "ops"},
			{KeyID: "k1", EventType: "ev", SkillID: "ops/a", Script: "scripts/a.sh", ScriptSHA256: validDigest, Mode: trigger.ModeDirectBroadcast},
		}
		if err := cfg.Webhook.Validate(); err == nil {
			t.Fatal("expected invalid trigger routes to fail validation")
		}
	})
}
