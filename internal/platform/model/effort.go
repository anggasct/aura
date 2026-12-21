package model

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/llm"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type EffortLevel = runtimeingress.EffortLevel

const (
	EffortAuto   = runtimeingress.EffortAuto
	EffortOff    = runtimeingress.EffortOff
	EffortLow    = runtimeingress.EffortLow
	EffortMedium = runtimeingress.EffortMedium
	EffortHigh   = runtimeingress.EffortHigh
	EffortMax    = runtimeingress.EffortMax
)

func ParseEffortLevel(raw string) (EffortLevel, bool) {
	return runtimeingress.ParseEffortLevel(raw)
}

const (
	MinEffortBudgetTokens = 1024
	MaxEffortBudgetTokens = 65536

	EffortToolRoundsHighThreshold = 10
)

const (
	EffortReasonOwnerOverride         = "effort_owner_override"
	EffortReasonPersonaDefault        = "effort_persona_default"
	EffortReasonAutoSimple            = "effort_auto_simple"
	EffortReasonAutoComplex           = "effort_auto_complex"
	EffortReasonToolErrorEscalate     = "effort_tool_error_escalate"
	EffortReasonToolIterationEscalate = "effort_tool_iteration_escalate"
	EffortReasonFastFailureEscalate   = "effort_fast_failure_escalate"
	EffortReasonCapabilityDisabled    = "effort_capability_disabled"
)

type EffortPolicyConfig struct {
	Default      string           `json:"default,omitempty"`
	AutoEscalate *bool            `json:"auto_escalate,omitempty"`
	Budgets      map[string]int32 `json:"budgets,omitempty"`
}

func (c *EffortPolicyConfig) Validate() error {
	if c == nil {
		return nil
	}
	var problems []error
	if c.Default != "" {
		if _, ok := ParseEffortLevel(c.Default); !ok {
			problems = append(problems, configkit.Invalid("effort.default", "must be \"auto\", \"off\", \"low\", \"medium\", \"high\" or \"max\""))
		}
	}
	for _, key := range slices.Sorted(maps.Keys(c.Budgets)) {
		switch key {
		case string(EffortLow), string(EffortMedium), string(EffortHigh), string(EffortMax):
		default:
			problems = append(problems, configkit.Invalid("effort.budgets."+key, "key must be \"low\", \"medium\", \"high\" or \"max\""))
			continue
		}
		budget := c.Budgets[key]
		if budget < MinEffortBudgetTokens || budget > MaxEffortBudgetTokens {
			problems = append(problems, configkit.Invalid("effort.budgets."+key, fmt.Sprintf("must be between %d and %d", MinEffortBudgetTokens, MaxEffortBudgetTokens)))
		}
	}
	return errors.Join(problems...)
}

func (c *EffortPolicyConfig) EffectiveAutoEscalate() bool {
	if c != nil && c.AutoEscalate != nil {
		return *c.AutoEscalate
	}
	return true
}

func (c *EffortPolicyConfig) EffectiveDefault() EffortLevel {
	if c == nil || c.Default == "" {
		return EffortAuto
	}
	parsed, ok := ParseEffortLevel(c.Default)
	if !ok {
		return EffortAuto
	}
	return parsed
}

type EffortDecision struct {
	Level     EffortLevel
	Reason    string
	Escalated bool
}

type effortDecisionContextKey struct{}

func WithEffortDecision(ctx context.Context, decision EffortDecision) context.Context {
	if ctx == nil {
		return nil
	}
	return context.WithValue(ctx, effortDecisionContextKey{}, decision)
}

func EffortDecisionFromContext(ctx context.Context) (EffortDecision, bool) {
	if ctx == nil {
		return EffortDecision{}, false
	}
	d, ok := ctx.Value(effortDecisionContextKey{}).(EffortDecision)
	return d, ok
}

type EffortStepSnapshot struct {
	ToolRounds            int
	ConsecutiveToolErrors int
	TotalToolErrors       int
	LoopNudged            bool
	Floor                 EffortLevel
	FloorReason           string
}

type EffortStepSignals struct {
	mu                    sync.Mutex
	toolRounds            int
	consecutiveToolErrors int
	totalToolErrors       int
	loopNudged            bool
	floor                 EffortLevel
	floorReason           string
	latchedDecision       AdaptiveDecision
	decisionLatched       bool
}

func NewEffortStepSignals() *EffortStepSignals {
	return &EffortStepSignals{}
}

func (s *EffortStepSignals) RecordToolRound() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.toolRounds++
	s.mu.Unlock()
}

