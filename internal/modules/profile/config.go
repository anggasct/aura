package profile

import (
	"errors"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	defaultConsolidationInterval  = time.Hour
	minConsolidationInterval      = 5 * time.Minute
	maxConsolidationInterval      = 24 * time.Hour
	defaultConsolidationBatchSize = 20
	maxConsolidationBatchSize     = 100
	defaultFadeAfter              = 720 * time.Hour
	minFadeAfter                  = 24 * time.Hour
	maxFadeAfter                  = 8760 * time.Hour
	defaultFadeMaxConfidence      = 0.75
	maxFadeMaxConfidence          = 0.99
)

type Config struct {
	Enabled                 bool               `json:"enabled"`
	EmbeddingEnabled        bool               `json:"embedding_enabled"`
	MaxContextFacts         int                `json:"max_context_facts"`
	MaxContextTokens        int                `json:"max_context_tokens"`
	ExtractionQueueCapacity int                `json:"extraction_queue_capacity"`
	CandidateMinConfidence  float64            `json:"candidate_min_confidence"`
	ConsolidationEnabled    bool               `json:"consolidation_enabled"`
	ConsolidationInterval   configkit.Duration `json:"consolidation_interval"`
	ConsolidationBatchSize  int                `json:"consolidation_batch_size"`
	FadeAfter               configkit.Duration `json:"fade_after"`
	FadeMaxConfidence       float64            `json:"fade_max_confidence"`
}

func Default() Config {
	return Config{
		Enabled:                 true,
		MaxContextFacts:         20,
		MaxContextTokens:        1024,
		ExtractionQueueCapacity: 64,
		CandidateMinConfidence:  0.70,
		ConsolidationEnabled:    false,
		ConsolidationInterval:   configkit.Duration(defaultConsolidationInterval),
		ConsolidationBatchSize:  defaultConsolidationBatchSize,
		FadeAfter:               configkit.Duration(defaultFadeAfter),
		FadeMaxConfidence:       defaultFadeMaxConfidence,
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	var problems []error
	if c.MaxContextFacts <= 0 || c.MaxContextFacts > 1000 {
		problems = append(problems, configkit.Invalid("max_context_facts", "must be between 1 and 1000"))
	}
	if c.MaxContextTokens <= 0 || c.MaxContextTokens > 128000 {
		problems = append(problems, configkit.Invalid("max_context_tokens", "must be between 1 and 128000"))
	}
	if c.ExtractionQueueCapacity <= 0 || c.ExtractionQueueCapacity > 10000 {
		problems = append(problems, configkit.Invalid("extraction_queue_capacity", "must be between 1 and 10000"))
	}
	if c.CandidateMinConfidence < 0 || c.CandidateMinConfidence > 1 {
		problems = append(problems, configkit.Invalid("candidate_min_confidence", "must be in [0,1]"))
	}
	interval := time.Duration(c.ConsolidationInterval)
	if interval < minConsolidationInterval || interval > maxConsolidationInterval {
		problems = append(problems, configkit.Invalid("consolidation_interval", "must be between 5m and 24h"))
	}
	if c.ConsolidationBatchSize < 1 || c.ConsolidationBatchSize > maxConsolidationBatchSize {
		problems = append(problems, configkit.Invalid("consolidation_batch_size", "must be between 1 and 100"))
	}
	fadeAfter := time.Duration(c.FadeAfter)
	if fadeAfter < minFadeAfter || fadeAfter > maxFadeAfter {
		problems = append(problems, configkit.Invalid("fade_after", "must be between 24h and 8760h"))
	}
	if c.FadeMaxConfidence < 0 || c.FadeMaxConfidence > maxFadeMaxConfidence {
		problems = append(problems, configkit.Invalid("fade_max_confidence", "must be in [0.0,0.99]"))
	}
	return errors.Join(problems...)
}
