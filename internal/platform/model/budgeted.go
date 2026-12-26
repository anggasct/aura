package model

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/halt"
	aurallm "github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/principal"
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
	HaltGate    halt.Gate
	Logger      *slog.Logger
}

type BudgetedSource struct {
	source      RawModelSource
	ledger      *usage.Ledger
	config      func() (Config, map[string]ModelRoute)
	attribution usage.Attribution
	haltGate    halt.Gate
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
		haltGate:    opts.HaltGate,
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
		if attr.GroupKey != "" {
			merged.GroupKey = attr.GroupKey
		}
		if attr.SessionID != "" {
			merged.SessionID = attr.SessionID
		}
	}
	return &BudgetedSource{
		source:      s.source,
		ledger:      s.ledger,
		config:      s.config,
		attribution: merged,
		haltGate:    s.haltGate,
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
	if err := halt.Check(ctx, s.haltGate, principal.OwnerID); err != nil {
		return nil, err
	}
	inner, err := s.source.LLM(ctx, name)
	if err != nil {
		return nil, err
	}
	if s.ledger == nil {
		return halt.WrapLLM(inner, s.haltGate, principal.OwnerID), nil
	}
	if _, already := inner.(*usage.Budgeted); already {
		return halt.WrapLLM(inner, s.haltGate, principal.OwnerID), nil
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
		if attr.GroupKey != "" {
			merged.GroupKey = attr.GroupKey
		}
		if attr.SessionID != "" {
			merged.SessionID = attr.SessionID
		}
	}
	if merged.BudgetPool == "" {
		merged.BudgetPool = usage.PoolChat
	}
	budgeted, err := usage.NewBudgeted(inner, s.ledger, defID, &merged, s.logger)
	if err != nil {
		return nil, err
	}
	return halt.WrapLLM(budgeted, s.haltGate, principal.OwnerID), nil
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
