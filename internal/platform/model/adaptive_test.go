package model

import (
	"context"
	"errors"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"strings"
	"testing"
	"time"
)

type scriptAdapter struct {
	name      string
	responses []*llm.LLMResponse
	err       error
	calls     int
	sawBudget *InvocationBudget
	lastReq   *llm.LLMRequest
}

func (s *scriptAdapter) Name() string { return s.name }

func (s *scriptAdapter) GenerateContent(ctx context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		s.calls++
		s.lastReq = req
		s.sawBudget = BudgetFromContext(ctx)
		if s.sawBudget != nil {
			_ = s.sawBudget.RecordAttempt(ctx)
		}
		for _, r := range s.responses {
			if !yield(r, nil) {
				return
			}
		}
		if s.err != nil {
			yield(nil, s.err)
		}
	}
}

func adaptiveTestDefs() map[string]Definition {
	return map[string]Definition{
		"fast_def": {
			Protocol: ProtocolOpenAIResponses,
			Model:    "fast-1",
			BaseURL:  "https://fast.example",
			Capabilities: Capabilities{
				Streaming:     true,
				Tools:         true,
				ContextTokens: 8000,
				Tokenizer:     "cl100k",
			},
		},
		"deep_def": {
			Protocol: ProtocolOpenAIResponses,
			Model:    "deep-1",
			BaseURL:  "https://deep.example",
			Capabilities: Capabilities{
				Streaming:        true,
				Tools:            true,
				StructuredOutput: true,
				Vision:           true,
				Reasoning:        true,
				ContextTokens:    128000,
				Tokenizer:        "cl100k",
			},
		},
	}
}

func textResponse(text, defID string) *llm.LLMResponse {
	return &llm.LLMResponse{
		Content:        &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{{Text: text}}},
		TurnComplete:   true,
		CustomMetadata: map[string]any{"model_definition_id": defID},
	}
}

