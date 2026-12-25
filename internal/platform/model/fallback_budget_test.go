package model

import (
	"context"
	"github.com/anggasct/aura/internal/platform/llm"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/usage"
)

func TestFallbackCostBudgetExceeded(t *testing.T) {
	pricedDef := Definition{
		Protocol: ProtocolOpenAIChatCompat,
		Model:    "test-model",
		Capabilities: Capabilities{
			ContextTokens:                128000,
			Tokenizer:                    "cl100k_base",
			Streaming:                    true,
			Tools:                        true,
			MicrosPerMillionInputTokens:  10000000,
			MicrosPerMillionOutputTokens: 500000000,
		},
	}
	defs := map[string]Definition{"expensive": pricedDef}

	route := ModelRoute{
		Candidates:          []string{"expensive"},
		MaxProviderAttempts: 1,
		CostBudgetUSD:       0.001, // 1,000 micros
	}

	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:            "expensive",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  10000000,
		MicrosPerMillionOutputTokens: 500000000,
		MaxReservationRate:           100,
		EffectiveFrom:                time.Unix(0, 0).UTC(),
	}); err != nil {
		t.Fatalf("register price: %v", err)
	}

	expensive := &mockCandidateLLM{
		name: "expensive",
		responses: []*llm.LLMResponse{
			{
				Content:      &llm.Content{Parts: []*llm.Part{{Text: "costly answer"}}},
				TurnComplete: true,
				UsageMetadata: &llm.UsageMetadata{
					PromptTokenCount:     2,
					CandidatesTokenCount: 4,
				},
			},
		},
	}

	fallback := NewFallbackAdapter("primary-route", route, defs, nil, MapAdapterResolver{"expensive": expensive}).WithPrices(prices)

	req := &llm.LLMRequest{
		Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello"}}}},
	}
	var gotErr error
	for _, err := range fallback.GenerateContent(context.Background(), req, false) {
		if err != nil {
			gotErr = err
		}
	}
	if gotErr == nil {
		t.Fatal("invocation crossing cost_budget_usd succeeded; want model_budget_exceeded")
	}
	if !fault.HasCode(gotErr, ErrorCodeBudgetExceeded) {
		t.Fatalf("error = %v, want code %s", gotErr, ErrorCodeBudgetExceeded)
	}

	cheap := &mockCandidateLLM{
		name: "expensive",
		responses: []*llm.LLMResponse{
			{
				Content:      &llm.Content{Parts: []*llm.Part{{Text: "cheap answer"}}},
				TurnComplete: true,
				UsageMetadata: &llm.UsageMetadata{
					PromptTokenCount:     1,
					CandidatesTokenCount: 1,
				},
			},
		},
	}
	underCap := NewFallbackAdapter("primary-route", route, defs, nil, MapAdapterResolver{"expensive": cheap}).WithPrices(prices)
	for _, err := range underCap.GenerateContent(context.Background(), req, false) {
		if err != nil {
			t.Fatalf("invocation under the cost cap failed: %v", err)
		}
	}
}

func TestFallback_MidStreamFailureTripsCircuitAndIgnoresCancel(t *testing.T) {
	t.Parallel()

	t.Run("non-canceled mid-stream failures trip circuit breaker", func(t *testing.T) {
		t.Parallel()
		primaryDef := validDefinition(ProtocolOpenAIChatCompat, Capabilities{Streaming: true})
		defs := map[string]Definition{"primary": primaryDef}
		route := ModelRoute{Candidates: []string{"primary"}}

		circuits := NewCircuitManager(time.Now, nil)
		circuits.Register("primary", primaryDef.BaseURL, "digest-1", CircuitPolicy{
			FailureThreshold: 2,
			OpenDuration:     time.Minute,
			MaxOpenDuration:  time.Hour,
		})

		flaky := &mockCandidateLLM{
			name: "primary",
			streamResponses: []*llm.LLMResponse{
				{Content: &llm.Content{Parts: []*llm.Part{{Text: "chunk-1"}}}, Partial: true},
			},
			errAfterChunk: 1,
			generateErr:   codedError(ErrorCodeStreamInvalid, ErrStreamTruncated, "truncated"),
		}
		fb := NewFallbackAdapter("route", route, defs, circuits, MapAdapterResolver{"primary": flaky})

		for attempt := range 2 {
			var gotErr error
			for _, err := range fb.GenerateContent(t.Context(), &llm.LLMRequest{}, true) {
				if err != nil {
					gotErr = err
				}
			}
			if !fault.HasCode(gotErr, ErrorCodeFallbackBoundary) {
				t.Fatalf("attempt %d: err = %v, want %s", attempt+1, gotErr, ErrorCodeFallbackBoundary)
			}
		}

		statuses := circuits.Inspect()
		if len(statuses) != 1 || statuses[0].State != CircuitStateOpen || statuses[0].ConsecutiveFailures != 2 {
			t.Fatalf("circuit status = %+v, want open with 2 consecutive failures", statuses)
		}
	})

	t.Run("canceled mid-stream error does not penalize circuit", func(t *testing.T) {
		t.Parallel()
		primaryDef := validDefinition(ProtocolOpenAIChatCompat, Capabilities{Streaming: true})
		defs := map[string]Definition{"primary": primaryDef}
		route := ModelRoute{Candidates: []string{"primary"}}

		circuits := NewCircuitManager(time.Now, nil)
		circuits.Register("primary", primaryDef.BaseURL, "digest-1", CircuitPolicy{
			FailureThreshold: 1,
			OpenDuration:     time.Minute,
			MaxOpenDuration:  time.Hour,
		})

		canceledStream := &mockCandidateLLM{
			name: "primary",
			streamResponses: []*llm.LLMResponse{
				{Content: &llm.Content{Parts: []*llm.Part{{Text: "chunk-1"}}}, Partial: true},
			},
			errAfterChunk: 1,
			generateErr:   context.Canceled,
		}
		fb := NewFallbackAdapter("route", route, defs, circuits, MapAdapterResolver{"primary": canceledStream})

		var gotErr error
		for _, err := range fb.GenerateContent(t.Context(), &llm.LLMRequest{}, true) {
			if err != nil {
				gotErr = err
			}
		}
		if !fault.HasCode(gotErr, ErrorCodeFallbackBoundary) {
			t.Fatalf("err = %v, want %s", gotErr, ErrorCodeFallbackBoundary)
		}
		statuses := circuits.Inspect()
		if len(statuses) != 1 || statuses[0].State != CircuitStateClosed || statuses[0].ConsecutiveFailures != 0 {
			t.Fatalf("circuit status = %+v, want closed with 0 failures on cancel", statuses)
		}
	})
}

