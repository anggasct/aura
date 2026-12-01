package knowledge

import (
	"errors"
	"fmt"
	"regexp"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/embedding"
	"github.com/anggasct/aura/internal/platform/rerank"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	ContextModeAuto     = turn.KnowledgeContextModeAuto
	ContextModeOnDemand = turn.KnowledgeContextModeOnDemand
)

const (
	EmbeddingAPIStyleOpenAI = embedding.APIStyleOpenAI
	EmbeddingAPIStyleGemini = embedding.APIStyleGemini
	EmbeddingAPIStyleOllama = embedding.APIStyleOllama

	EmbeddingRoleNone      = embedding.RoleStyleNone
	EmbeddingRoleInputType = embedding.RoleStyleInputType
	EmbeddingRolePrefix    = embedding.RoleStylePrefix

	RerankAPIStyleCohere = rerank.APIStyleCohere
	RerankAPIStyleVoyage = rerank.APIStyleVoyage
	RerankAPIStyleTEI    = rerank.APIStyleTEI

	DefaultEmbeddingDimensionsField = "dimensions"
	DefaultEmbeddingBatchSize       = 96
	DefaultEmbeddingMaxMemory       = configkit.ByteSize(256 << 20)

	MaxEmbeddingBatchSize  = embedding.MaxBatchSize
	MaxEmbeddingDimensions = 8192
	MinEmbeddingMaxMemory  = configkit.ByteSize(1 << 20)

	DefaultRerankMaxCandidates = 25
	MinRerankMaxCandidates     = 5
	MaxRerankMaxCandidates     = rerank.MaxDocuments
	DefaultRerankTimeout       = configkit.Duration(rerank.DefaultTimeout)
	MinRerankTimeout           = configkit.Duration(100 * time.Millisecond)
	MaxRerankTimeout           = configkit.Duration(3 * time.Second)

	maxEmbeddingModelLength  = 200
	maxEmbeddingPrefixLength = 256
	maxEmbeddingFieldLength  = 32

	embeddingBaseURLField = "embedding.base_url"
	rerankBaseURLField    = "rerank.base_url"
)

