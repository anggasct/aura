package model

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/configkit"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type TierHint = runtimeingress.TierHint

const (
	TierHintAuto = runtimeingress.TierHintAuto
	TierHintEdge = runtimeingress.TierHintEdge
	TierHintFast = runtimeingress.TierHintFast
	TierHintDeep = runtimeingress.TierHintDeep
)

const (
	PrivacyModeHybrid     = "hybrid"
	PrivacyModeScrubCloud = "scrub_cloud"
	PrivacyModeLocalOnly  = "local_only"
)

func ValidPrivacyMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", PrivacyModeHybrid, PrivacyModeScrubCloud, PrivacyModeLocalOnly:
		return true
	default:
		return false
	}
}

func privacyModeRank(mode string) int {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case PrivacyModeLocalOnly:
		return 3
	case PrivacyModeScrubCloud:
		return 2
	default:
		return 1
	}
}

func ResolvePrivacyMode(globalEgressScrub bool, modes ...string) string {
	bestRank := 1
	for _, m := range modes {
		if r := privacyModeRank(m); r > bestRank {
			bestRank = r
		}
	}
	if globalEgressScrub && bestRank < 2 {
		bestRank = 2
	}
	switch bestRank {
	case 3:
		return PrivacyModeLocalOnly
	case 2:
		return PrivacyModeScrubCloud
	default:
		return PrivacyModeHybrid
	}
}

func ParseTierHint(raw string) (TierHint, bool) {
	return runtimeingress.ParseTierHint(raw)
}

const (
	DefaultShortPromptRunes        = 320
	MinShortPromptRunes            = 32
	MaxShortPromptRunes            = 4096
	DefaultMaxFastHistoryMessages  = 12
	MaxFastHistoryMessagesLimit    = 200
	DefaultEscalateOnToolIteration = 2
	MinEscalateOnToolIteration     = 1
	MaxEscalateOnToolIteration     = 20
	MaxForceDeepTools              = 64
	MaxForceDeepOrigins            = 16
)

const (
	AdaptiveReasonSimpleTurn            = "simple_turn"
	AdaptiveReasonOwnerOverrideFast     = "owner_override_fast"
	AdaptiveReasonOwnerOverrideDeep     = "owner_override_deep"
	AdaptiveReasonCapabilityGate        = "capability_gate"
	AdaptiveReasonFastCircuitOpen       = "fast_circuit_open"
	AdaptiveReasonOriginDeep            = "origin_deep"
	AdaptiveReasonSkillActive           = "skill_active"
	AdaptiveReasonToolIterationEscalate = "tool_iteration_escalate"
	AdaptiveReasonComplexToolActive     = "complex_tool_active"
	AdaptiveReasonHistoryDepth          = "history_depth"
	AdaptiveReasonPromptComplexity      = "prompt_complexity"
	AdaptiveReasonFastFailureEscalated  = "fast_failure_escalated"
	AdaptiveReasonEffortOverride        = "effort_override"
	AdaptiveReasonEdgeLocalOnly         = "edge_local_only"
	AdaptiveReasonEdgeOfflineFailover   = "edge_offline_failover"
	AdaptiveReasonOwnerOverrideEdge     = "owner_override_edge"
	AdaptiveReasonEdgeSimpleTurn        = "edge_simple_turn"
)

var defaultForceDeepTools = []string{
	"code_mode_run",
	"code_execute",
	"exec",
	"spawn_child",
	"aura_staff_delegate",
	"aura_staff_message",
	"workflow_start",
	"cc_start_run",
	"cc_verify_proposal",
}

var defaultForceDeepOrigins = []string{
	"workflow",
	"child",
}

type AdaptiveConfig struct {
	Enabled                 bool                `json:"enabled"`
	EdgeRoute               string              `json:"edge_route,omitempty"`
	FastRoute               string              `json:"fast_route,omitempty"`
	DeepRoute               string              `json:"deep_route,omitempty"`
	OfflineFallbackToEdge   bool                `json:"offline_fallback_to_edge,omitempty"`
	ShortPromptRunes        int                 `json:"short_prompt_runes,omitempty"`
	MaxFastHistoryMessages  int                 `json:"max_fast_history_messages,omitempty"`
	EscalateOnToolIteration int                 `json:"escalate_on_tool_iteration,omitempty"`
	EscalateOnFastFailure   *bool               `json:"escalate_on_fast_failure,omitempty"`
	ForceDeepTools          []string            `json:"force_deep_tools,omitempty"`
	ForceDeepOrigins        []string            `json:"force_deep_origins,omitempty"`
	Effort                  *EffortPolicyConfig `json:"effort,omitempty"`
}

