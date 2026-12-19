package archive

import (
	"errors"
	"strings"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	DefaultSigAlg           = "ed25519"
	DefaultEncAlg           = "x25519-hkdf-sha256-aes256gcm"
	DefaultRebuildBatchSize = 100
	MaxRebuildBatchSize     = 1000
)

type Config struct {
	Directory        string `json:"directory"`
	KeyDirectory     string `json:"key_directory"`
	EncryptByDefault bool   `json:"encrypt_by_default"`
	DefaultSigAlg    string `json:"default_sig_alg"`
	DefaultEncAlg    string `json:"default_enc_alg"`
	RebuildBatchSize int    `json:"rebuild_batch_size"`
}

func Default() Config {
	return Config{
		EncryptByDefault: true,
		DefaultSigAlg:    DefaultSigAlg,
		DefaultEncAlg:    DefaultEncAlg,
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
	if c.RebuildBatchSize < 1 || c.RebuildBatchSize > MaxRebuildBatchSize {
		problems = append(problems, configkit.Invalid("rebuild_batch_size", "must be between 1 and 1000"))
	}
	return errors.Join(problems...)
}
