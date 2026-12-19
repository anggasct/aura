package archive

import (
	"errors"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	DefaultSigAlg           = "ed25519"
	DefaultEncAlg           = "x25519-hkdf-sha256-aes256gcm"
	DefaultRebuildBatchSize = 100
	MaxRebuildBatchSize     = 1000
	MinChunkSize            = 64 * 1024
	DefaultConfigChunkSize  = 1024 * 1024
	MaxChunkSize            = 16 * 1024 * 1024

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
	KeyDirectory      string             `json:"key_directory"`
	EncryptByDefault  bool               `json:"encrypt_by_default"`
	DefaultSigAlg     string             `json:"default_sig_alg"`
	DefaultEncAlg     string             `json:"default_enc_alg"`
	ChunkSize         int                `json:"chunk_size"`
	RebuildBatchSize  int                `json:"rebuild_batch_size"`
	RetiredPublicKeys []RetiredPublicKey `json:"retired_public_keys,omitempty"`
}

func Default() Config {
	return Config{
		EncryptByDefault: true,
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
	for i := range c.RetiredPublicKeys {
		k := &c.RetiredPublicKeys[i]
		prefix := fmt.Sprintf("retired_public_keys[%d]", i)
		if !isSafeKeyID(k.KeyID) {
			problems = append(problems, configkit.Invalid(prefix+".key_id", "must be a valid key identifier"))
		}
		if strings.TrimSpace(k.SigAlg) == "" {
			problems = append(problems, configkit.Invalid(prefix+".sig_alg", "must not be empty"))
		}
		if strings.TrimSpace(k.PublicKeyB64) == "" {
			problems = append(problems, configkit.Invalid(prefix+".public_key_b64", "must not be empty"))
		}
		if k.Status != KeyStatusRetired && k.Status != KeyStatusRevoked {
			problems = append(problems, configkit.Invalid(prefix+".status", "must be retired or revoked"))
		}
	}
	return errors.Join(problems...)
}