func (s *EffortStepSignals) RecordToolResult(isErr bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if isErr {
		s.consecutiveToolErrors++
		s.totalToolErrors++
	} else {
		s.consecutiveToolErrors = 0
	}
	s.mu.Unlock()
}

func (s *EffortStepSignals) RecordLoopNudge() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.loopNudged = true
	s.mu.Unlock()
}

func (s *EffortStepSignals) RaiseFloor(level EffortLevel, reason string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if effortRank(level) > effortRank(s.floor) {
		s.floor = level
		s.floorReason = reason
	}
	s.mu.Unlock()
}

func (s *EffortStepSignals) LatchedDecision() (AdaptiveDecision, bool) {
	if s == nil {
		return AdaptiveDecision{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.decisionLatched {
		return AdaptiveDecision{}, false
	}
	return s.latchedDecision, true
}

func (s *EffortStepSignals) LatchDecision(decision AdaptiveDecision) {
	if s == nil || decision.Tier == TierHintAuto || decision.Tier == "" {
		return
	}
	s.mu.Lock()
	s.latchedDecision = decision
	s.decisionLatched = true
	s.mu.Unlock()
}

func (s *EffortStepSignals) Snapshot() EffortStepSnapshot {
	if s == nil {
		return EffortStepSnapshot{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return EffortStepSnapshot{
		ToolRounds:            s.toolRounds,
		ConsecutiveToolErrors: s.consecutiveToolErrors,
		TotalToolErrors:       s.totalToolErrors,
		LoopNudged:            s.loopNudged,
		Floor:                 s.floor,
		FloorReason:           s.floorReason,
	}
}

type EffortResolveInput struct {
	EffortHint              EffortLevel
	PersonaEffort           EffortLevel
	Policy                  *EffortPolicyConfig
	Tier                    TierHint
	FastFailureEscalated    bool
	ComplexPrompt           bool
	HasSkillPin             bool
	ForceDeepOrigin         bool
	HasComplexTool          bool
	EscalateOnToolIteration int
	Signals                 *EffortStepSignals
	ReasoningSupported      bool
	SkipCommitFloor         bool
}

func ResolveEffort(in *EffortResolveInput) EffortDecision {
	if in == nil || !in.ReasoningSupported {
		return EffortDecision{Level: EffortOff, Reason: EffortReasonCapabilityDisabled}
	}

	var baseline EffortLevel
	var baseReason string

	switch in.EffortHint {
	case EffortOff:
		return EffortDecision{Level: EffortOff, Reason: EffortReasonOwnerOverride}
	case EffortLow, EffortMedium, EffortHigh, EffortMax:
		baseline = in.EffortHint
		baseReason = EffortReasonOwnerOverride
	default:
		switch in.PersonaEffort {
		case EffortOff:
			return EffortDecision{Level: EffortOff, Reason: EffortReasonPersonaDefault}
		case EffortLow, EffortMedium, EffortHigh, EffortMax:
			baseline = in.PersonaEffort
			baseReason = EffortReasonPersonaDefault
		default:
			policyDefault := in.Policy.EffectiveDefault()
			switch policyDefault {
			case EffortOff:
				return EffortDecision{Level: EffortOff, Reason: EffortReasonAutoSimple}
			case EffortLow, EffortMedium, EffortHigh, EffortMax:
				baseline = policyDefault
				baseReason = EffortReasonAutoSimple
			default:
				if in.Tier == TierHintDeep || in.ComplexPrompt || in.HasSkillPin || in.ForceDeepOrigin || in.HasComplexTool {
					baseline = EffortMedium
					baseReason = EffortReasonAutoComplex
				} else {
					baseline = EffortLow
					baseReason = EffortReasonAutoSimple
				}
			}
		}
	}

	level := baseline
	reason := baseReason
	escalated := false

	if !in.Policy.EffectiveAutoEscalate() {
		return EffortDecision{Level: level, Reason: reason, Escalated: false}
	}

	snap := in.Signals.Snapshot()
	startLevel := level
	if snap.Floor != EffortAuto && effortRank(snap.Floor) > effortRank(level) {
		startLevel = snap.Floor
		level = snap.Floor
		if snap.FloorReason != "" {
			reason = snap.FloorReason
		}
		escalated = true
	}

	if in.FastFailureEscalated && effortRank(level) < effortRank(EffortMedium) {
		level = EffortMedium
		reason = EffortReasonFastFailureEscalate
		escalated = true
	}

	iterThreshold := in.EscalateOnToolIteration
	if iterThreshold <= 0 {
		iterThreshold = DefaultEscalateOnToolIteration
	}
	if snap.ToolRounds >= EffortToolRoundsHighThreshold && effortRank(level) < effortRank(EffortHigh) {
		level = EffortHigh
		reason = EffortReasonToolIterationEscalate
		escalated = true
	} else if snap.ToolRounds >= iterThreshold && effortRank(level) < effortRank(EffortMedium) {
		level = EffortMedium
		reason = EffortReasonToolIterationEscalate
		escalated = true
	}

	if snap.ConsecutiveToolErrors >= 1 || snap.TotalToolErrors >= 2 || snap.LoopNudged {
		if bumped := bumpEffortForEscalation(startLevel); effortRank(bumped) > effortRank(level) {
			level = bumped
			reason = EffortReasonToolErrorEscalate
			escalated = true
		}
	}

	if in.Signals != nil && escalated && !in.SkipCommitFloor {
		in.Signals.RaiseFloor(level, reason)
	}

	return EffortDecision{Level: level, Reason: reason, Escalated: escalated}
}

func ThinkingConfigForEffort(level EffortLevel, budgets map[string]int32) *llm.ThinkingConfig {
	switch level {
	case EffortOff:
		return &llm.ThinkingConfig{
			IncludeThoughts: false,
			ThinkingLevel:   string(EffortOff),
		}
	case EffortLow, EffortMedium, EffortHigh, EffortMax:
		cfg := &llm.ThinkingConfig{
			IncludeThoughts: true,
			ThinkingLevel:   string(level),
		}
		if budgets != nil {
			if b, ok := budgets[string(level)]; ok && b > 0 {
				budget := b
				cfg.ThinkingBudget = &budget
			}
		}
		return cfg
	default:
		return nil
	}
}

func InspectRequestEffortSignals(req *llm.LLMRequest, origin string) (complexPrompt, hasComplexTool, forceDeepOrigin bool) {
	if origin != "" {
		forceDeepOrigin = slices.Contains(defaultForceDeepOrigins, origin)
	}
	if req == nil {
		return false, false, forceDeepOrigin
	}
	forceTools := make(map[string]bool, len(defaultForceDeepTools))
	for _, t := range defaultForceDeepTools {
		forceTools[t] = true
	}
	_, hasComplexTool = inspectToolHistory(req.Contents, forceTools)
	complexPrompt = isComplexLatestUserPrompt(req.Contents, DefaultShortPromptRunes)
	return complexPrompt, hasComplexTool, forceDeepOrigin
}

func StampEffortResponse(resp *llm.LLMResponse, decision EffortDecision) *llm.LLMResponse {
	if resp == nil {
		return nil
	}
	cloned := *resp
	meta := make(map[string]any, len(resp.CustomMetadata)+3)
	maps.Copy(meta, resp.CustomMetadata)
	if _, exists := meta["effort_level"]; !exists {
		meta["effort_level"] = string(decision.Level)
	}
	if _, exists := meta["effort_reason"]; !exists {
		meta["effort_reason"] = decision.Reason
	}
	if _, exists := meta["effort_escalated"]; !exists {
		meta["effort_escalated"] = decision.Escalated
	}
	cloned.CustomMetadata = meta
	return &cloned
}

func effortRank(level EffortLevel) int {
	switch level {
	case EffortLow:
		return 1
	case EffortMedium:
		return 2
	case EffortHigh:
		return 3
	case EffortMax:
		return 4
	default:
		return 0
	}
}

func bumpEffortForEscalation(level EffortLevel) EffortLevel {
	switch level {
	case EffortLow:
		return EffortMedium
	case EffortMedium:
		return EffortHigh
	default:
		return level
	}
}

func cloneRequestWithThinking(req *llm.LLMRequest, tc *llm.ThinkingConfig) *llm.LLMRequest {
	if req == nil || tc == nil {
		return req
	}
	cloned := *req
	var cfg llm.GenerateContentConfig
	if req.Config != nil {
		cfg = *req.Config
	}
	tcCopy := *tc
	if tc.ThinkingBudget != nil {
		budget := *tc.ThinkingBudget
		tcCopy.ThinkingBudget = &budget
	}
	cfg.ThinkingConfig = &tcCopy
	cloned.Config = &cfg
	return &cloned
}

func anthropicDefaultThinkingBudget(level string) (int32, bool) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case string(EffortLow):
		return 2048, true
	case string(EffortMedium):
		return 8192, true
	case string(EffortHigh):
		return 16384, true
	case string(EffortMax):
		return 32768, true
	default:
		return 0, false
	}
}

func geminiDefaultThinkingBudget(level string) (int32, bool) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case string(EffortLow):
		return 1024, true
	case string(EffortMedium):
		return 8192, true
	case string(EffortHigh):
		return 16384, true
	case string(EffortMax):
		return 24576, true
	default:
		return 0, false
	}
}