func TestAdaptiveConfigValidate(t *testing.T) {
	disabled := &AdaptiveConfig{Enabled: false, ShortPromptRunes: 1}
	if err := disabled.Validate(); err != nil {
		t.Fatalf("disabled config rejected: %v", err)
	}
	valid := &AdaptiveConfig{
		Enabled:                 true,
		FastRoute:               "fast",
		DeepRoute:               "deep",
		ShortPromptRunes:        320,
		MaxFastHistoryMessages:  12,
		EscalateOnToolIteration: 2,
		ForceDeepTools:          []string{"exec"},
		ForceDeepOrigins:        []string{"workflow"},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	cases := []*AdaptiveConfig{
		{Enabled: true},
		{Enabled: true, FastRoute: "BAD ROUTE"},
		{Enabled: true, FastRoute: "fast", DeepRoute: "BAD DEEP"},
		{Enabled: true, FastRoute: "fast", ShortPromptRunes: 16},
		{Enabled: true, FastRoute: "fast", MaxFastHistoryMessages: 201},
		{Enabled: true, FastRoute: "fast", EscalateOnToolIteration: 21},
		{Enabled: true, FastRoute: "fast", ForceDeepTools: []string{"bad tool"}},
		{Enabled: true, FastRoute: "fast", ForceDeepOrigins: []string{""}},
	}
	for i, cfg := range cases {
		if err := cfg.Validate(); err == nil {
			t.Errorf("case %d: expected validation error for %+v", i, cfg)
		}
	}
}

func TestAdaptiveRouteAdapterDeterministicDecisionsAndCapabilities(t *testing.T) {
	defs := adaptiveTestDefs()
	fast := &scriptAdapter{name: "fast", responses: []*llm.LLMResponse{textResponse("fast ok", "fast_def")}}
	deep := &scriptAdapter{name: "deep", responses: []*llm.LLMResponse{textResponse("deep ok", "deep_def")}}

	circuits := NewCircuitManager(nil, nil)
	circuits.Register("fast_def", "https://fast.example", "d1", CircuitPolicy{FailureThreshold: 1, OpenDuration: time.Minute})

	adapter, err := NewAdaptiveRouteAdapter(&AdaptiveRouteOptions{
		Name:          "deep",
		FastRouteName: "fast",
		FastRoute:     SingleCandidateRoute("fast_def"),
		FastAdapter:   fast,
		DeepRouteName: "deep",
		DeepRoute:     SingleCandidateRoute("deep_def"),
		DeepAdapter:   deep,
		Definitions:   defs,
		Circuits:      circuits,
		Policy:        AdaptiveConfig{Enabled: true, FastRoute: "fast", DeepRoute: "deep"},
	})
	if err != nil {
		t.Fatalf("NewAdaptiveRouteAdapter: %v", err)
	}

	caps, ok := adapter.Capabilities()
	if !ok || caps.ContextTokens != 128000 {
		t.Fatalf("Capabilities() = (%+v, %v), want deep ContextTokens=128000", caps, ok)
	}

	simpleReq := &llm.LLMRequest{
		Contents: []*llm.Content{{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "hello there"}}}},
	}
	if d := adapter.Decide(t.Context(), simpleReq); d.Tier != TierHintFast || d.Reason != AdaptiveReasonSimpleTurn {
		t.Errorf("simple turn decision = %+v, want fast/simple_turn", d)
	}

	visionReq := &llm.LLMRequest{
		Contents: []*llm.Content{{Role: llm.RoleUser, Parts: []*llm.Part{
			{Text: "describe"},
			{InlineData: &llm.Blob{MIMEType: "image/png", Data: []byte{1, 2, 3}}},
		}}},
	}
	fastHintCtx := WithAdaptiveHints(t.Context(), &AdaptiveHints{TierHint: TierHintFast})
	if d := adapter.Decide(fastHintCtx, visionReq); d.Tier != TierHintDeep || d.Reason != AdaptiveReasonCapabilityGate {
		t.Errorf("vision with /fast decision = %+v, want deep/capability_gate", d)
	}

	deepHintCtx := WithAdaptiveHints(t.Context(), &AdaptiveHints{TierHint: TierHintDeep})
	if d := adapter.Decide(deepHintCtx, simpleReq); d.Tier != TierHintDeep || d.Reason != AdaptiveReasonOwnerOverrideDeep {
		t.Errorf("/deep decision = %+v, want deep/owner_override_deep", d)
	}

	originCtx := WithAdaptiveHints(t.Context(), &AdaptiveHints{Origin: "workflow"})
	if d := adapter.Decide(originCtx, simpleReq); d.Tier != TierHintDeep || d.Reason != AdaptiveReasonOriginDeep {
		t.Errorf("workflow origin decision = %+v, want deep/origin_deep", d)
	}

	skillCtx := WithAdaptiveHints(t.Context(), &AdaptiveHints{HasSkillPin: true})
	if d := adapter.Decide(skillCtx, simpleReq); d.Tier != TierHintDeep || d.Reason != AdaptiveReasonSkillActive {
		t.Errorf("skill active decision = %+v, want deep/skill_active", d)
	}

	toolIterReq := &llm.LLMRequest{
		Contents: []*llm.Content{
			{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "hi"}}},
			{Role: llm.RoleUser, Parts: []*llm.Part{{FunctionResponse: &llm.FunctionResponse{Name: "read_file"}}}},
			{Role: llm.RoleUser, Parts: []*llm.Part{{FunctionResponse: &llm.FunctionResponse{Name: "list_dir"}}}},
		},
	}
	if d := adapter.Decide(t.Context(), toolIterReq); d.Tier != TierHintDeep || d.Reason != AdaptiveReasonToolIterationEscalate {
		t.Errorf("tool iter decision = %+v, want deep/tool_iteration_escalate", d)
	}

	complexToolReq := &llm.LLMRequest{
		Contents: []*llm.Content{
			{Role: llm.RoleModel, Parts: []*llm.Part{{FunctionCall: &llm.FunctionCall{Name: "exec"}}}},
		},
	}
	if d := adapter.Decide(t.Context(), complexToolReq); d.Tier != TierHintDeep || d.Reason != AdaptiveReasonComplexToolActive {
		t.Errorf("complex tool decision = %+v, want deep/complex_tool_active", d)
	}

	codeFenceReq := &llm.LLMRequest{
		Contents: []*llm.Content{{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "fix:\n```go\nfunc f(){}\n```"}}}},
	}
	if d := adapter.Decide(t.Context(), codeFenceReq); d.Tier != TierHintDeep || d.Reason != AdaptiveReasonPromptComplexity {
		t.Errorf("code fence decision = %+v, want deep/prompt_complexity", d)
	}

	longPromptReq := &llm.LLMRequest{
		Contents: []*llm.Content{{Role: llm.RoleUser, Parts: []*llm.Part{{Text: strings.Repeat("a", 321)}}}},
	}
	if d := adapter.Decide(t.Context(), longPromptReq); d.Tier != TierHintDeep || d.Reason != AdaptiveReasonPromptComplexity {
		t.Errorf("long prompt decision = %+v, want deep/prompt_complexity", d)
	}

	circuits.RecordFailure(t.Context(), FormatCircuitKey("fast_def", "https://fast.example"), ErrorClassTransient)
	if d := adapter.Decide(fastHintCtx, simpleReq); d.Tier != TierHintDeep || d.Reason != AdaptiveReasonFastCircuitOpen {
		t.Errorf("open circuit decision = %+v, want deep/fast_circuit_open", d)
	}
}

