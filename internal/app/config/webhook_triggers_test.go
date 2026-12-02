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

	t.Run("alert_on_failure_requires_owner_or_default_destination_when_empty", func(t *testing.T) {
		t.Parallel()
		cfg := base()
		cfg.Webhook.Triggers = []platformwebhook.TriggerRoute{{
			KeyID:          "k1",
			EventType:      "ev",
			SkillID:        "ops/filter",
			Script:         "scripts/filter.sh",
			ScriptSHA256:   validDigest,
			Mode:           trigger.ModeLLMTurn,
			AlertOnFailure: true,
		}}
		if err := webhookTriggerProblems(&cfg.Webhook, &cfg.Broadcast); err == nil {
			t.Fatal("expected alert_on_failure without owner_destination or default alias to fail")
		}

		cfg.Broadcast.OwnerDestination = "ops"
		if err := webhookTriggerProblems(&cfg.Webhook, &cfg.Broadcast); err != nil {
			t.Fatalf("expected alert_on_failure with owner_destination to pass, got %v", err)
		}

		cfg.Broadcast.OwnerDestination = ""
		cfg.Broadcast.Destinations["default"] = "telegram:owner"
		if err := webhookTriggerProblems(&cfg.Webhook, &cfg.Broadcast); err != nil {
			t.Fatalf("expected alert_on_failure with default destination to pass, got %v", err)
		}
	})
}
