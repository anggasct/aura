package config

import (
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
)

func TestSecretVaultInlinePersonaContainsRedaction(t *testing.T) {
	const canary = "sk-vault-persona-canary-998877"
	cleanup := secret.RegisterVaultResolver(func(name string) (string, error) {
		if name == "primary_key" {
			return canary, nil
		}
		return "", secret.Errorf(secret.ErrorCodeScopeViolation, "missing")
	})
	defer cleanup()

	baseYAML := []byte(`
version: 1
telemetry:
  credential_ref: vault://primary_key
agents:
  definitions:
    - id: aura
      name: Aura
      soul: "You are Aura. Secret is sk-vault-persona-canary-998877."
`)

	_, err := LoadEffective(&EffectiveOptions{
		BaseYAMLBytes: baseYAML,
	})
	if !fault.HasCode(err, auraagent.ErrorCodePersonaSecret) {
		t.Fatalf("LoadEffective with leaked vault secret in inline soul = %v, want persona_secret", err)
	}
}