func TestAdaptiveRouteAdapterSharedBudgetAndPreStreamEscalation(t *testing.T) {
	defs := adaptiveTestDefs()
	simpleReq := &llm.LLMRequest{
		Contents: []*llm.Content{{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "hello"}}}},
	}

	t.Run("escalates pre-stream on fast failure using ONE shared budget", func(t *testing.T) {
		fast := &scriptAdapter{name: "fast", err: errors.New("upstream 503")}
		deep := &scriptAdapter{name: "deep", responses: []*llm.LLMResponse{textResponse("recovered", "deep_def")}}
		adapter, err := NewAdaptiveRouteAdapter(&AdaptiveRouteOptions{
			Name:          "deep",
			FastRouteName: "fast",
			FastRoute:     SingleCandidateRoute("fast_def"),
			FastAdapter:   fast,
			DeepRouteName: "deep",
			DeepRoute:     SingleCandidateRoute("deep_def"),
			DeepAdapter:   deep,
			Definitions:   defs,
			Policy:        AdaptiveConfig{Enabled: true, FastRoute: "fast", DeepRoute: "deep"},
		})
		if err != nil {
			t.Fatalf("NewAdaptiveRouteAdapter: %v", err)
		}
		var got *llm.LLMResponse
		for resp, err := range adapter.GenerateContent(t.Context(), simpleReq, true) {
			if err != nil {
				t.Fatalf("GenerateContent: %v", err)
			}
			got = resp
		}
		if fast.calls != 1 || deep.calls != 1 {
			t.Fatalf("calls = fast:%d deep:%d, want 1/1", fast.calls, deep.calls)
		}
		if fast.sawBudget == nil || fast.sawBudget != deep.sawBudget {
			t.Fatalf("expected ONE shared InvocationBudget across fast and deep")
		}
		if got == nil || got.CustomMetadata["adaptive_escalated"] != true || got.CustomMetadata["adaptive_reason"] != AdaptiveReasonFastFailureEscalated {
			t.Fatalf("final metadata = %+v, want adaptive_escalated=true", got)
		}
	})

	t.Run("never escalates after emitting partial chunk", func(t *testing.T) {
		fast := &scriptAdapter{
			name: "fast",
			responses: []*llm.LLMResponse{
				{Content: &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{{Text: "hel"}}}, Partial: true},
			},
			err: errors.New("mid-stream disconnect"),
		}
		deep := &scriptAdapter{name: "deep", responses: []*llm.LLMResponse{textResponse("should not run", "deep_def")}}
		adapter, err := NewAdaptiveRouteAdapter(&AdaptiveRouteOptions{
			Name:          "deep",
			FastRouteName: "fast",
			FastRoute:     SingleCandidateRoute("fast_def"),
			FastAdapter:   fast,
			DeepRouteName: "deep",
			DeepRoute:     SingleCandidateRoute("deep_def"),
			DeepAdapter:   deep,
			Definitions:   defs,
			Policy:        AdaptiveConfig{Enabled: true, FastRoute: "fast", DeepRoute: "deep"},
		})
		if err != nil {
			t.Fatalf("NewAdaptiveRouteAdapter: %v", err)
		}
		var sawErr error
		partials := 0
		for resp, err := range adapter.GenerateContent(t.Context(), simpleReq, true) {
			if err != nil {
				sawErr = err
				break
			}
			if resp != nil && resp.Partial {
				partials++
			}
		}
		if sawErr == nil || partials != 1 || deep.calls != 0 {
			t.Fatalf("partials=%d err=%v deepCalls=%d, want 1 partial, error surfaced, 0 deep calls", partials, sawErr, deep.calls)
		}
	})

	t.Run("stamps single-candidate model_definition_id when unset and preserves existing", func(t *testing.T) {
		fastUnstamped := &scriptAdapter{
			name: "fast",
			responses: []*llm.LLMResponse{{
				Content:      &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{{Text: "fast"}}},
				TurnComplete: true,
			}},
		}
		deepStamped := &scriptAdapter{
			name:      "deep",
			responses: []*llm.LLMResponse{textResponse("deep", "fallback_candidate_2")},
		}
		adapter, err := NewAdaptiveRouteAdapter(&AdaptiveRouteOptions{
			Name:          "deep",
			FastRouteName: "fast",
			FastRoute:     SingleCandidateRoute("fast_def"),
			FastAdapter:   fastUnstamped,
			DeepRouteName: "deep",
			DeepRoute:     SingleCandidateRoute("deep_def"),
			DeepAdapter:   deepStamped,
			Definitions:   defs,
			Policy:        AdaptiveConfig{Enabled: true, FastRoute: "fast", DeepRoute: "deep"},
		})
		if err != nil {
			t.Fatalf("NewAdaptiveRouteAdapter: %v", err)
		}
		var gotFast *llm.LLMResponse
		for resp, err := range adapter.GenerateContent(t.Context(), simpleReq, false) {
			if err != nil {
				t.Fatalf("fast GenerateContent: %v", err)
			}
			gotFast = resp
		}
		if gotFast == nil || gotFast.CustomMetadata["model_definition_id"] != "fast_def" {
			t.Fatalf("fast metadata = %+v, want model_definition_id=fast_def", gotFast)
		}

		deepCtx := WithAdaptiveHints(t.Context(), &AdaptiveHints{TierHint: TierHintDeep})
		var gotDeep *llm.LLMResponse
		for resp, err := range adapter.GenerateContent(deepCtx, simpleReq, false) {
			if err != nil {
				t.Fatalf("deep GenerateContent: %v", err)
			}
			gotDeep = resp
		}
		if gotDeep == nil || gotDeep.CustomMetadata["model_definition_id"] != "fallback_candidate_2" {
			t.Fatalf("deep metadata = %+v, want preserved model_definition_id=fallback_candidate_2", gotDeep)
		}
	})

	t.Run("escalates pre-stream on empty or malformed fast response", func(t *testing.T) {
		fastEmpty := &scriptAdapter{
			name: "fast",
			responses: []*llm.LLMResponse{{
				Content:      &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{{Text: "   "}}},
				TurnComplete: true,
			}},
		}
		deep := &scriptAdapter{name: "deep", responses: []*llm.LLMResponse{textResponse("deep answer", "deep_def")}}
		adapter, err := NewAdaptiveRouteAdapter(&AdaptiveRouteOptions{
			Name:          "deep",
			FastRouteName: "fast",
			FastRoute:     SingleCandidateRoute("fast_def"),
			FastAdapter:   fastEmpty,
			DeepRouteName: "deep",
			DeepRoute:     SingleCandidateRoute("deep_def"),
			DeepAdapter:   deep,
			Definitions:   defs,
			Policy:        AdaptiveConfig{Enabled: true, FastRoute: "fast", DeepRoute: "deep"},
		})
		if err != nil {
			t.Fatalf("NewAdaptiveRouteAdapter: %v", err)
		}
		var got *llm.LLMResponse
		for resp, err := range adapter.GenerateContent(t.Context(), simpleReq, false) {
			if err != nil {
				t.Fatalf("GenerateContent: %v", err)
			}
			got = resp
		}
		if fastEmpty.calls != 1 || deep.calls != 1 || got == nil || got.CustomMetadata["adaptive_escalated"] != true {
			t.Fatalf("empty-response escalation failed: fast=%d deep=%d got=%+v", fastEmpty.calls, deep.calls, got)
		}
	})

	t.Run("respects EscalateOnFastFailure false", func(t *testing.T) {
		disableEscalate := false
		fast := &scriptAdapter{name: "fast", err: errors.New("fast failed")}
		deep := &scriptAdapter{name: "deep", responses: []*llm.LLMResponse{textResponse("should not run", "deep_def")}}
		adapter, err := NewAdaptiveRouteAdapter(&AdaptiveRouteOptions{
			Name:          "deep",
			FastRouteName: "fast",
			FastRoute:     SingleCandidateRoute("fast_def"),
			FastAdapter:   fast,
			DeepRouteName: "deep",
			DeepRoute:     SingleCandidateRoute("deep_def"),
			DeepAdapter:   deep,
			Definitions:   defs,
			Policy:        AdaptiveConfig{Enabled: true, FastRoute: "fast", DeepRoute: "deep", EscalateOnFastFailure: &disableEscalate},
		})
		if err != nil {
			t.Fatalf("NewAdaptiveRouteAdapter: %v", err)
		}
		var sawErr error
		for _, err := range adapter.GenerateContent(t.Context(), simpleReq, false) {
			if err != nil {
				sawErr = err
			}
		}
		if sawErr == nil || deep.calls != 0 {
			t.Fatalf("err=%v deepCalls=%d, want fast error surfaced with 0 deep calls", sawErr, deep.calls)
		}
	})
}

