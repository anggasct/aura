package model

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/llm"
)

func TestEffortPolicyConfigValidation(t *testing.T) {
	t.Parallel()
	valid := AdaptiveConfig{
		Enabled:   true,
		FastRoute: "fast",
		Effort: &EffortPolicyConfig{
			Default: "medium",
			Budgets: map[string]int32{
				"low":    1024,
				"medium": 8192,
				"high":   16384,
				"max":    65536,
			},
		},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid effort policy rejected: %v", err)
	}

	cases := []struct {
		name string
		cfg  AdaptiveConfig
	}{
		{
			name: "invalid default",
			cfg:  AdaptiveConfig{Effort: &EffortPolicyConfig{Default: "turbo"}},
		},
		{
			name: "invalid budget key off",
			cfg:  AdaptiveConfig{Effort: &EffortPolicyConfig{Budgets: map[string]int32{"off": 2048}}},
		},
		{
			name: "budget below min",
			cfg:  AdaptiveConfig{Effort: &EffortPolicyConfig{Budgets: map[string]int32{"low": 512}}},
		},
		{
			name: "budget above max",
			cfg:  AdaptiveConfig{Effort: &EffortPolicyConfig{Budgets: map[string]int32{"max": 70000}}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.Validate(); err == nil {
				t.Fatalf("Validate(%s) = nil, want error", tc.name)
			}
		})
	}
}

