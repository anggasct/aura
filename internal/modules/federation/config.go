package federation

import (
	"errors"
	"fmt"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	DefaultMaxPayloadBytes int64 = 131072
	MaxPayloadBytesCeiling int64 = 4194304
	DefaultTaskTimeout           = 5 * time.Minute
	MinTaskTimeout               = 5 * time.Second
	MaxTaskTimeout               = time.Hour
	ProviderName                 = "a2a"
	OperationDelegate            = "delegate"
	ToolNameDelegate             = "a2a_delegate"
	GroupName                    = "federation"
)

type Config struct {
	A2AServerEnabled   bool               `json:"a2a_server_enabled"`
	A2AClientEnabled   bool               `json:"a2a_client_enabled"`
	MaxPayloadBytes    int64              `json:"max_payload_bytes"`
	DefaultTaskTimeout configkit.Duration `json:"default_task_timeout"`
}

func Default() Config {
	return Config{
		A2AServerEnabled:   false,
		A2AClientEnabled:   false,
		MaxPayloadBytes:    DefaultMaxPayloadBytes,
		DefaultTaskTimeout: configkit.Duration(DefaultTaskTimeout),
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("", "must not be nil")
	}
	var problems []error
	if c.MaxPayloadBytes < 1024 || c.MaxPayloadBytes > MaxPayloadBytesCeiling {
		problems = append(problems, configkit.Invalid("max_payload_bytes", fmt.Sprintf("must be between 1024 and %d", MaxPayloadBytesCeiling)))
	}
	if d := time.Duration(c.DefaultTaskTimeout); d < MinTaskTimeout || d > MaxTaskTimeout {
		problems = append(problems, configkit.Invalid("default_task_timeout", fmt.Sprintf("must be between %s and %s", MinTaskTimeout, MaxTaskTimeout)))
	}
	return errors.Join(problems...)
}
