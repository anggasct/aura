package turnops

import (
	"errors"
	"fmt"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	DefaultMaxEvents          = 10000
	MaxAllowedEvents          = 100000
	DefaultMaxTranscriptBytes = configkit.ByteSize(8 * 1024 * 1024)
)

type Config struct {
	Enabled            bool               `json:"enabled"`
	MaxEvents          int                `json:"max_events"`
	MaxTranscriptBytes configkit.ByteSize `json:"max_transcript_bytes"`
}

func DefaultConfig() Config {
	return Config{
		Enabled:            true,
		MaxEvents:          DefaultMaxEvents,
		MaxTranscriptBytes: DefaultMaxTranscriptBytes,
	}
}

func (c Config) Validate(artifactQuota configkit.ByteSize) error {
	var problems []error
	if c.MaxEvents < 1 || c.MaxEvents > MaxAllowedEvents {
		problems = append(problems, configkit.Invalid("max_events", fmt.Sprintf("must be between 1 and %d", MaxAllowedEvents)))
	}
	if c.MaxTranscriptBytes <= 0 {
		problems = append(problems, configkit.Invalid("max_transcript_bytes", "must be positive"))
	} else if artifactQuota > 0 && c.MaxTranscriptBytes > artifactQuota {
		problems = append(problems, configkit.Invalid("max_transcript_bytes", "must not exceed storage.artifact_quota"))
	}
	return errors.Join(problems...)
}
