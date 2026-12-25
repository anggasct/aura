package usage_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/usage"
)

func TestUsageReviewerPoolMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "usage-v85.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	history, err := sqlite.History(usage.Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	var pre89 []sqlite.Migration
	for _, m := range history {
		if m.Version < 89 {
			pre89 = append(pre89, m)
		}
	}
	if err := sqlite.Migrate(ctx, db, pre89); err != nil {
		t.Fatalf("Migrate pre-89: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO usage_reservation (id, invocation_id, attempt, model_definition_id, window_day, window_month, reserved_cost_micros, state, expires_at, created_at, updated_at, budget_pool, scope_key)
		VALUES ('res-live-1', 'inv-live-1', 1, 'primary', '2026-06-15', '2026-06', 500, 'settled', '2026-06-15T13:00:00Z', '2026-06-15T12:00:00Z', '2026-06-15T12:00:00Z', 'chat', '')
	`); err != nil {
		t.Fatalf("seed usage_reservation: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO usage_entry (id, reservation_id, input_tokens, output_tokens, usage_json, cost_micros, accounting, price_version, recorded_at)
		VALUES ('ent-live-1', 'res-live-1', 100, 50, '{}', 500, 'reported', 'v1', '2026-06-15T12:00:00Z')
	`); err != nil {
		t.Fatalf("seed usage_entry: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO usage_pool_cap (pool, daily_cap_micros, monthly_cap_micros, updated_at)
		VALUES ('self_improvement', 100000, 1000000, '2026-06-15T12:00:00Z')
	`); err != nil {
		t.Fatalf("seed usage_pool_cap: %v", err)
	}

	if err := sqlite.Migrate(ctx, db, history); err != nil {
		t.Fatalf("Migrate through 85: %v", err)
	}

	var entryCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_entry WHERE id = 'ent-live-1'`).Scan(&entryCount); err != nil || entryCount != 1 {
		t.Fatalf("usage_entry preserved = %d (%v), want 1", entryCount, err)
	}
	var capCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_pool_cap WHERE pool = 'self_improvement'`).Scan(&capCount); err != nil || capCount != 1 {
		t.Fatalf("usage_pool_cap preserved = %d (%v), want 1", capCount, err)
	}

	if _, err := db.ExecContext(ctx, `
		INSERT INTO usage_reservation (id, invocation_id, attempt, model_definition_id, window_day, window_month, reserved_cost_micros, state, expires_at, created_at, updated_at, budget_pool, scope_key)
		VALUES ('res-bad', 'inv-bad', 1, 'primary', '2026-06-15', '2026-06', 10, 'active', '2026-06-15T13:00:00Z', '2026-06-15T12:00:00Z', '2026-06-15T12:00:00Z', 'unknown_pool', '')
	`); err == nil {
		t.Fatalf("expected CHECK constraint failure for unknown budget_pool")
	}

	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:            "primary",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  1000000000,
		MicrosPerMillionOutputTokens: 1000000000,
		MaxReservationRate:           100,
		EffectiveFrom:                time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("Put price: %v", err)
	}
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices:   prices,
		Currency: "USD",
		Pools: &usage.PoolCaps{
			ReviewerDailyMicros:   10000,
			ReviewerMonthlyMicros: 50000,
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}
	if err := ledger.SetPoolCap(ctx, usage.PoolReviewer, 10000, 50000); err != nil {
		t.Fatalf("SetPoolCap(reviewer): %v", err)
	}
	res, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "rv-1",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		BudgetPool:               usage.PoolReviewer,
		KnownInputTokens:         5,
		RequestedMaxOutputTokens: 2,
	})
	if err != nil {
		t.Fatalf("Reserve reviewer #1: %v", err)
	}
	if _, err := ledger.Settle(ctx, &usage.SettleRequest{
		ReservationID: res.ID,
		Usage:         usage.Usage{InputTokens: 5, OutputTokens: 2},
	}); err != nil {
		t.Fatalf("Settle reviewer #1: %v", err)
	}
	if _, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "rv-2",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		BudgetPool:               usage.PoolReviewer,
		KnownInputTokens:         5,
		RequestedMaxOutputTokens: 2,
	}); !fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) {
		t.Fatalf("Reserve reviewer #2 err = %v, want ErrorCodePoolBudgetExceeded", err)
	}
	if _, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "chat-1",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		BudgetPool:               usage.PoolChat,
		KnownInputTokens:         5,
		RequestedMaxOutputTokens: 2,
	}); err != nil {
		t.Fatalf("Reserve chat after reviewer cap exhausted: %v", err)
	}

	usageDefaults := usage.Default()
	configuredLedger, err := usage.NewTurnLedger(&usageDefaults, nil, db, prices, nil, usage.WithReviewerPoolCaps(12345, 67890))
	if err != nil {
		t.Fatalf("NewTurnLedger with reviewer caps: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM usage_pool_cap WHERE pool = 'reviewer'`); err != nil {
		t.Fatalf("clear pool cap override: %v", err)
	}
	pst, err := configuredLedger.PoolStatus(ctx, usage.PoolReviewer)
	if err != nil {
		t.Fatalf("PoolStatus(reviewer): %v", err)
	}
	if pst.DailyCapMicros != 12345 || pst.MonthlyCapMicros != 67890 {
		t.Fatalf("configured reviewer pool caps = (%d, %d), want (12345, 67890)", pst.DailyCapMicros, pst.MonthlyCapMicros)
	}
}
