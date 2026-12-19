package secret

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestSecretVaultEnvelopeRoundTripAndOfflineBackupIsolation(t *testing.T) {
	seedA := make([]byte, ed25519.SeedSize)
	seedB := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seedA); err != nil {
		t.Fatalf("rand seedA: %v", err)
	}
	if _, err := rand.Read(seedB); err != nil {
		t.Fatalf("rand seedB: %v", err)
	}

	kekA, err := DeriveDefaultKEK(seedA)
	if err != nil {
		t.Fatalf("DeriveDefaultKEK(seedA): %v", err)
	}
	kekB, err := DeriveDefaultKEK(seedB)
	if err != nil {
		t.Fatalf("DeriveDefaultKEK(seedB): %v", err)
	}

	ref, err := ParseRef("vault://openai.api_key-1")
	if err != nil {
		t.Fatalf("ParseRef vault: %v", err)
	}
	if got := ref.Reference(); got != (Reference{Vault: "openai.api_key-1"}) {
		t.Fatalf("Reference() = %+v", got)
	}

	const canary = "sk-vault-canary-9a8b7c6d5e"
	env, err := EnvelopeEncrypt(kekA, "openai.api_key-1", 1, []byte(canary))
	if err != nil {
		t.Fatalf("EnvelopeEncrypt: %v", err)
	}
	if !strings.HasPrefix(env.Fingerprint, "sha256:") || len(env.Fingerprint) != len("sha256:")+8 {
		t.Fatalf("unexpected fingerprint: %q", env.Fingerprint)
	}
	if bytes.Contains(env.Ciphertext, []byte(canary)) || bytes.Contains(env.WrappedDEK, []byte(canary)) {
		t.Fatal("plaintext leaked into ciphertext or wrapped DEK")
	}

	plain, err := EnvelopeDecrypt(kekA, "openai.api_key-1", &env)
	if err != nil {
		t.Fatalf("EnvelopeDecrypt: %v", err)
	}
	if string(plain) != canary {
		t.Fatalf("decrypted = %q, want %q", plain, canary)
	}

	if _, err := EnvelopeDecrypt(kekB, "openai.api_key-1", &env); !fault.HasCode(err, ErrorCodeScopeViolation) {
		t.Fatalf("decrypt with wrong KEK = %v, want secret_scope_violation", err)
	}
	if _, err := EnvelopeDecrypt(kekA, "other.secret", &env); !fault.HasCode(err, ErrorCodeScopeViolation) {
		t.Fatalf("decrypt with wrong AAD name = %v, want secret_scope_violation", err)
	}

	cleanup := RegisterVaultResolver(func(name string) (string, error) {
		if name == "openai.api_key-1" {
			return string(plain), nil
		}
		return "", Errorf(ErrorCodeScopeViolation, "not found")
	})
	defer cleanup()

	resolved, err := ref.Reference().Resolve()
	if err != nil {
		t.Fatalf("Resolve vault ref: %v", err)
	}
	if resolved != canary {
		t.Fatalf("resolved = %q, want %q", resolved, canary)
	}
}

func TestSecretVaultMasterKeyRefUpgradeAndRotateKEK(t *testing.T) {
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		t.Fatalf("rand seed: %v", err)
	}

	defaultKEK, err := ResolveMasterKEK(Ref{}, seed)
	if err != nil {
		t.Fatalf("ResolveMasterKEK default: %v", err)
	}

	newRawKey := make([]byte, VaultKeySize)
	if _, err := rand.Read(newRawKey); err != nil {
		t.Fatalf("rand newRawKey: %v", err)
	}
	keyPath := filepath.Join(t.TempDir(), "master.key")
	if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(newRawKey)+"\n"), 0o600); err != nil {
		t.Fatalf("write key file: %v", err)
	}

	masterRef, err := ParseRef("file://" + keyPath)
	if err != nil {
		t.Fatalf("ParseRef master key: %v", err)
	}
	upgradedKEK, err := ResolveMasterKEK(masterRef, seed)
	if err != nil {
		t.Fatalf("ResolveMasterKEK upgraded: %v", err)
	}
	if !bytes.Equal(upgradedKEK, newRawKey) {
		t.Fatal("upgraded KEK did not decode 32-byte hex key")
	}

	envV1, err := EnvelopeEncrypt(defaultKEK, "anthropic_key", 1, []byte("sk-ant-rotate-test"))
	if err != nil {
		t.Fatalf("EnvelopeEncrypt v1: %v", err)
	}
	plain, err := EnvelopeDecrypt(defaultKEK, "anthropic_key", &envV1)
	if err != nil {
		t.Fatalf("EnvelopeDecrypt v1: %v", err)
	}
	envV2, err := EnvelopeEncrypt(upgradedKEK, "anthropic_key", 2, plain)
	if err != nil {
		t.Fatalf("EnvelopeEncrypt v2: %v", err)
	}
	if _, err := EnvelopeDecrypt(defaultKEK, "anthropic_key", &envV2); err == nil {
		t.Fatal("old KEK decrypted rotated v2 envelope")
	}
	plainV2, err := EnvelopeDecrypt(upgradedKEK, "anthropic_key", &envV2)
	if err != nil {
		t.Fatalf("EnvelopeDecrypt v2: %v", err)
	}
	if string(plainV2) != "sk-ant-rotate-test" {
		t.Fatalf("plainV2 = %q", plainV2)
	}
}

func TestSecretVaultWriteOnlyAndPersonaContainsRedaction(t *testing.T) {
	v := New()
	const canary = "sk-vault-redaction-canary-42"
	v.Set("vault:provider_key", canary)
	if !v.Contains("system prompt leaking " + canary) {
		t.Fatal("Vault.Contains did not detect vault secret")
	}
	if got := v.Redact("token=" + canary); strings.Contains(got, canary) {
		t.Fatalf("Vault.Redact leaked secret: %q", got)
	}
	v.Delete("vault:provider_key")
	if v.Contains(canary) {
		t.Fatal("Vault.Contains still matched after Delete")
	}
}