func TestResolveEffortPrecedenceAndEscalation(t *testing.T) {
	t.Parallel()

	t.Run("capability disabled omits reasoning", func(t *testing.T) {
		d := ResolveEffort(&EffortResolveInput{
			EffortHint:         EffortHigh,
			ReasoningSupported: false,
		})
		if d.Level != EffortOff || d.Reason != EffortReasonCapabilityDisabled || d.Escalated {
			t.Fatalf("got %+v, want off/effort_capability_disabled", d)
		}
	})

	t.Run("precedence override > persona > auto", func(t *testing.T) {
		d := ResolveEffort(&EffortResolveInput{
			EffortHint:         EffortLow,
			PersonaEffort:      EffortHigh,
			Tier:               TierHintDeep,
			ReasoningSupported: true,
		})
		if d.Level != EffortLow || d.Reason != EffortReasonOwnerOverride || d.Escalated {
			t.Fatalf("override = %+v, want low/effort_owner_override", d)
		}

		d = ResolveEffort(&EffortResolveInput{
			PersonaEffort:      EffortHigh,
			Tier:               TierHintFast,
			ReasoningSupported: true,
		})
		if d.Level != EffortHigh || d.Reason != EffortReasonPersonaDefault || d.Escalated {
			t.Fatalf("persona = %+v, want high/effort_persona_default", d)
		}

		d = ResolveEffort(&EffortResolveInput{
			Tier:               TierHintFast,
			ReasoningSupported: true,
		})
		if d.Level != EffortLow || d.Reason != EffortReasonAutoSimple {
			t.Fatalf("auto simple = %+v, want low/effort_auto_simple", d)
		}

		for _, tc := range []struct {
			name string
			in   EffortResolveInput
		}{
			{"deep tier", EffortResolveInput{Tier: TierHintDeep, ReasoningSupported: true}},
			{"complex prompt", EffortResolveInput{ComplexPrompt: true, ReasoningSupported: true}},
			{"skill pin", EffortResolveInput{HasSkillPin: true, ReasoningSupported: true}},
			{"force deep origin", EffortResolveInput{ForceDeepOrigin: true, ReasoningSupported: true}},
			{"complex tool", EffortResolveInput{HasComplexTool: true, ReasoningSupported: true}},
		} {
			got := ResolveEffort(&tc.in)
			if got.Level != EffortMedium || got.Reason != EffortReasonAutoComplex {
				t.Errorf("%s = %+v, want medium/effort_auto_complex", tc.name, got)
			}
		}
	})

	t.Run("never escalates past explicit off", func(t *testing.T) {
		signals := NewEffortStepSignals()
		for range 6 {
			signals.RecordToolRound()
			signals.RecordToolResult(true)
		}
		signals.RecordLoopNudge()

		d := ResolveEffort(&EffortResolveInput{
			EffortHint:           EffortOff,
			FastFailureEscalated: true,
			Signals:              signals,
			ReasoningSupported:   true,
		})
		if d.Level != EffortOff || d.Reason != EffortReasonOwnerOverride || d.Escalated {
			t.Fatalf("owner off = %+v, want off/effort_owner_override/false", d)
		}

		d = ResolveEffort(&EffortResolveInput{
			PersonaEffort:        EffortOff,
			FastFailureEscalated: true,
			Signals:              signals,
			ReasoningSupported:   true,
		})
		if d.Level != EffortOff || d.Reason != EffortReasonPersonaDefault || d.Escalated {
			t.Fatalf("persona off = %+v, want off/effort_persona_default/false", d)
		}
	})

	t.Run("monotonic tool error escalation capped at high", func(t *testing.T) {
		signals := NewEffortStepSignals()
		d1 := ResolveEffort(&EffortResolveInput{Signals: signals, ReasoningSupported: true})
		if d1.Level != EffortLow || d1.Escalated {
			t.Fatalf("step1 = %+v, want low", d1)
		}

		signals.RecordToolResult(true)
		signals.RecordToolRound()
		d2 := ResolveEffort(&EffortResolveInput{Signals: signals, ReasoningSupported: true})
		if d2.Level != EffortMedium || d2.Reason != EffortReasonToolErrorEscalate || !d2.Escalated {
			t.Fatalf("step2 (1 error) = %+v, want medium/effort_tool_error_escalate/true", d2)
		}

		signals.RecordToolResult(false)
		d3 := ResolveEffort(&EffortResolveInput{Signals: signals, ReasoningSupported: true})
		if d3.Level != EffortMedium || !d3.Escalated {
			t.Fatalf("step3 (after success) = %+v, want monotonic floor medium", d3)
		}

		signals.RecordToolResult(true)
		d4 := ResolveEffort(&EffortResolveInput{Signals: signals, ReasoningSupported: true})
		if d4.Level != EffortHigh || d4.Reason != EffortReasonToolErrorEscalate || !d4.Escalated {
			t.Fatalf("step4 (2nd error) = %+v, want high/effort_tool_error_escalate/true", d4)
		}

		signals.RecordToolResult(true)
		d5 := ResolveEffort(&EffortResolveInput{Signals: signals, ReasoningSupported: true})
		if d5.Level != EffortHigh {
			t.Fatalf("step5 (3rd error) = %+v, want capped at high (not max)", d5)
		}
	})

	t.Run("tool iteration escalation at 2 and 10 rounds while 5 to 9 stay medium", func(t *testing.T) {
		if EffortToolRoundsHighThreshold != 10 {
			t.Fatalf("EffortToolRoundsHighThreshold = %d, want 10", EffortToolRoundsHighThreshold)
		}
		signals := NewEffortStepSignals()
		signals.RecordToolRound()
		signals.RecordToolRound()
		d2 := ResolveEffort(&EffortResolveInput{Signals: signals, ReasoningSupported: true})
		if d2.Level != EffortMedium || d2.Reason != EffortReasonToolIterationEscalate || !d2.Escalated {
			t.Fatalf("2 rounds = %+v, want medium/effort_tool_iteration_escalate", d2)
		}

		for round := 3; round <= 9; round++ {
			signals.RecordToolRound()
			d := ResolveEffort(&EffortResolveInput{Signals: signals, ReasoningSupported: true})
			if d.Level != EffortMedium {
				t.Fatalf("clean round %d = %+v, want medium below threshold %d", round, d, EffortToolRoundsHighThreshold)
			}
		}

		signals.RecordToolRound()
		d10 := ResolveEffort(&EffortResolveInput{Signals: signals, ReasoningSupported: true})
		if d10.Level != EffortHigh || d10.Reason != EffortReasonToolIterationEscalate || !d10.Escalated {
			t.Fatalf("10 rounds = %+v, want high/effort_tool_iteration_escalate", d10)
		}
	})

	t.Run("loop nudge escalates immediately without waiting for 10 rounds", func(t *testing.T) {
		signals := NewEffortStepSignals()
		signals.RecordToolRound()
		signals.RecordToolRound()
		d2 := ResolveEffort(&EffortResolveInput{Signals: signals, ReasoningSupported: true})
		if d2.Level != EffortMedium {
			t.Fatalf("2 clean rounds = %+v, want medium", d2)
		}
		signals.RecordLoopNudge()
		dNudged := ResolveEffort(&EffortResolveInput{Signals: signals, ReasoningSupported: true})
		if dNudged.Level != EffortHigh || dNudged.Reason != EffortReasonToolErrorEscalate || !dNudged.Escalated {
			t.Fatalf("loop nudge = %+v, want high/effort_tool_error_escalate/true", dNudged)
		}
	})

	t.Run("fast failure escalation and auto_escalate false", func(t *testing.T) {
		d := ResolveEffort(&EffortResolveInput{
			FastFailureEscalated: true,
			ReasoningSupported:   true,
		})
		if d.Level != EffortMedium || d.Reason != EffortReasonFastFailureEscalate || !d.Escalated {
			t.Fatalf("fast failure = %+v, want medium/effort_fast_failure_escalate", d)
		}

		disable := false
		signals := NewEffortStepSignals()
		signals.RecordToolResult(true)
		signals.RecordToolRound()
		signals.RecordToolRound()
		dNoEsc := ResolveEffort(&EffortResolveInput{
			PersonaEffort:      EffortLow,
			Policy:             &EffortPolicyConfig{AutoEscalate: &disable},
			Signals:            signals,
			ReasoningSupported: true,
		})
		if dNoEsc.Level != EffortLow || dNoEsc.Escalated {
			t.Fatalf("auto_escalate=false = %+v, want low/false", dNoEsc)
		}
	})

	t.Run("explicit max stays max", func(t *testing.T) {
		d := ResolveEffort(&EffortResolveInput{
			EffortHint:         EffortMax,
			ReasoningSupported: true,
		})
		if d.Level != EffortMax || d.Reason != EffortReasonOwnerOverride {
			t.Fatalf("explicit max = %+v, want max/effort_owner_override", d)
		}
	})
}

func TestThinkingConfigForEffortAndStamp(t *testing.T) {
	t.Parallel()
	if got := ThinkingConfigForEffort(EffortAuto, nil); got != nil {
		t.Fatalf("auto = %+v, want nil", got)
	}
	off := ThinkingConfigForEffort(EffortOff, nil)
	if off == nil || off.IncludeThoughts || off.ThinkingLevel != "off" {
		t.Fatalf("off = %+v", off)
	}
	hi := ThinkingConfigForEffort(EffortHigh, map[string]int32{"high": 12000})
	if hi == nil || !hi.IncludeThoughts || hi.ThinkingLevel != "high" || hi.ThinkingBudget == nil || *hi.ThinkingBudget != 12000 {
		t.Fatalf("high with override = %+v", hi)
	}
	resp := StampEffortResponse(&llm.LLMResponse{}, EffortDecision{Level: EffortMedium, Reason: EffortReasonAutoComplex, Escalated: false})
	if resp.CustomMetadata["effort_level"] != "medium" || resp.CustomMetadata["effort_reason"] != EffortReasonAutoComplex || resp.CustomMetadata["effort_escalated"] != false {
		t.Fatalf("stamped metadata = %+v", resp.CustomMetadata)
	}
}
