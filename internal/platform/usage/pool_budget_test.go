package usage_test

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/usage"
)

func openUsagePoolLedger(t *testing.T, opts *usage.LedgerOptions) *usage.Ledger {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, usage.Schema())
	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:            "primary",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  1000000000,
		MicrosPerMillionOutputTokens: 1000000000,
		MaxReservationRate:           100,
		EffectiveFrom:                time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("put price: %v", err)
	}
	opts.Prices = prices
	opts.Currency = "USD"
	if opts.Now == nil {
		fixed := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
		opts.Now = func() time.Time { return fixed }
	}
	ledger, err := usage.NewLedger(db, opts)
	if err != nil {
		t.Fatalf("new ledger: %v", err)
	}
	return ledger
}

func TestProactiveBudgetPoolIsolatesChatAndEnforcesGlobalCeiling(t *testing.T) {
	t.Parallel()
	ledger := openUsagePoolLedger(t, &usage.LedgerOptions{
		DailyCapMicros:   5000,
		MonthlyCapMicros: 20000,
		Pools: &usage.PoolCaps{
			ProactiveDailyMicros:   2000,
			ProactiveMonthlyMicros: 10000,
		},
	})

	res1, err := ledger.Reserve(t.Context(), &usage.ReserveRequest{
		InvocationID:             "proactive-1",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		BudgetPool:               usage.PoolProactive,
		KnownInputTokens:         1,
		RequestedMaxOutputTokens: 1,
	})
	if err != nil {
		t.Fatalf("first proactive reserve: %v", err)
	}
	if res1.BudgetPool != usage.PoolProactive {
		t.Fatalf("budget pool = %q, want %q", res1.BudgetPool, usage.PoolProactive)
	}

	_, err = ledger.Reserve(t.Context(), &usage.ReserveRequest{
		InvocationID:             "proactive-2",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		BudgetPool:               usage.PoolProactive,
		KnownInputTokens:         1,
		RequestedMaxOutputTokens: 0,
	})
	if !fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) {
		t.Fatalf("second proactive reserve err = %v, want %q", err, usage.ErrorCodePoolBudgetExceeded)
	}

	chatRes, err := ledger.Reserve(t.Context(), &usage.ReserveRequest{
		InvocationID:             "chat-1",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		BudgetPool:               usage.PoolChat,
		KnownInputTokens:         2,
		RequestedMaxOutputTokens: 1,
	})
	if err != nil {
		t.Fatalf("chat reserve after proactive exhaustion must succeed: %v", err)
	}
	if chatRes.BudgetPool != usage.PoolChat {
		t.Fatalf("chat budget pool = %q, want %q", chatRes.BudgetPool, usage.PoolChat)
	}

	st, err := ledger.PoolStatus(t.Context(), usage.PoolProactive)
	if err != nil {
		t.Fatalf("pool status: %v", err)
	}
	if st.DayUsedMicros() != 2000 {
		t.Fatalf("proactive day used = %d, want 2000 (chat must not consume proactive pool)", st.DayUsedMicros())
	}
	if rem := st.DayRemainingMicros(); rem == nil || *rem != 0 {
		t.Fatalf("proactive day remaining = %v, want 0", rem)
	}

	_, err = ledger.Reserve(t.Context(), &usage.ReserveRequest{
		InvocationID:             "chat-global-exceed",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		KnownInputTokens:         1,
		RequestedMaxOutputTokens: 0,
	})
	if !fault.HasCode(err, usage.ErrorCodeBudgetExceeded) {
		t.Fatalf("global ceiling reserve err = %v, want %q", err, usage.ErrorCodeBudgetExceeded)
	}
}

func TestSetPoolCapOverridesConfigAtomically(t *testing.T) {
	t.Parallel()
	ledger := openUsagePoolLedger(t, &usage.LedgerOptions{
		DailyCapMicros:   10000,
		MonthlyCapMicros: 50000,
		Pools: &usage.PoolCaps{
			ProactiveDailyMicros:   1000,
			ProactiveMonthlyMicros: 5000,
		},
	})

	if err := ledger.SetPoolCap(t.Context(), usage.PoolProactive, 3000, 9000); err != nil {
		t.Fatalf("set pool cap: %v", err)
	}
	if _, err := ledger.Reserve(t.Context(), &usage.ReserveRequest{
		InvocationID:             "proactive-raised",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		BudgetPool:               usage.PoolProactive,
		KnownInputTokens:         2,
		RequestedMaxOutputTokens: 1,
	}); err != nil {
		t.Fatalf("reserve after raising cap: %v", err)
	}
	st, err := ledger.PoolStatus(t.Context(), usage.PoolProactive)
	if err != nil {
		t.Fatalf("pool status: %v", err)
	}
	if st.DailyCapMicros != 3000 || st.MonthlyCapMicros != 9000 {
		t.Fatalf("caps = (%d, %d), want (3000, 9000)", st.DailyCapMicros, st.MonthlyCapMicros)
	}
	if err := ledger.SetPoolCap(t.Context(), usage.PoolChat, 1000, 2000); !fault.HasCode(err, usage.ErrorCodeInvalidArgument) {
		t.Fatalf("set chat pool cap err = %v, want invalid_argument", err)
	}
	if _, err := ledger.Reserve(t.Context(), &usage.ReserveRequest{
		InvocationID:      "bad-pool",
		Attempt:           1,
		ModelDefinitionID: "primary",
		BudgetPool:        "unknown",
	}); !fault.HasCode(err, usage.ErrorCodeInvalidArgument) {
		t.Fatalf("bad pool reserve err = %v, want invalid_argument", err)
	}
}
