package archive

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	DefaultSigAlg           = "ed25519"
	DefaultEncAlg           = "x25519-hkdf-sha256-aes256gcm-chunked"
	DefaultRebuildBatchSize = 100
	MaxRebuildBatchSize     = 1000
	MinChunkSize            = 64 * 1024
	DefaultConfigChunkSize  = 1024 * 1024
	MaxChunkSize            = 16 * 1024 * 1024

	KeyStatusActive  = "active"
	KeyStatusRetired = "retired"
	KeyStatusRevoked = "revoked"
)

type RetiredPublicKey struct {
	KeyID        string `json:"key_id"`
	SigAlg       string `json:"sig_alg"`
	PublicKeyB64 string `json:"public_key_b64"`
	Status       string `json:"status"`
}

type Config struct {
	Directory         string             `json:"directory"`
	KeyPath           string             `json:"key_path"`
	DefaultEncrypted  bool               `json:"default_encrypted"`
	DefaultSigAlg     string             `json:"default_sig_alg"`
	DefaultEncAlg     string             `json:"default_enc_alg"`
	ChunkSize         int                `json:"chunk_size"`
	RebuildBatchSize  int                `json:"rebuild_batch_size"`
	RetiredPublicKeys []RetiredPublicKey `json:"retired_public_keys,omitempty"`
}

func Default() Config {
	return Config{
		DefaultEncrypted: true,
		DefaultSigAlg:    DefaultSigAlg,
		DefaultEncAlg:    DefaultEncAlg,
		ChunkSize:        DefaultConfigChunkSize,
		RebuildBatchSize: DefaultRebuildBatchSize,
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("", "must not be nil")
	}
	var problems []error
	if strings.TrimSpace(c.DefaultSigAlg) == "" {
		problems = append(problems, configkit.Invalid("default_sig_alg", "must not be empty"))
	}
	if strings.TrimSpace(c.DefaultEncAlg) == "" {
		problems = append(problems, configkit.Invalid("default_enc_alg", "must not be empty"))
	}
	if c.ChunkSize < MinChunkSize || c.ChunkSize > MaxChunkSize {
		problems = append(problems, configkit.Invalid("chunk_size", "must be between 65536 and 16777216"))
	}
	if c.RebuildBatchSize < 1 || c.RebuildBatchSize > MaxRebuildBatchSize {
		problems = append(problems, configkit.Invalid("rebuild_batch_size", "must be between 1 and 1000"))
	}
	seenKeys := make(map[string]struct{}, len(c.RetiredPublicKeys))
	for i := range c.RetiredPublicKeys {
		k := &c.RetiredPublicKeys[i]
		prefix := fmt.Sprintf("retired_public_keys[%d]", i)
		if !isSafeKeyID(k.KeyID) {
			problems = append(problems, configkit.Invalid(prefix+".key_id", "must be a valid key identifier"))
		} else {
			if _, dup := seenKeys[k.KeyID]; dup {
				problems = append(problems, configkit.Invalid(prefix+".key_id", "must not duplicate another retired key id"))
			}
			seenKeys[k.KeyID] = struct{}{}
		}
		if strings.TrimSpace(k.SigAlg) == "" {
			problems = append(problems, configkit.Invalid(prefix+".sig_alg", "must not be empty"))
		}
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(k.PublicKeyB64))
		if err != nil || len(decoded) == 0 {
			problems = append(problems, configkit.Invalid(prefix+".public_key_b64", "must be non-empty valid base64"))
		}
		if k.Status != KeyStatusRetired && k.Status != KeyStatusRevoked {
			problems = append(problems, configkit.Invalid(prefix+".status", "must be retired or revoked"))
		}
	}
	return errors.Join(problems...)
}
