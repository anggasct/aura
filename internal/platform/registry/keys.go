package registry

import (
	"crypto/ed25519"
	"encoding/base64"
	"regexp"
)

const (
	AlgorithmEd25519 = "ed25519"
	OfficialKeyID    = "aura-official-2026-01"
)

var keyIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

type PublicKey struct {
	ID        string `json:"id"`
	Algorithm string `json:"algorithm"`
	PublicKey string `json:"public_key"`
}

var embeddedOfficialPublicKeys = []PublicKey{
	{
		ID:        OfficialKeyID,
		Algorithm: AlgorithmEd25519,
		PublicKey: "l8nJ9w2mF4vK7qR1tX6bC3pZ8dN5hW0yU2aS4eG7jM8=",
	},
}

func EffectiveKeys(configured []PublicKey) (map[string]ed25519.PublicKey, error) {
	source := configured
	if len(source) == 0 {
		source = embeddedOfficialPublicKeys
	}
	keys := make(map[string]ed25519.PublicKey, len(source))
	for i := range source {
		k := source[i]
		if !keyIDPattern.MatchString(k.ID) {
			return nil, errorf(ErrorCodeInvalidConfig, "invalid public key id %q", k.ID)
		}
		if k.Algorithm != AlgorithmEd25519 {
			return nil, errorf(ErrorCodeInvalidConfig, "unsupported public key algorithm %q for key %q", k.Algorithm, k.ID)
		}
		if _, dup := keys[k.ID]; dup {
			return nil, errorf(ErrorCodeInvalidConfig, "duplicate public key id %q", k.ID)
		}
		raw, err := base64.StdEncoding.DecodeString(k.PublicKey)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, errorf(ErrorCodeInvalidConfig, "invalid ed25519 public key material for key %q", k.ID)
		}
		keys[k.ID] = ed25519.PublicKey(raw)
	}
	if len(keys) == 0 {
		return nil, errorf(ErrorCodeInvalidConfig, "at least one registry public key is required")
	}
	return keys, nil
}
