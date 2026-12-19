package config

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/secret"
)

func TestSmartHomeTokenSecretRedaction(t *testing.T) {
	const haToken = "ha_redaction_test_token_42"
	t.Setenv("AURA_TEST_SMARTHOME_SECRET", haToken)
	ref, err := secret.ParseRef("env://AURA_TEST_SMARTHOME_SECRET")
	if err != nil {
		t.Fatalf("secret.ParseRef: %v", err)
	}

	cfg := Default()
	cfg.SmartHome.Enabled = false
	cfg.SmartHome.TokenRef = ref

	foundOptional := false
	for _, s := range ConfiguredSecrets(&cfg) {
		if s.Name == "smarthome_token" {
			foundOptional = s.Optional
		}
	}
	if !foundOptional {
		t.Fatalf("expected smarthome_token to be optional when smarthome is disabled")
	}

	cfg.SmartHome.Enabled = true
	foundRequired := false
	for _, s := range ConfiguredSecrets(&cfg) {
		if s.Name == "smarthome_token" && !s.Optional {
			foundRequired = true
		}
	}
	if !foundRequired {
		t.Fatalf("expected smarthome_token to be required when smarthome is enabled")
	}

	vault := configuredSecretVault(&cfg)
	if got := vault.Redact("Bearer " + haToken); got != "Bearer [redacted]" {
		t.Fatalf("SecretVault.Redact = %q, want Bearer [redacted]", got)
	}
}
