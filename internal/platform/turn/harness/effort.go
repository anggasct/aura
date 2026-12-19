package harness

import (
	"context"
	"sync"

	"github.com/anggasct/aura/internal/platform/llm"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/turn"
)

type directEffortConfig struct {
	reasoningSupported bool
	policy             *auramodel.EffortPolicyConfig
	observer           func(context.Context, auramodel.EffortDecision)
}

type directEffortState struct {
	mu       sync.Mutex
	decision auramodel.EffortDecision
	set      bool
}

func (s *directEffortState) setDecision(d auramodel.EffortDecision) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.decision = d
	s.set = true
	s.mu.Unlock()
}

func (s *directEffortState) current() (auramodel.EffortDecision, bool) {
	if s == nil {
		return auramodel.EffortDecision{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.decision, s.set
}

func withReasoningEffort(cfg *directEffortConfig, state *directEffortState) BeforeModelCallback {
	return func(ctx context.Context, _ *CallMeta, req *llm.LLMRequest) (*llm.LLMResponse, error) {
		if cfg == nil {
			return nil, nil
		}
		hints := auramodel.AdaptiveHintsFromContext(ctx)
		complexPrompt, hasComplexTool, forceDeepOrigin := auramodel.InspectRequestEffortSignals(req, hints.Origin)
		decision := auramodel.ResolveEffort(&auramodel.EffortResolveInput{
			EffortHint:         hints.EffortHint,
			PersonaEffort:      hints.PersonaEffort,
			Policy:             cfg.policy,
			Tier:               hints.TierHint,
			ComplexPrompt:      complexPrompt,
			HasSkillPin:        hints.HasSkillPin,
			ForceDeepOrigin:    forceDeepOrigin,
			HasComplexTool:     hasComplexTool,
			Signals:            hints.StepSignals,
			ReasoningSupported: cfg.reasoningSupported,
		})
		if state != nil {
			state.setDecision(decision)
		}
		if cfg.observer != nil {
			cfg.observer(ctx, decision)
		}
		if req != nil && decision.Reason != auramodel.EffortReasonCapabilityDisabled {
			var budgets map[string]int32
			if cfg.policy != nil {
				budgets = cfg.policy.Budgets
			}
			if tc := auramodel.ThinkingConfigForEffort(decision.Level, budgets); tc != nil {
				if req.Config == nil {
					req.Config = &llm.GenerateContentConfig{}
				}
				req.Config.ThinkingConfig = tc
			}
		}
		return nil, nil
	}
}

func recordToolRoundSignals(signals *auramodel.EffortStepSignals, respEv *llm.Event) {
	if signals == nil || respEv == nil || respEv.Content == nil {
		return
	}
	hasResp := false
	for _, part := range respEv.Content.Parts {
		if part == nil || part.FunctionResponse == nil {
			continue
		}
		hasResp = true
		signals.RecordToolResult(turn.IsToolError(part.FunctionResponse.Response))
	}
	if hasResp {
		signals.RecordToolRound()
	}
}