func TestFallback_StreamingCostBudgetEvaluatedBeforeFinalYield(t *testing.T) {
	t.Parallel()

	pricedDef := Definition{
		Protocol: ProtocolOpenAIChatCompat,
		Model:    "test-model",
		Capabilities: Capabilities{
			ContextTokens:                128000,
			Tokenizer:                    "cl100k_base",
			Streaming:                    true,
			Tools:                        true,
			MicrosPerMillionInputTokens:  10000000,
			MicrosPerMillionOutputTokens: 500000000,
		},
	}
	defs := map[string]Definition{"expensive": pricedDef}
	route := ModelRoute{
		Candidates:          []string{"expensive"},
		MaxProviderAttempts: 1,
		CostBudgetUSD:       0.001,
	}

	t.Run("over-cap final response is withheld when budget exceeded", func(t *testing.T) {
		t.Parallel()
		mock := &mockCandidateLLM{
			name: "expensive",
			streamResponses: []*llm.LLMResponse{
				{
					Content: &llm.Content{Parts: []*llm.Part{{Text: "partial"}}},
					Partial: true,
				},
				{
					Content:      &llm.Content{Parts: []*llm.Part{{Text: "final costly answer"}}},
					Partial:      false,
					TurnComplete: true,
					UsageMetadata: &llm.UsageMetadata{
						PromptTokenCount:     2,
						CandidatesTokenCount: 4,
					},
				},
			},
		}
		fb := NewFallbackAdapter("route", route, defs, nil, MapAdapterResolver{"expensive": mock})

		var partials, finals int
		var gotErr error
		for resp, err := range fb.GenerateContent(t.Context(), sampleRequest("hi"), true) {
			if err != nil {
				gotErr = err
				continue
			}
			if resp.Partial {
				partials++
			} else {
				finals++
			}
		}
		if partials != 1 {
			t.Fatalf("partials = %d, want 1", partials)
		}
		if finals != 0 {
			t.Fatalf("finals = %d, want 0 when cost budget exceeded", finals)
		}
		if !fault.HasCode(gotErr, ErrorCodeBudgetExceeded) {
			t.Fatalf("err = %v, want %s", gotErr, ErrorCodeBudgetExceeded)
		}
	})

	t.Run("under-cap streaming response charges cost once and yields final", func(t *testing.T) {
		t.Parallel()
		mock := &mockCandidateLLM{
			name: "expensive",
			streamResponses: []*llm.LLMResponse{
				{
					Content: &llm.Content{Parts: []*llm.Part{{Text: "partial"}}},
					Partial: true,
				},
				{
					Content:      &llm.Content{Parts: []*llm.Part{{Text: "cheap answer"}}},
					Partial:      false,
					TurnComplete: true,
					UsageMetadata: &llm.UsageMetadata{
						PromptTokenCount:     1,
						CandidatesTokenCount: 1,
					},
				},
			},
		}
		budget, err := NewInvocationBudget(BudgetParams{CostCeilingUSD: 0.0006})
		if err != nil {
			t.Fatalf("NewInvocationBudget: %v", err)
		}
		fb := NewFallbackAdapter("route", route, defs, nil, MapAdapterResolver{"expensive": mock})

		ctx := WithInvocationBudget(t.Context(), budget)
		var finals int
		for resp, genErr := range fb.GenerateContent(ctx, sampleRequest("hi"), true) {
			if genErr != nil {
				t.Fatalf("unexpected error: %v", genErr)
			}
			if !resp.Partial {
				finals++
			}
		}
		if finals != 1 {
			t.Fatalf("finals = %d, want 1", finals)
		}
		_, _, _, costUSD := budget.Consumed()
		wantCost := 0.00051
		if costUSD < wantCost-1e-9 || costUSD > wantCost+1e-9 {
			t.Fatalf("consumed cost = %v, want %v (charged once)", costUSD, wantCost)
		}
	})
}
