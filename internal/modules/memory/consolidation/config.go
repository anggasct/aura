package consolidation

import (
	"errors"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	minPollInterval = 5 * time.Minute
	maxPollInterval = 24 * time.Hour
	maxBatchSize    = 200
	maxContextToks  = 4000
)

type Config struct {
	Enabled                  bool               `json:"enabled"`
	IdleWindow               configkit.Duration `json:"idle_window"`
	PollInterval             configkit.Duration `json:"poll_interval"`
	BatchSize                int                `json:"batch_size"`
	MaxGraphContextTokens    int                `json:"max_graph_context_tokens"`
	MaxPlaybookContextTokens int                `json:"max_playbook_context_tokens"`
	ExtractPlaybooks         bool               `json:"extract_playbooks"`
}

func Default() Config {
	return Config{
		Enabled:                  false,
		IdleWindow:               configkit.Duration(30 * time.Minute),
		PollInterval:             configkit.Duration(15 * time.Minute),
		BatchSize:                25,
		MaxGraphContextTokens:    400,
		MaxPlaybookContextTokens: 400,
		ExtractPlaybooks:         true,
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("", "must not be nil")
	}
	var problems []error
	if c.IdleWindow <= 0 {
		problems = append(problems, configkit.Invalid("idle_window", "must be positive"))
	}
	poll := time.Duration(c.PollInterval)
	if poll < minPollInterval || poll > maxPollInterval {
		problems = append(problems, configkit.Invalid("poll_interval", "must be between 5m and 24h"))
	}
	if c.BatchSize <= 0 || c.BatchSize > maxBatchSize {
		problems = append(problems, configkit.Invalid("batch_size", "must be between 1 and 200"))
	}
	if c.MaxGraphContextTokens < 0 || c.MaxGraphContextTokens > maxContextToks {
		problems = append(problems, configkit.Invalid("max_graph_context_tokens", "must be between 0 and 4000"))
	}
	if c.MaxPlaybookContextTokens < 0 || c.MaxPlaybookContextTokens > maxContextToks {
		problems = append(problems, configkit.Invalid("max_playbook_context_tokens", "must be between 0 and 4000"))
	}
	return errors.Join(problems...)
}
