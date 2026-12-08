package usage

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestSpeechUsageReserveSettlePaidAndFree(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schema())
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)

	prices := NewPriceRegistry()
	if err := prices.Put(&Price{
		ModelDefinitionID:    "speech:groq:whisper-large-v3-turbo",
		Capability:           "stt",
		Currency:             "USD",
		MicrosPerAudioSecond: 11,
		EffectiveFrom:        now.Add(-time.Hour),
		MaxReservationRate:   100,
	}); err != nil {
		t.Fatalf("Put paid stt price: %v", err)
	}
	if err := prices.Put(&Price{
		ModelDefinitionID:  "speech:local:kokoro",
		Capability:         "tts",
		Currency:           "USD",
		MicrosPerTTSChar:   0,
		EffectiveFrom:      now.Add(-time.Hour),
		MaxReservationRate: 100,
	}); err != nil {
		t.Fatalf("Put free tts price: %v", err)
	}

	ledger, err := NewLedger(db, &LedgerOptions{
		Prices:           prices,
		Currency:         "USD",
		DailyCapMicros:   500,
		MonthlyCapMicros: 5000,
		PrincipalCaps:    map[string]int64{"trusted": 500},
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}

	resPaid, err := ledger.Reserve(ctx, &ReserveRequest{
		InvocationID:          "speech:turn-1:stt:1",
		Attempt:               0,
		ModelDefinitionID:     "speech:groq:whisper-large-v3-turbo",
		PrincipalID:           "owner",
		PrincipalClass:        "owner",
		EstimatedAudioSeconds: 10,
	})
	if err != nil {
		t.Fatalf("Reserve paid: %v", err)
	}
	if resPaid.ReservedCostMicros != 110 {
		t.Fatalf("ReservedCostMicros = %d, want 110", resPaid.ReservedCostMicros)
	}
	setPaid, err := ledger.Settle(ctx, &SettleRequest{
		ReservationID: resPaid.ID,
		Usage:         Usage{AudioSeconds: 12},
		UsageJSON:     json.RawMessage(`{"op":"stt","audio_seconds":12}`),
	})
	if err != nil {
		t.Fatalf("Settle paid: %v", err)
	}
	if setPaid.CostMicros != 132 || setPaid.Accounting != accountingReported {
		t.Fatalf("paid settlement = %+v, want cost=132 accounting=%s", setPaid, accountingReported)
	}

	resFree, err := ledger.Reserve(ctx, &ReserveRequest{
		InvocationID:      "speech:turn-1:tts:1",
		Attempt:           0,
		ModelDefinitionID: "speech:local:kokoro",
		PrincipalID:       "owner",
		PrincipalClass:    "owner",
		EstimatedTTSChars: 200,
	})
	if err != nil {
		t.Fatalf("Reserve free: %v", err)
	}
	if resFree.ReservedCostMicros != 0 {
		t.Fatalf("free ReservedCostMicros = %d, want 0", resFree.ReservedCostMicros)
	}
	setFree, err := ledger.Settle(ctx, &SettleRequest{
		ReservationID: resFree.ID,
		Usage:         Usage{TTSCharacters: 200},
		UsageJSON:     json.RawMessage(`{"op":"tts","tts_chars":200}`),
	})
	if err != nil {
		t.Fatalf("Settle free: %v", err)
	}
	if setFree.CostMicros != 0 || setFree.Accounting != accountingReported {
		t.Fatalf("free settlement = %+v, want cost=0 accounting=%s", setFree, accountingReported)
	}

	_, err = ledger.Reserve(ctx, &ReserveRequest{
		InvocationID:          "speech:turn-2:stt:1",
		Attempt:               0,
		ModelDefinitionID:     "speech:groq:whisper-large-v3-turbo",
		PrincipalID:           "owner",
		PrincipalClass:        "owner",
		EstimatedAudioSeconds: 60,
	})
	if !fault.HasCode(err, ErrorCodeBudgetExceeded) {
		t.Fatalf("over-budget reserve err = %v, want %s", err, ErrorCodeBudgetExceeded)
	}

	_, err = ledger.Reserve(ctx, &ReserveRequest{
		InvocationID:          "speech:turn-3:stt:1",
		Attempt:               0,
		ModelDefinitionID:     "speech:local:kokoro",
		PrincipalID:           "trusted-user",
		PrincipalClass:        "trusted",
		EstimatedAudioSeconds: 10,
	})
	if !fault.HasCode(err, ErrorCodeBudgetExceeded) {
		t.Fatalf("principal cap reserve err = %v, want %s", err, ErrorCodeBudgetExceeded)
	}

	resTrust1, err := ledger.Reserve(ctx, &ReserveRequest{
		InvocationID:          "speech:turn-4:stt:1",
		Attempt:               0,
		ModelDefinitionID:     "speech:local:kokoro",
		PrincipalID:           "trusted-user-2",
		PrincipalClass:        "trusted",
		EstimatedAudioSeconds: 4,
	})
	if err != nil {
		t.Fatalf("Reserve trusted under cap: %v", err)
	}
	if _, err := ledger.Settle(ctx, &SettleRequest{
		ReservationID: resTrust1.ID,
		Usage:         Usage{AudioSeconds: 4},
	}); err != nil {
		t.Fatalf("Settle trusted speech: %v", err)
	}
	if _, err := ledger.Reserve(ctx, &ReserveRequest{
		InvocationID:          "speech:turn-5:stt:1",
		Attempt:               0,
		ModelDefinitionID:     "speech:local:kokoro",
		PrincipalID:           "trusted-user-2",
		PrincipalClass:        "trusted",
		EstimatedAudioSeconds: 2,
	}); !fault.HasCode(err, ErrorCodeBudgetExceeded) {
		t.Fatalf("settled speech units must persist toward principal daily cap, got err = %v", err)
	}

	resCancel, err := ledger.Reserve(ctx, &ReserveRequest{
		InvocationID:          "speech:turn-6:stt:1",
		Attempt:               0,
		ModelDefinitionID:     "speech:groq:whisper-large-v3-turbo",
		PrincipalID:           "owner",
		PrincipalClass:        "owner",
		EstimatedAudioSeconds: 30,
	})
	if err != nil {
		t.Fatalf("Reserve before release: %v", err)
	}
	if err := ledger.Release(ctx, resCancel.ID); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if _, err := ledger.Reserve(ctx, &ReserveRequest{
		InvocationID:          "speech:turn-7:stt:1",
		Attempt:               0,
		ModelDefinitionID:     "speech:groq:whisper-large-v3-turbo",
		PrincipalID:           "owner",
		PrincipalClass:        "owner",
		EstimatedAudioSeconds: 30,
	}); err != nil {
		t.Fatalf("released reservation should free budget for next call, got err = %v", err)
	}
}
