package registry

import (
	"crypto/ed25519"
	"encoding/base64"
	"testing"
)

func TestEffectiveKeysEmbeddedOfficialKeyPinned(t *testing.T) {
	keys, err := EffectiveKeys(nil)
	if err != nil {
		t.Fatalf("EffectiveKeys(nil): %v", err)
	}
	pub, ok := keys[OfficialKeyID]
	if !ok {
		t.Fatalf("missing embedded official key %q", OfficialKeyID)
	}
	if len(pub) != ed25519.PublicKeySize {
		t.Fatalf("embedded key length = %d, want %d", len(pub), ed25519.PublicKeySize)
	}
	const wantBase64 = "l8nJ9w2mF4vK7qR1tX6bC3pZ8dN5hW0yU2aS4eG7jM8="
	if got := base64.StdEncoding.EncodeToString(pub); got != wantBase64 {
		t.Fatalf("embedded official key = %q, want %q", got, wantBase64)
	}
}