func TestCircuitManagerCanAllowDoesNotConsumeHalfOpenProbe(t *testing.T) {
	now := time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC)
	circuits := NewCircuitManager(nil, nil)
	circuits.now = func() time.Time { return now }
	key := FormatCircuitKey("fast_def", "https://fast.example")
	circuits.Register("fast_def", "https://fast.example", "d1", CircuitPolicy{FailureThreshold: 1, OpenDuration: time.Minute})
	circuits.RecordFailure(t.Context(), key, ErrorClassTransient)

	if circuits.canAllow(key) {
		t.Fatal("canAllow = true while open, want false")
	}
	now = now.Add(2 * time.Minute)
	if !circuits.canAllow(key) {
		t.Fatal("canAllow = false after open duration, want true")
	}
	allowed, isProbe := circuits.Allow(key)
	if !allowed || !isProbe {
		t.Fatalf("Allow() after canAllow() = (%v, %v), want (true, true)", allowed, isProbe)
	}
}

func TestAdaptiveRouteAdapterEffortRoutingAndCapabilitySafety(t *testing.T) {
	defs := adaptiveTestDefs()
	simpleReq := &llm.LLMRequest{
		Contents: []*llm.Content{{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "hello"}}}},
	}

	t.Run("non-reasoning fast serves auto effort without capability gate and omits ThinkingConfig", func(t *testing.T) {
		fast := &scriptAdapter{name: "fast", responses: []*llm.LLMResponse{textResponse("hi", "fast_def")}}
		deep := &scriptAdapter{name: "deep", responses: []*llm.LLMResponse{textResponse("deep", "deep_def")}}
		var observed []EffortDecision
		adapter, err := NewAdaptiveRouteAdapter(&AdaptiveRouteOptions{
			Name:           "deep",
			FastRouteName:  "fast",
			FastRoute:      SingleCandidateRoute("fast_def"),
			FastAdapter:    fast,
			DeepRouteName:  "deep",
			DeepRoute:      SingleCandidateRoute("deep_def"),
			DeepAdapter:    deep,
			Definitions:    defs,
			Policy:         AdaptiveConfig{Enabled: true, FastRoute: "fast", DeepRoute: "deep"},
			EffortObserver: func(_ context.Context, d EffortDecision) { observed = append(observed, d) },
		})
		if err != nil {
			t.Fatalf("NewAdaptiveRouteAdapter: %v", err)
		}
		var got *llm.LLMResponse
		for resp, err := range adapter.GenerateContent(t.Context(), simpleReq, false) {
			if err != nil {
				t.Fatalf("GenerateContent: %v", err)
			}
			got = resp
		}
		if fast.calls != 1 || deep.calls != 0 {
			t.Fatalf("calls = fast:%d deep:%d, want 1/0", fast.calls, deep.calls)
		}
		if fast.lastReq != nil && fast.lastReq.Config != nil && fast.lastReq.Config.ThinkingConfig != nil {
			t.Fatalf("expected ThinkingConfig omitted on non-reasoning fast model, got %+v", fast.lastReq.Config.ThinkingConfig)
		}
		if got.CustomMetadata["effort_reason"] != EffortReasonCapabilityDisabled || got.CustomMetadata["effort_level"] != "off" {
			t.Fatalf("metadata = %+v, want effort_capability_disabled/off", got.CustomMetadata)
		}
		if len(observed) != 1 || observed[0].Reason != EffortReasonCapabilityDisabled {
			t.Fatalf("observed = %+v", observed)
		}
	})

	t.Run("explicit /effort high and max route to deep with AdaptiveReasonEffortOverride", func(t *testing.T) {
		for _, lvl := range []EffortLevel{EffortHigh, EffortMax} {
			fast := &scriptAdapter{name: "fast", responses: []*llm.LLMResponse{textResponse("fast", "fast_def")}}
			deep := &scriptAdapter{name: "deep", responses: []*llm.LLMResponse{textResponse("deep", "deep_def")}}
			adapter, err := NewAdaptiveRouteAdapter(&AdaptiveRouteOptions{
				Name:          "deep",
				FastRouteName: "fast",
				FastRoute:     SingleCandidateRoute("fast_def"),
				FastAdapter:   fast,
				DeepRouteName: "deep",
				DeepRoute:     SingleCandidateRoute("deep_def"),
				DeepAdapter:   deep,
				Definitions:   defs,
				Policy:        AdaptiveConfig{Enabled: true, FastRoute: "fast", DeepRoute: "deep"},
			})
			if err != nil {
				t.Fatalf("NewAdaptiveRouteAdapter: %v", err)
			}
			ctx := WithAdaptiveHints(t.Context(), &AdaptiveHints{EffortHint: lvl})
			var got *llm.LLMResponse
			for resp, err := range adapter.GenerateContent(ctx, simpleReq, false) {
				if err != nil {
					t.Fatalf("GenerateContent: %v", err)
				}
				got = resp
			}
			if fast.calls != 0 || deep.calls != 1 {
				t.Fatalf("level=%s calls = fast:%d deep:%d, want 0/1", lvl, fast.calls, deep.calls)
			}
			if got.CustomMetadata["adaptive_reason"] != AdaptiveReasonEffortOverride {
				t.Fatalf("adaptive_reason = %v, want %s", got.CustomMetadata["adaptive_reason"], AdaptiveReasonEffortOverride)
			}
			if deep.lastReq == nil || deep.lastReq.Config == nil || deep.lastReq.Config.ThinkingConfig == nil || deep.lastReq.Config.ThinkingConfig.ThinkingLevel != string(lvl) {
				t.Fatalf("deep ThinkingConfig = %+v, want level %s", deep.lastReq, lvl)
			}
			if got.CustomMetadata["effort_level"] != string(lvl) || got.CustomMetadata["effort_reason"] != EffortReasonOwnerOverride {
				t.Fatalf("effort metadata = %+v", got.CustomMetadata)
			}
		}
	})

	t.Run("fast failure escalation attaches medium ThinkingConfig on deep", func(t *testing.T) {
		fast := &scriptAdapter{name: "fast", err: errors.New("upstream 503")}
		deep := &scriptAdapter{name: "deep", responses: []*llm.LLMResponse{textResponse("recovered", "deep_def")}}
		adapter, err := NewAdaptiveRouteAdapter(&AdaptiveRouteOptions{
			Name:          "deep",
			FastRouteName: "fast",
			FastRoute:     SingleCandidateRoute("fast_def"),
			FastAdapter:   fast,
			DeepRouteName: "deep",
			DeepRoute:     SingleCandidateRoute("deep_def"),
			DeepAdapter:   deep,
			Definitions:   defs,
			Policy:        AdaptiveConfig{Enabled: true, FastRoute: "fast", DeepRoute: "deep"},
		})
		if err != nil {
			t.Fatalf("NewAdaptiveRouteAdapter: %v", err)
		}
		var got *llm.LLMResponse
		for resp, err := range adapter.GenerateContent(t.Context(), simpleReq, false) {
			if err != nil {
				t.Fatalf("GenerateContent: %v", err)
			}
			got = resp
		}
		if deep.lastReq == nil || deep.lastReq.Config == nil || deep.lastReq.Config.ThinkingConfig == nil || deep.lastReq.Config.ThinkingConfig.ThinkingLevel != string(EffortMedium) {
			t.Fatalf("escalated deep ThinkingConfig = %+v, want medium", deep.lastReq)
		}
		if got.CustomMetadata["effort_level"] != string(EffortMedium) {
			t.Fatalf("effort_level = %v, want medium", got.CustomMetadata["effort_level"])
		}
	})

	t.Run("speculative fast failure does not double-escalate floor before deep retry", func(t *testing.T) {
		reasoningDefs := adaptiveTestDefs()
		fastDef := reasoningDefs["fast_def"]
		fastDef.Capabilities.Reasoning = true
		reasoningDefs["fast_def"] = fastDef

		fast := &scriptAdapter{name: "fast", err: errors.New("upstream 503")}
		deep := &scriptAdapter{name: "deep", responses: []*llm.LLMResponse{textResponse("recovered", "deep_def")}}
		adapter, err := NewAdaptiveRouteAdapter(&AdaptiveRouteOptions{
			Name:          "deep",
			FastRouteName: "fast",
			FastRoute:     SingleCandidateRoute("fast_def"),
			FastAdapter:   fast,
			DeepRouteName: "deep",
			DeepRoute:     SingleCandidateRoute("deep_def"),
			DeepAdapter:   deep,
			Definitions:   reasoningDefs,
			Policy:        AdaptiveConfig{Enabled: true, FastRoute: "fast", DeepRoute: "deep"},
		})
		if err != nil {
			t.Fatalf("NewAdaptiveRouteAdapter: %v", err)
		}
		signals := NewEffortStepSignals()
		signals.RecordToolResult(true)
		ctx := WithAdaptiveHints(t.Context(), &AdaptiveHints{
			PersonaEffort: EffortLow,
			StepSignals:   signals,
		})
		var got *llm.LLMResponse
		for resp, err := range adapter.GenerateContent(ctx, simpleReq, false) {
			if err != nil {
				t.Fatalf("GenerateContent: %v", err)
			}
			got = resp
		}
		if got == nil || got.CustomMetadata["effort_level"] != string(EffortMedium) {
			t.Fatalf("effort_level = %v, want medium (no double bump on same step)", got)
		}
		if snap := signals.Snapshot(); snap.Floor != EffortMedium {
			t.Fatalf("signals.Floor = %q, want medium", snap.Floor)
		}
	})
}
