package model

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"

	aurallm "github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/usage"
)

type RawModelSource interface {
	LLM(ctx context.Context, name string) (aurallm.LLM, error)
}

type BudgetedSourceOptions struct {
	Source      RawModelSource
	Ledger      *usage.Ledger
	Config      func() (Config, map[string]ModelRoute)
	Attribution usage.Attribution
	Logger      *slog.Logger
}

type BudgetedSource struct {
	source      RawModelSource
	ledger      *usage.Ledger
	config      func() (Config, map[string]ModelRoute)
	attribution usage.Attribution
	logger      *slog.Logger
}

func NewBudgetedSource(opts *BudgetedSourceOptions) (*BudgetedSource, error) {
	if opts == nil || opts.Source == nil {
		return nil, newError(ErrorCodeInvalidArgument, "", "", "budgeted model source requires an inner source")
	}
	attr := opts.Attribution
	if attr.BudgetPool == "" {
		attr.BudgetPool = usage.PoolChat
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &BudgetedSource{
		source:      opts.Source,
		ledger:      opts.Ledger,
		config:      opts.Config,
		attribution: attr,
		logger:      logger,
	}, nil
}

func (s *BudgetedSource) WithAttribution(attr *usage.Attribution) *BudgetedSource {
	if s == nil {
		return nil
	}
	merged := s.attribution
	if attr != nil {
		if attr.AgentID != "" {
			merged.AgentID = attr.AgentID
		}
		if attr.PrincipalID != "" {
			merged.PrincipalID = attr.PrincipalID
		}
		if attr.PrincipalClass != "" {
			merged.PrincipalClass = attr.PrincipalClass
		}
		if attr.BudgetPool != "" {
			merged.BudgetPool = attr.BudgetPool
		}
		if attr.ScopeKey != "" {
			merged.ScopeKey = attr.ScopeKey
		}
	}
	return &BudgetedSource{
		source:      s.source,
		ledger:      s.ledger,
		config:      s.config,
		attribution: merged,
		logger:      s.logger,
	}
}

func (s *BudgetedSource) LLM(ctx context.Context, name string) (aurallm.LLM, error) {
	return s.LLMWithAttribution(ctx, name, nil)
}

func (s *BudgetedSource) LLMWithAttribution(ctx context.Context, name string, attr *usage.Attribution) (aurallm.LLM, error) {
	if s == nil || s.source == nil {
		return nil, newError(ErrorCodeInvalidArgument, name, "", "budgeted model source is not configured")
	}
	inner, err := s.source.LLM(ctx, name)
	if err != nil {
		return nil, err
	}
	if s.ledger == nil {
		return inner, nil
	}
	if _, already := inner.(*usage.Budgeted); already {
		return inner, nil
	}
	defID := s.resolveDefinitionID(name)
	merged := s.attribution
	if attr != nil {
		if attr.AgentID != "" {
			merged.AgentID = attr.AgentID
		}
		if attr.PrincipalID != "" {
			merged.PrincipalID = attr.PrincipalID
		}
		if attr.PrincipalClass != "" {
			merged.PrincipalClass = attr.PrincipalClass
		}
		if attr.BudgetPool != "" {
			merged.BudgetPool = attr.BudgetPool
		}
		if attr.ScopeKey != "" {
			merged.ScopeKey = attr.ScopeKey
		}
	}
	if merged.BudgetPool == "" {
		merged.BudgetPool = usage.PoolChat
	}
	return usage.NewBudgeted(inner, s.ledger, defID, &merged, s.logger)
}

func (s *BudgetedSource) resolveDefinitionID(name string) string {
	trimmed := strings.TrimSpace(name)
	if s.config == nil {
		return cmp.Or(trimmed, "primary")
	}
	modelsCfg, routesCfg := s.config()
	if trimmed == "" {
		if defID, _, ok := ResolveDefaultTarget(modelsCfg, routesCfg); ok && strings.TrimSpace(defID) != "" {
			return strings.TrimSpace(defID)
		}
		return "primary"
	}
	if r, ok := routesCfg[trimmed]; ok && len(r.Candidates) > 0 {
		if candidate := strings.TrimSpace(r.Candidates[0]); candidate != "" {
			return candidate
		}
	}
	if _, ok := modelsCfg.Definitions[trimmed]; ok {
		return trimmed
	}
	if mapped := strings.TrimSpace(modelsCfg.Routing[trimmed]); mapped != "" {
		if r, ok := routesCfg[mapped]; ok && len(r.Candidates) > 0 {
			if candidate := strings.TrimSpace(r.Candidates[0]); candidate != "" {
				return candidate
			}
		}
		if _, ok := modelsCfg.Definitions[mapped]; ok {
			return mapped
		}
	}
	for _, defID := range slices.Sorted(maps.Keys(modelsCfg.Definitions)) {
		if modelsCfg.Definitions[defID].Model == trimmed {
			return defID
		}
	}
	return trimmed
}

func ProviderDisplayName(providerID, protocol string) string {
	switch strings.ToLower(strings.TrimSpace(providerID)) {
	case "openai":
		return "OpenAI"
	case "anthropic":
		return "Anthropic"
	case "gemini", "google":
		return "Gemini"
	case "openrouter":
		return "OpenRouter"
	case "opencode-go", "opencode":
		return "OpenCode"
	case "ollama":
		return "Ollama"
	}
	if trimmed := strings.TrimSpace(providerID); trimmed != "" {
		return trimmed
	}
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case ProtocolOpenAIChatCompat, ProtocolOpenAIResponses, ProtocolOpenAIImages:
		return "OpenAI"
	case ProtocolAnthropicMessages:
		return "Anthropic"
	case ProtocolGeminiNative, ProtocolGeminiImagen:
		return "Gemini"
	default:
		return ""
	}
}