var (
	embeddingModelPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]*$`)
	embeddingFieldPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

	reservedEmbeddingFields = map[string]struct{}{
		"model": {}, "input": {}, "input_type": {}, "encoding_format": {}, "user": {},
	}
)

type Config struct {
	ContextMode string           `json:"context_mode,omitempty"`
	Embedding   *EmbeddingConfig `json:"embedding,omitempty"`
	Rerank      *RerankConfig    `json:"rerank,omitempty"`
}

func (c *Config) EffectiveContextMode() string {
	if c != nil && c.ContextMode == ContextModeOnDemand {
		return ContextModeOnDemand
	}
	return ContextModeAuto
}

type RerankConfig struct {
	BaseURL       string             `json:"base_url"`
	Model         string             `json:"model"`
	APIStyle      string             `json:"api_style"`
	CredentialRef secret.Ref         `json:"credential_ref,omitzero"`
	MaxCandidates int                `json:"max_candidates"`
	Timeout       configkit.Duration `json:"timeout"`
	PublicQueries bool               `json:"public_queries"`
	Collections   []string           `json:"collections,omitempty"`
}

type EmbeddingConfig struct {
	APIStyle        string             `json:"api_style,omitempty"`
	BaseURL         string             `json:"base_url"`
	Model           string             `json:"model"`
	Dimensions      int                `json:"dimensions"`
	DimensionsField string             `json:"dimensions_field"`
	OmitDimensions  bool               `json:"omit_dimensions,omitempty"`
	CredentialRef   secret.Ref         `json:"credential_ref,omitzero"`
	RoleStyle       string             `json:"role_style"`
	QueryPrefix     string             `json:"query_prefix,omitempty"`
	DocumentPrefix  string             `json:"document_prefix,omitempty"`
	BatchSize       int                `json:"batch_size"`
	MaxMemory       configkit.ByteSize `json:"max_memory"`
	PublicQueries   bool               `json:"public_queries"`
}

func Default() Config {
	return Config{}
}

func (*EmbeddingConfig) Default() any {
	return EmbeddingConfig{
		APIStyle:        EmbeddingAPIStyleOpenAI,
		DimensionsField: DefaultEmbeddingDimensionsField,
		RoleStyle:       EmbeddingRoleNone,
		BatchSize:       DefaultEmbeddingBatchSize,
		MaxMemory:       DefaultEmbeddingMaxMemory,
	}
}

func (e *EmbeddingConfig) Endpoint() (egress.ServiceEndpoint, error) {
	if e == nil {
		return egress.ServiceEndpoint{}, configkit.Invalid("embedding", "is not configured")
	}
	endpoint, err := egress.ParseServiceEndpoint(e.BaseURL)
	if err != nil {
		return egress.ServiceEndpoint{}, configkit.Invalid(embeddingBaseURLField, err.Error())
	}
	return endpoint, nil
}

func (e *EmbeddingConfig) ClientConfig() embedding.Config {
	if e == nil {
		return embedding.Config{}
	}
	return embedding.Config{
		APIStyle:        e.APIStyle,
		BaseURL:         e.BaseURL,
		Model:           e.Model,
		Dimensions:      e.Dimensions,
		DimensionsField: e.DimensionsField,
		OmitDimensions:  e.OmitDimensions,
		RoleStyle:       e.RoleStyle,
		QueryPrefix:     e.QueryPrefix,
		DocumentPrefix:  e.DocumentPrefix,
	}
}

func (*RerankConfig) Default() any {
	return RerankConfig{
		APIStyle:      RerankAPIStyleCohere,
		MaxCandidates: DefaultRerankMaxCandidates,
		Timeout:       DefaultRerankTimeout,
	}
}

func (r *RerankConfig) Endpoint() (egress.ServiceEndpoint, error) {
	if r == nil {
		return egress.ServiceEndpoint{}, configkit.Invalid("rerank", "is not configured")
	}
	endpoint, err := egress.ParseServiceEndpoint(r.BaseURL)
	if err != nil {
		return egress.ServiceEndpoint{}, configkit.Invalid(rerankBaseURLField, err.Error())
	}
	return endpoint, nil
}

func (r *RerankConfig) ClientConfig() rerank.Config {
	if r == nil {
		return rerank.Config{}
	}
	return rerank.Config{
		BaseURL:  r.BaseURL,
		Model:    r.Model,
		APIStyle: r.APIStyle,
		Timeout:  time.Duration(r.Timeout),
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	var problems []error
	if c.ContextMode != "" && !turn.ValidKnowledgeContextMode(c.ContextMode) {
		problems = append(problems, configkit.Invalid("context_mode", "must be auto or on_demand"))
	}
	if c.Embedding != nil {
		problems = append(problems, validateEmbedding(c.Embedding)...)
	}
	if c.Rerank != nil {
		problems = append(problems, validateRerank(c.Rerank)...)
	}
	return errors.Join(problems...)
}

func validateEmbedding(cfg *EmbeddingConfig) []error {
	var problems []error
	apiStyle := cfg.APIStyle
	if apiStyle == "" {
		apiStyle = EmbeddingAPIStyleOpenAI
	}
	switch apiStyle {
	case EmbeddingAPIStyleOpenAI, EmbeddingAPIStyleGemini, EmbeddingAPIStyleOllama:
	default:
		problems = append(problems, configkit.Invalid("embedding.api_style", "must be openai, gemini or ollama"))
	}
	if _, err := egress.ParseServiceEndpoint(cfg.BaseURL); err != nil {
		problems = append(problems, configkit.Invalid(embeddingBaseURLField, err.Error()))
	}
	if len(cfg.Model) > maxEmbeddingModelLength || !embeddingModelPattern.MatchString(cfg.Model) {
		problems = append(problems, configkit.Invalid("embedding.model", "is required and must be a plain model name"))
	}
	if cfg.Dimensions < 1 || cfg.Dimensions > MaxEmbeddingDimensions {
		problems = append(problems, configkit.Invalid("embedding.dimensions", fmt.Sprintf("is required and must be between 1 and %d", MaxEmbeddingDimensions)))
	}
	if !cfg.OmitDimensions || cfg.DimensionsField != "" {
		problems = append(problems, validateEmbeddingField(cfg.DimensionsField)...)
	}
	problems = append(problems, validateEmbeddingRole(cfg, apiStyle)...)
	if cfg.BatchSize < 1 || cfg.BatchSize > MaxEmbeddingBatchSize {
		problems = append(problems, configkit.Invalid("embedding.batch_size", fmt.Sprintf("must be between 1 and %d", MaxEmbeddingBatchSize)))
	}
	if cfg.MaxMemory < MinEmbeddingMaxMemory {
		problems = append(problems, configkit.Invalid("embedding.max_memory", fmt.Sprintf("must be at least %s", MinEmbeddingMaxMemory)))
	}
	return problems
}

func validateRerank(cfg *RerankConfig) []error {
	var problems []error
	if _, err := egress.ParseServiceEndpoint(cfg.BaseURL); err != nil {
		problems = append(problems, configkit.Invalid(rerankBaseURLField, err.Error()))
	}
	switch cfg.APIStyle {
	case RerankAPIStyleCohere, RerankAPIStyleVoyage, RerankAPIStyleTEI:
	default:
		problems = append(problems, configkit.Invalid("rerank.api_style", "must be cohere, voyage or tei"))
	}
	if cfg.APIStyle == RerankAPIStyleTEI {
		if cfg.Model != "" && (len(cfg.Model) > maxEmbeddingModelLength || !embeddingModelPattern.MatchString(cfg.Model)) {
			problems = append(problems, configkit.Invalid("rerank.model", "must be a plain model name"))
		}
	} else if len(cfg.Model) > maxEmbeddingModelLength || !embeddingModelPattern.MatchString(cfg.Model) {
		problems = append(problems, configkit.Invalid("rerank.model", "is required and must be a plain model name"))
	}
	if cfg.MaxCandidates < MinRerankMaxCandidates || cfg.MaxCandidates > MaxRerankMaxCandidates {
		problems = append(problems, configkit.Invalid("rerank.max_candidates", fmt.Sprintf("must be between %d and %d", MinRerankMaxCandidates, MaxRerankMaxCandidates)))
	}
	if cfg.Timeout < MinRerankTimeout || cfg.Timeout > MaxRerankTimeout {
		problems = append(problems, configkit.Invalid("rerank.timeout", fmt.Sprintf("must be between %s and %s", time.Duration(MinRerankTimeout), time.Duration(MaxRerankTimeout))))
	}
	problems = append(problems, validateRerankCollections(cfg.Collections)...)
	return problems
}

func validateRerankCollections(collections []string) []error {
	var problems []error
	seen := make(map[string]struct{}, len(collections))
	invalidFound := false
	duplicateFound := false
	for _, id := range collections {
		if !ValidCollectionID(id) {
			if !invalidFound {
				problems = append(problems, configkit.Invalid("rerank.collections", "entries must be valid collection identifiers"))
				invalidFound = true
			}
			continue
		}
		if _, dup := seen[id]; dup {
			if !duplicateFound {
				problems = append(problems, configkit.Invalid("rerank.collections", "must not list a collection twice"))
				duplicateFound = true
			}
			continue
		}
		seen[id] = struct{}{}
	}
	return problems
}

func validateEmbeddingField(field string) []error {
	if len(field) > maxEmbeddingFieldLength || !embeddingFieldPattern.MatchString(field) {
		return []error{configkit.Invalid("embedding.dimensions_field", "must be a lowercase request field name")}
	}
	if _, reserved := reservedEmbeddingFields[field]; reserved {
		return []error{configkit.Invalid("embedding.dimensions_field", "must not be a reserved request field")}
	}
	return nil
}

func validateEmbeddingRole(cfg *EmbeddingConfig, apiStyle string) []error {
	var problems []error
	switch cfg.RoleStyle {
	case EmbeddingRoleNone:
		if cfg.QueryPrefix != "" || cfg.DocumentPrefix != "" {
			problems = append(problems, configkit.Invalid("embedding", "prefixes require role_style prefix"))
		}
	case EmbeddingRoleInputType:
		if apiStyle != EmbeddingAPIStyleOpenAI {
			problems = append(problems, configkit.Invalid("embedding.role_style", "input_type is only supported with api_style openai"))
		}
		if cfg.QueryPrefix != "" || cfg.DocumentPrefix != "" {
			problems = append(problems, configkit.Invalid("embedding", "prefixes require role_style prefix"))
		}
	case EmbeddingRolePrefix:
		if cfg.QueryPrefix == "" && cfg.DocumentPrefix == "" {
			problems = append(problems, configkit.Invalid("embedding.role_style", "prefix requires query_prefix or document_prefix"))
		}
	default:
		problems = append(problems, configkit.Invalid("embedding.role_style", "must be none, input_type or prefix"))
	}
	for _, prefix := range []struct {
		name  string
		value string
	}{{"query_prefix", cfg.QueryPrefix}, {"document_prefix", cfg.DocumentPrefix}} {
		if !validEmbeddingPrefix(prefix.value) {
			problems = append(problems, configkit.Invalid("embedding."+prefix.name, fmt.Sprintf("must be at most %d bytes of printable text", maxEmbeddingPrefixLength)))
		}
	}
	return problems
}

func validEmbeddingPrefix(prefix string) bool {
	if len(prefix) > maxEmbeddingPrefixLength || !utf8.ValidString(prefix) {
		return false
	}
	for _, r := range prefix {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
