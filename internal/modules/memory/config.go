package memory

import (
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/modules/memory/consolidation"
	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	RecallWindow30Days  = 720 * time.Hour
	RecallWindow1Year   = 8760 * time.Hour
	RecallWindowForever = 0
)

type Config struct {
	Enabled           bool                 `json:"enabled"`
	EmbeddingEnabled  bool                 `json:"embedding_enabled"`
	MaxDocuments      int                  `json:"max_documents"`
	RecallTokenBudget int                  `json:"recall_token_budget"`
	Locale            string               `json:"locale"`
	EnglishStemming   bool                 `json:"english_stemming"`
	RecallWindow      configkit.Duration   `json:"recall_window"`
	SummaryTTL        configkit.Duration   `json:"summary_ttl"`
	EventTTL          configkit.Duration   `json:"event_ttl"`
	RangeThreshold    int                  `json:"range_threshold"`
	RangeLiveWindow   int                  `json:"range_live_window"`
	PurgeInterval     configkit.Duration   `json:"purge_interval"`
	PurgeLimit        int                  `json:"purge_limit"`
	Consolidation     consolidation.Config `json:"consolidation"`
}

func Default() Config {
	return Config{
		Enabled:           true,
		MaxDocuments:      10,
		RecallTokenBudget: 2000,
		RecallWindow:      configkit.Duration(RecallWindow1Year),
		SummaryTTL:        configkit.Duration(RecallWindow1Year),
		EventTTL:          configkit.Duration(RecallWindow1Year),
		RangeThreshold:    20,
		RangeLiveWindow:   5,
		PurgeInterval:     configkit.Duration(1 * time.Hour),
		PurgeLimit:        100,
		Consolidation:     consolidation.Default(),
	}
}

func ValidRecallWindow(d time.Duration) bool {
	return d == RecallWindowForever || d == RecallWindow30Days || d == RecallWindow1Year
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("", "must not be nil")
	}
	var problems []error
	if c.MaxDocuments <= 0 || c.MaxDocuments > 50 {
		problems = append(problems, configkit.Invalid("max_documents", "must be between 1 and 50"))
	}
	if c.RecallTokenBudget <= 0 || c.RecallTokenBudget > 8000 {
		problems = append(problems, configkit.Invalid("recall_token_budget", "must be between 1 and 8000"))
	}
	if !ValidRecallWindow(time.Duration(c.RecallWindow)) {
		problems = append(problems, configkit.Invalid("recall_window", "must be 720h, 8760h, or 0s"))
	}
	if c.SummaryTTL < 0 {
		problems = append(problems, configkit.Invalid("summary_ttl", "must be non-negative"))
	}
	if c.EventTTL < 0 {
		problems = append(problems, configkit.Invalid("event_ttl", "must be non-negative"))
	}
	if c.EnglishStemming {
		problems = append(problems, configkit.Invalid("english_stemming", "is not supported by this build"))
	}
	if strings.TrimSpace(c.Locale) != "" {
		problems = append(problems, configkit.Invalid("locale", "is not supported by this build"))
	}
	if err := c.Consolidation.Validate(); err != nil {
		problems = append(problems, configkit.Under("consolidation", err))
	}
	return errors.Join(problems...)
}
