package mcp

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
)

func TestResolveServerEnvironmentResolvesVaultRefs(t *testing.T) {
	restore := secret.RegisterVaultResolver(func(name string) (string, error) {
		if name == "aura_mcp_supabase_token" {
			return "sbp_secret_value", nil
		}
		return "", secret.Errorf(secret.ErrorCodeScopeViolation, "missing")
	})
	t.Cleanup(restore)

	got, err := resolveServerEnvironment(map[string]string{
		"PLAIN_MODE":            "test",
		"SUPABASE_ACCESS_TOKEN": "vault://aura_mcp_supabase_token",
	})
	if err != nil {
		t.Fatalf("resolveServerEnvironment failed: %v", err)
	}
	if got["PLAIN_MODE"] != "test" || got["SUPABASE_ACCESS_TOKEN"] != "sbp_secret_value" {
		t.Fatalf("unexpected resolved env: %+v", got)
	}

	if _, err := resolveServerEnvironment(map[string]string{
		"BRAVE_API_KEY": "vault://aura_mcp_missing_key",
	}); !fault.HasCode(err, ErrServerUnavailable) {
		t.Fatalf("missing vault secret error = %v, want %s", err, ErrServerUnavailable)
	}
}
