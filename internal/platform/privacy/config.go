package privacy

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/secret"
)

type Mode string

const (
	ModeHybrid     Mode = "hybrid"
	ModeScrubCloud Mode = "scrub_cloud"
	ModeLocalOnly  Mode = "local_only"
)

const (
	ClassEmail      = "email"
	ClassPhone      = "phone"
	ClassCard       = "card"
	ClassIBAN       = "iban"
	ClassNationalID = "national_id"
	ClassCustom     = "custom"
	ClassNER        = "ner"
)

const (
	DefaultLocalNERTimeout = 5 * time.Second
	MinLocalNERTimeout     = 500 * time.Millisecond
	MaxLocalNERTimeout     = 30 * time.Second
)

var validClasses = []string{
	ClassEmail,
	ClassPhone,
	ClassCard,
	ClassIBAN,
	ClassNationalID,
}

type Config struct {
	Mode            Mode               `json:"mode,omitempty"`
	EgressScrub     bool               `json:"egress_scrub"`
	LocalNEREnabled bool               `json:"local_ner_enabled"`
	LocalNERTimeout configkit.Duration `json:"local_ner_timeout"`
	Classes         []string           `json:"classes"`
	CustomTerms     []string           `json:"custom_terms,omitempty"`
}

func Default() Config {
	return Config{
		EgressScrub:     false,
		LocalNEREnabled: false,
		LocalNERTimeout: configkit.Duration(DefaultLocalNERTimeout),
		Classes:         slices.Clone(validClasses),
	}
}

func ValidMode(raw string) bool {
	switch Mode(strings.ToLower(strings.TrimSpace(raw))) {
	case "", ModeHybrid, ModeScrubCloud, ModeLocalOnly:
		return true
	default:
		return false
	}
}

func modeRank(m Mode) int {
	switch m {
	case ModeLocalOnly:
		return 3
	case ModeScrubCloud:
		return 2
	default:
		return 1
	}
}

func ResolveEffectiveMode(globalEgressScrub bool, personaModes ...string) Mode {
	best := 1
	for _, raw := range personaModes {
		m := Mode(strings.ToLower(strings.TrimSpace(raw)))
		if r := modeRank(m); r > best {
			best = r
		}
	}
	if globalEgressScrub && best < 2 {
		best = 2
	}
	switch best {
	case 3:
		return ModeLocalOnly
	case 2:
		return ModeScrubCloud
	default:
		return ModeHybrid
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	var problems []error
	if !ValidMode(string(c.Mode)) {
		problems = append(problems, configkit.Invalid("mode", "must be hybrid, scrub_cloud, or local_only"))
	}
	timeout := time.Duration(c.LocalNERTimeout)
	if timeout != 0 && (timeout < MinLocalNERTimeout || timeout > MaxLocalNERTimeout) {
		problems = append(problems, configkit.Invalid("local_ner_timeout", "must be between 500ms and 30s"))
	}
	for i, cls := range c.Classes {
		normalized := strings.ToLower(strings.TrimSpace(cls))
		if !slices.Contains(validClasses, normalized) {
			problems = append(problems, configkit.Invalid(fmt.Sprintf("classes[%d]", i), fmt.Sprintf("unsupported PII class %q", cls)))
		}
	}
	for i, term := range c.CustomTerms {
		if strings.TrimSpace(term) == "" {
			problems = append(problems, configkit.Invalid(fmt.Sprintf("custom_terms[%d]", i), "must not be empty"))
			continue
		}
		if secret.ContainsCredentialPattern(term) {
			problems = append(problems, configkit.Invalid(fmt.Sprintf("custom_terms[%d]", i), "must not contain a raw credential or secret literal"))
		}
	}
	return errors.Join(problems...)
}

func (c *Config) EffectiveLocalNERTimeout() time.Duration {
	if c == nil {
		return DefaultLocalNERTimeout
	}
	if d := time.Duration(c.LocalNERTimeout); d > 0 {
		return d
	}
	return DefaultLocalNERTimeout
}

func (c *Config) EffectiveClasses() []string {
	if c == nil || len(c.Classes) == 0 {
		return slices.Clone(validClasses)
	}
	out := make([]string, 0, len(c.Classes))
	for _, cls := range c.Classes {
		normalized := strings.ToLower(strings.TrimSpace(cls))
		if normalized != "" && !slices.Contains(out, normalized) {
			out = append(out, normalized)
		}
	}
	return out
}

func clonePrivacyConfig(cfg *Config) Config {
	if cfg == nil {
		return Default()
	}
	out := *cfg
	out.Classes = slices.Clone(cfg.Classes)
	out.CustomTerms = slices.Clone(cfg.CustomTerms)
	return out
}

type LiveConfig struct {
	current atomic.Pointer[Config]
}

func NewLiveConfig(initial *Config) *LiveConfig {
	lc := &LiveConfig{}
	copied := clonePrivacyConfig(initial)
	lc.current.Store(&copied)
	return lc
}

func (l *LiveConfig) Get() Config {
	if l == nil {
		return Default()
	}
	if ptr := l.current.Load(); ptr != nil {
		return clonePrivacyConfig(ptr)
	}
	return Default()
}

func (l *LiveConfig) Apply(next *Config) error {
	if l == nil {
		return newError(ErrorCodeInvalidArgument, "privacy live config is not initialized")
	}
	copied := clonePrivacyConfig(next)
	if err := copied.Validate(); err != nil {
		return wrapError(ErrorCodeInvalidArgument, "invalid privacy configuration", err)
	}
	l.current.Store(&copied)
	return nil
}
