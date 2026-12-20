package config

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/secret"
)

func TestSecretVaultNilConfigGuards(t *testing.T) {
	if got := ConfiguredSecrets(nil); got != nil {
		t.Fatalf("ConfiguredSecrets(nil) = %v, want nil", got)
	}
	if got := AdditionalConfiguredSecrets(nil); got != nil {
		t.Fatalf("AdditionalConfiguredSecrets(nil) = %v, want nil", got)
	}
	if vault, err := BuildStrictSecretVault(nil); err != nil || vault == nil {
		t.Fatalf("BuildStrictSecretVault(nil) = (%v, %v), want non-nil vault and nil error", vault, err)
	}
	if vault := BuildSecretVault(nil); vault == nil {
		t.Fatal("BuildSecretVault(nil) = nil, want non-nil vault")
	}
}

func TestConfiguredSecretsInheritsProviderAndIncludesVaultForSmartHomeAndPurchases(t *testing.T) {
	vaultValues := map[string]string{
		"router9_provider_key": "sk-provider-inherited-canary",
		"smarthome_vault_tok":  "ha-vault-token-canary",
		"purchases_vault_key":  "stripe-issuing-vault-canary",
	}
	cleanup := secret.RegisterVaultResolver(func(name string) (string, error) {
		val, ok := vaultValues[name]
		if !ok {
			return "", secret.Errorf(secret.ErrorCodeScopeViolation, "missing %q", name)
		}
		return val, nil
	})
	defer cleanup()

	cfg := Default()
	cfg.Models.Providers = map[string]model.ProviderPreset{
		"router9": {
			Protocol:        model.ProtocolOpenAIChatCompat,
			BaseURL:         "https://router9.example/v1",
			AuthScheme:      model.ProviderAuthBearer,
			APIKeyRef:       mustSecretRef(t, "vault://router9_provider_key"),
			SessionBehavior: model.ProviderSessionNone,
		},
	}
	cfg.Models.Definitions = map[string]model.Definition{
		"primary": {
			Provider:     "router9",
			Model:        "gpt-4.1",
			Capabilities: model.Capabilities{ContextTokens: 128000, Tokenizer: "o200k_base"},
		},
	}
	cfg.SmartHome.Enabled = true
	cfg.SmartHome.TokenRef = mustSecretRef(t, "vault://smarthome_vault_tok")
	cfg.Purchases.Enabled = true
	cfg.Purchases.Issuer.APIKeyRef = mustSecretRef(t, "vault://purchases_vault_key")

	vault, err := BuildStrictSecretVault(&cfg)
	if err != nil {
		t.Fatalf("BuildStrictSecretVault: %v", err)
	}
	for name, canary := range vaultValues {
		if !vault.Contains(canary) {
			t.Errorf("secret vault missing canary for %s", name)
		}
		if got := vault.Redact("leaked=" + canary); got != "leaked=[redacted]" {
			t.Errorf("vault failed to redact %s: got %q", name, got)
		}
	}
}
