package usage

import (
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestPricePerMillionRoundingMediaAndZeroRate(t *testing.T) {
	t.Parallel()

	p := &Price{
		ModelDefinitionID:                "gpt_4o_mini",
		Currency:                         "USD",
		MicrosPerMillionInputTokens:      150_000,
		MicrosPerMillionOutputTokens:     600_000,
		MicrosPerMillionCacheTokens:      75_000,
		MicrosPerMillionCacheWriteTokens: 200_000,
		MicrosPerMillionReasoningTokens:  600_000,
		MicrosPerImage:                   40_000,
		MicrosPerAudioSecond:             500,
		MicrosPerTTSChar:                 15,
		EffectiveFrom:                    time.Unix(0, 0),
		MaxReservationRate:               100,
		Source:                           "config",
	}

	if got := p.CostMicros(&Usage{InputTokens: 1_000_000}); got != 150_000 {
		t.Fatalf("1M input tokens at $0.15/1M = %d, want 150000", got)
	}
	if got := p.CostMicros(&Usage{}); got != 0 {
		t.Fatalf("zero usage cost = %d, want 0", got)
	}
	if got := p.CostMicros(&Usage{InputTokens: 1, OutputTokens: 1, CacheTokens: 1, CacheWriteTokens: 1, ReasoningTokens: 1}); got != 2 {
		t.Fatalf("mixed tiny tokens cost = %d, want 2 ((150000+600000+75000+200000+600000=1625000) -> 2)", got)
	}
	if got := p.CostMicros(&Usage{InputTokens: 1_000_000, GeneratedImages: 2, AudioSeconds: 3, TTSCharacters: 10}); got != 150_000+80_000+1_500+150 {
		t.Fatalf("tokens + media cost = %d, want %d", got, 150_000+80_000+1_500+150)
	}

	resReq := &ReserveRequest{
		KnownInputTokens:         1_000_000,
		RequestedMaxOutputTokens: 0,
		EstimatedImages:          2,
	}
	if got := p.ReserveRequestCostMicros(resReq); got != 150_000+80_000 {
		t.Fatalf("ReserveRequestCostMicros(tokens+images) = %d, want 230000", got)
	}
}

func TestZeroRateModelsReserveAndSettleZeroMicros(t *testing.T) {
	t.Parallel()

	for _, source := range []string{"operator_local", "operator_unmetered"} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			db := sqlitetest.OpenMigrated(t, Schema())
			prices := NewPriceRegistry()
			if err := prices.Put(&Price{
				ModelDefinitionID:  "free_model",
				Currency:           "USD",
				EffectiveFrom:      time.Unix(0, 0),
				MaxReservationRate: 100,
				Source:             source,
			}); err != nil {
				t.Fatalf("Put: %v", err)
			}
			ledger, err := NewLedger(db, &LedgerOptions{
				Prices:         prices,
				Currency:       "USD",
				DailyCapMicros: 10_000_000,
			})
			if err != nil {
				t.Fatalf("NewLedger: %v", err)
			}
			res, err := ledger.Reserve(t.Context(), &ReserveRequest{
				InvocationID:             "inv-zero-" + source,
				ModelDefinitionID:        "free_model",
				KnownInputTokens:         1000,
				RequestedMaxOutputTokens: 4096,
			})
			if err != nil {
				t.Fatalf("Reserve: %v", err)
			}
			if res.ReservedCostMicros != 0 {
				t.Fatalf("ReservedCostMicros = %d, want 0", res.ReservedCostMicros)
			}
			settled, err := ledger.Settle(t.Context(), &SettleRequest{
				ReservationID: res.ID,
				Usage:         Usage{InputTokens: 1000, OutputTokens: 500},
			})
			if err != nil {
				t.Fatalf("Settle: %v", err)
			}
			if settled.CostMicros != 0 {
				t.Fatalf("settled CostMicros = %d, want 0", settled.CostMicros)
			}
		})
	}
}

func TestPricesFileRejectsLegacyFieldNamesWithNewNames(t *testing.T) {
	t.Parallel()

	cases := []struct {
		oldKey string
		newKey string
	}{
		{"micros_per_input_token", "micros_per_million_input_tokens"},
		{"micros_per_output_token", "micros_per_million_output_tokens"},
		{"micros_per_cache_token", "micros_per_million_cache_tokens"},
		{"micros_per_cache_write_token", "micros_per_million_cache_write_tokens"},
		{"micros_per_reasoning_token", "micros_per_million_reasoning_tokens"},
	}
	for _, tc := range cases {
		t.Run(tc.oldKey, func(t *testing.T) {
			t.Parallel()
			body := "version: 2\nprices:\n  - model_definition_id: primary\n    currency: USD\n    " + tc.oldKey + ": 10\n    effective_from: \"2026-01-01T00:00:00Z\"\n    max_reservation_rate: 100\n"
			err := LoadPricesReader(strings.NewReader(body), NewPriceRegistry())
			if err == nil {
				t.Fatalf("expected error for legacy field %q", tc.oldKey)
			}
			if !fault.HasCode(err, ErrorCodePriceVersionInvalid) {
				t.Fatalf("err = %v, want code %s", err, ErrorCodePriceVersionInvalid)
			}
			if !strings.Contains(err.Error(), tc.newKey) {
				t.Fatalf("err = %q, want message naming %q", err.Error(), tc.newKey)
			}
		})
	}

	unknownFieldBody := "version: 2\nprices:\n  - model_definition_id: primary\n    currency: USD\n    unknown_rate: 1\n    effective_from: \"2026-01-01T00:00:00Z\"\n    max_reservation_rate: 100\n"
	if err := LoadPricesReader(strings.NewReader(unknownFieldBody), NewPriceRegistry()); err == nil {
		t.Fatal("expected strict parser to reject unknown field in prices file")
	}
}
