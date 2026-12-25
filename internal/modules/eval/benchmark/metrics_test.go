package benchmark

import (
	"math"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

func TestPassAtKAndPassPowK(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		n           int
		c           int
		k           int
		wantPassAtK float64
		wantPassPow float64
	}{
		{name: "zero_passing", n: 5, c: 0, k: 1, wantPassAtK: 0.0, wantPassPow: 0.0},
		{name: "all_passing", n: 5, c: 5, k: 3, wantPassAtK: 1.0, wantPassPow: 1.0},
		{name: "n_minus_c_less_than_k", n: 5, c: 3, k: 3, wantPassAtK: 1.0, wantPassPow: 0.6 * 0.6 * 0.6},
		{name: "exact_3_of_5_k2", n: 5, c: 2, k: 2, wantPassAtK: 1.0 - 3.0/10.0, wantPassPow: 0.16},
		{name: "exact_1_of_3_k1", n: 3, c: 1, k: 1, wantPassAtK: 1.0 / 3.0, wantPassPow: 1.0 / 3.0},
		{name: "exact_2_of_3_k2", n: 3, c: 2, k: 2, wantPassAtK: 1.0, wantPassPow: 4.0 / 9.0},
		{name: "exact_1_of_10_k5", n: 10, c: 1, k: 5, wantPassAtK: 0.5, wantPassPow: math.Pow(0.1, 5)},
		{name: "exact_5_of_10_k3", n: 10, c: 5, k: 3, wantPassAtK: 1.0 - 10.0/120.0, wantPassPow: 0.125},
		{name: "invalid_n_zero", n: 0, c: 0, k: 1, wantPassAtK: 0.0, wantPassPow: 0.0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotAt := PassAtK(tc.n, tc.c, tc.k)
			if math.Abs(gotAt-tc.wantPassAtK) > 1e-12 {
				t.Errorf("PassAtK(%d, %d, %d) = %.12f, want %.12f", tc.n, tc.c, tc.k, gotAt, tc.wantPassAtK)
			}
			gotPow := PassPowK(tc.n, tc.c, tc.k)
			if math.Abs(gotPow-tc.wantPassPow) > 1e-12 {
				t.Errorf("PassPowK(%d, %d, %d) = %.12f, want %.12f", tc.n, tc.c, tc.k, gotPow, tc.wantPassPow)
			}
		})
	}
}

func TestCacheHitRatio(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		cached int64
		prompt int64
		want   float64
	}{
		{name: "zero_prompt", cached: 0, prompt: 0, want: 0.0},
		{name: "negative_prompt", cached: 10, prompt: -5, want: 0.0},
		{name: "zero_cached", cached: 0, prompt: 1000, want: 0.0},
		{name: "half_cached", cached: 500, prompt: 1000, want: 0.5},
		{name: "clamped_at_one", cached: 1200, prompt: 1000, want: 1.0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := CacheHitRatio(tc.cached, tc.prompt)
			if math.Abs(got-tc.want) > 1e-12 {
				t.Errorf("CacheHitRatio(%d, %d) = %f, want %f", tc.cached, tc.prompt, got, tc.want)
			}
		})
	}
}

func TestPercentileMS(t *testing.T) {
	t.Parallel()

	if got := PercentileMS(nil, 50); got != 0 {
		t.Fatalf("empty PercentileMS = %d, want 0", got)
	}
	values := []int64{500, 100, 400, 200, 300, 1000, 600, 700, 800, 900}
	if got := PercentileMS(values, 50); got != 500 {
		t.Errorf("p50 = %d, want 500", got)
	}
	if got := PercentileMS(values, 95); got != 1000 {
		t.Errorf("p95 = %d, want 1000", got)
	}
	if got := PercentileMS([]int64{42}, 95); got != 42 {
		t.Errorf("single element p95 = %d, want 42", got)
	}
}

func TestExtractTrialMetricsDisjointUsageAndLoopRefusalStrings(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 19, 16, 0, 0, 0, time.UTC)

	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:                "primary",
		Currency:                         "USD",
		MicrosPerMillionInputTokens:      10000000,
		MicrosPerMillionOutputTokens:     20000000,
		MicrosPerMillionCacheTokens:      2000000,
		MicrosPerMillionCacheWriteTokens: 5000000,
		MicrosPerMillionReasoningTokens:  15000000,
		EffectiveFrom:                    now.Add(-time.Hour),
		MaxReservationRate:               100,
	}); err != nil {
		t.Fatalf("prices.Put: %v", err)
	}

	ev1 := makeAssistantEvent(1, "reply", &llm.UsageMetadata{
		PromptTokenCount:        200,
		CachedContentTokenCount: 700,
		CacheCreationTokenCount: 100,
		CandidatesTokenCount:    50,
		ThoughtsTokenCount:      20,
	}, "primary")

	loopEv1, err := turnstore.RuntimeEventFromLLM(replaySessionID, "t1", &llm.Event{
		ID:        "loop-1",
		Author:    "tool",
		Timestamp: now,
		LLMResponse: llm.LLMResponse{
			Content: &llm.Content{
				Role: "user",
				Parts: []*llm.Part{{
					FunctionResponse: &llm.FunctionResponse{
						ID:       "c1",
						Name:     "fetch",
						Response: map[string]any{"error": "tool_budget_exhausted: repeated the same call without new results"},
					},
				}},
			},
		},
	})
	if err != nil {
		t.Fatalf("RuntimeEventFromLLM loopEv1: %v", err)
	}
	loopEv1.Sequence = 2

	loopEv2, err := turnstore.RuntimeEventFromLLM(replaySessionID, "t1", &llm.Event{
		ID:        "loop-2",
		Author:    "tool",
		Timestamp: now,
		LLMResponse: llm.LLMResponse{
			Content: &llm.Content{
				Role: "user",
				Parts: []*llm.Part{{
					FunctionResponse: &llm.FunctionResponse{
						ID:       "c2",
						Name:     "fetch",
						Response: map[string]any{"error": "tool_budget_exhausted: repeated the same oscillation cycle without new results"},
					},
				}},
			},
		},
	})
	if err != nil {
		t.Fatalf("RuntimeEventFromLLM loopEv2: %v", err)
	}
	loopEv2.Sequence = 3

	m, err := ExtractTrialMetrics(
		[]turn.Event{ev1, loopEv1, loopEv2},
		"primary",
		&PriceRegistryPricer{Registry: prices, Currency: "USD"},
		nil,
		now,
	)
	if err != nil {
		t.Fatalf("ExtractTrialMetrics: %v", err)
	}
	if m.PromptTokens != 1000 || m.CachedTokens != 700 || m.OutputTokens != 50 || m.ThinkingTokens != 20 {
		t.Fatalf("unexpected token totals: %+v", m)
	}
	if got := CacheHitRatio(m.CachedTokens, m.PromptTokens); math.Abs(got-0.7) > 1e-12 {
		t.Errorf("CacheHitRatio = %f, want 0.7", got)
	}
	wantCost := int64(200*10 + 700*2 + 100*5 + 50*20 + 20*15)
	if m.CostMicros != wantCost {
		t.Errorf("CostMicros = %d, want %d", m.CostMicros, wantCost)
	}
	if !m.LoopTriggered || m.LoopInterventions != 2 {
		t.Errorf("loop metrics = (%v, %d), want (true, 2)", m.LoopTriggered, m.LoopInterventions)
	}
}