func (c *AdaptiveConfig) Validate() error {
	if c == nil {
		return nil
	}
	var problems []error
	if c.Effort != nil {
		if err := c.Effort.Validate(); err != nil {
			problems = append(problems, err)
		}
	}
	if edge := strings.TrimSpace(c.EdgeRoute); edge != "" && !namePattern.MatchString(edge) {
		problems = append(problems, configkit.Invalid("edge_route", "must be a valid route or model definition name"))
	}
	if !c.Enabled {
		return errors.Join(problems...)
	}
	fast := strings.TrimSpace(c.FastRoute)
	if fast == "" {
		problems = append(problems, configkit.Invalid("fast_route", "is required when adaptive routing is enabled"))
	} else if !namePattern.MatchString(fast) {
		problems = append(problems, configkit.Invalid("fast_route", "must be a valid route or model definition name"))
	}
	if deep := strings.TrimSpace(c.DeepRoute); deep != "" && !namePattern.MatchString(deep) {
		problems = append(problems, configkit.Invalid("deep_route", "must be a valid route or model definition name"))
	}
	if c.ShortPromptRunes != 0 && (c.ShortPromptRunes < MinShortPromptRunes || c.ShortPromptRunes > MaxShortPromptRunes) {
		problems = append(problems, configkit.Invalid("short_prompt_runes", "must be between 32 and 4096"))
	}
	if c.MaxFastHistoryMessages < 0 || c.MaxFastHistoryMessages > MaxFastHistoryMessagesLimit {
		problems = append(problems, configkit.Invalid("max_fast_history_messages", "must be between 0 and 200"))
	}
	if c.EscalateOnToolIteration != 0 && (c.EscalateOnToolIteration < MinEscalateOnToolIteration || c.EscalateOnToolIteration > MaxEscalateOnToolIteration) {
		problems = append(problems, configkit.Invalid("escalate_on_tool_iteration", "must be between 1 and 20"))
	}
	if len(c.ForceDeepTools) > MaxForceDeepTools {
		problems = append(problems, configkit.Invalid("force_deep_tools", "must contain at most 64 entries"))
	}
	for _, tool := range c.ForceDeepTools {
		if strings.TrimSpace(tool) == "" || !namePattern.MatchString(tool) {
			problems = append(problems, configkit.Invalid("force_deep_tools", "entries must be valid tool names"))
			break
		}
	}
	if len(c.ForceDeepOrigins) > MaxForceDeepOrigins {
		problems = append(problems, configkit.Invalid("force_deep_origins", "must contain at most 16 entries"))
	}
	for _, origin := range c.ForceDeepOrigins {
		if strings.TrimSpace(origin) == "" {
			problems = append(problems, configkit.Invalid("force_deep_origins", "entries must not be empty"))
			break
		}
	}
	return errors.Join(problems...)
}

func (c *AdaptiveConfig) EffectiveShortPromptRunes() int {
	if c != nil && c.ShortPromptRunes > 0 {
		return c.ShortPromptRunes
	}
	return DefaultShortPromptRunes
}

func (c *AdaptiveConfig) EffectiveMaxFastHistoryMessages() int {
	if c != nil && c.MaxFastHistoryMessages > 0 {
		return c.MaxFastHistoryMessages
	}
	return DefaultMaxFastHistoryMessages
}

func (c *AdaptiveConfig) EffectiveEscalateOnToolIteration() int {
	if c != nil && c.EscalateOnToolIteration > 0 {
		return c.EscalateOnToolIteration
	}
	return DefaultEscalateOnToolIteration
}

func (c *AdaptiveConfig) EffectiveEscalateOnFastFailure() bool {
	if c != nil && c.EscalateOnFastFailure != nil {
		return *c.EscalateOnFastFailure
	}
	return true
}

func (c *AdaptiveConfig) EffectiveForceDeepTools() []string {
	if c != nil && c.ForceDeepTools != nil {
		return slices.Clone(c.ForceDeepTools)
	}
	return slices.Clone(defaultForceDeepTools)
}

func (c *AdaptiveConfig) EffectiveForceDeepOrigins() []string {
	if c != nil && c.ForceDeepOrigins != nil {
		return slices.Clone(c.ForceDeepOrigins)
	}
	return slices.Clone(defaultForceDeepOrigins)
}

type AdaptiveDecision struct {
	Tier      TierHint
	Route     string
	Reason    string
	Escalated bool
}

type AdaptiveHints struct {
	TierHint      TierHint
	EffortHint    EffortLevel
	PersonaEffort EffortLevel
	Origin        string
	HasSkillPin   bool
	StepSignals   *EffortStepSignals
	PrivacyMode   string
}

type adaptiveHintsContextKey struct{}

func WithAdaptiveHints(ctx context.Context, hints *AdaptiveHints) context.Context {
	if ctx == nil {
		return nil
	}
	var copied AdaptiveHints
	if hints != nil {
		copied = *hints
	}
	return context.WithValue(ctx, adaptiveHintsContextKey{}, copied)
}

func AdaptiveHintsFromContext(ctx context.Context) AdaptiveHints {
	if ctx == nil {
		return AdaptiveHints{}
	}
	hints, _ := ctx.Value(adaptiveHintsContextKey{}).(AdaptiveHints)
	return hints
}
