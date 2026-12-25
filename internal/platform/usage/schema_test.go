package usage_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/usage"
)

func TestUsageConsolidationPoolPreservesReservationsAndEntries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "usage-v91.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	history, err := sqlite.History(usage.Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	var pre105 []sqlite.Migration
	for _, m := range history {
		if m.Version < 105 {
			pre105 = append(pre105, m)
		}
	}
	if err := sqlite.Migrate(ctx, db, pre105); err != nil {
		t.Fatalf("Migrate pre-105: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO usage_reservation (id, invocation_id, attempt, model_definition_id, window_day, window_month, reserved_cost_micros, state, expires_at, created_at, updated_at, budget_pool, scope_key)
		VALUES ('res-pre-1', 'inv-pre-1', 1, 'primary', '2026-06-15', '2026-06', 750, 'settled', '2026-06-15T13:00:00Z', '2026-06-15T12:00:00Z', '2026-06-15T12:00:00Z', 'self_improvement', 'si:1')
	`); err != nil {
		t.Fatalf("seed usage_reservation: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO usage_entry (id, reservation_id, input_tokens, output_tokens, usage_json, cost_micros, accounting, price_version, recorded_at)
		VALUES ('ent-pre-1', 'res-pre-1', 120, 40, '{}', 750, 'reported', 'v1', '2026-06-15T12:00:00Z')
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
		t.Fatalf("Migrate through 91: %v", err)
	}

	var colCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('usage_reservation')`).Scan(&colCount); err != nil || colCount != 18 {
		t.Fatalf("usage_reservation column count = %d (%v), want 18", colCount, err)
	}
	var idxCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE type = 'index' AND tbl_name = 'usage_reservation' AND name NOT LIKE 'sqlite\_%' ESCAPE '\'`).Scan(&idxCount); err != nil || idxCount != 5 {
		t.Fatalf("usage_reservation explicit index count = %d (%v), want 5", idxCount, err)
	}
	var resCount, entryCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_reservation WHERE id = 'res-pre-1' AND budget_pool = 'self_improvement' AND scope_key = 'si:1'`).Scan(&resCount); err != nil || resCount != 1 {
		t.Fatalf("usage_reservation preserved = %d (%v), want 1", resCount, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_entry WHERE id = 'ent-pre-1'`).Scan(&entryCount); err != nil || entryCount != 1 {
		t.Fatalf("usage_entry preserved = %d (%v), want 1", entryCount, err)
	}

	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:            "aux",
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
			ConsolidationDailyMicros:   5000,
			ConsolidationMonthlyMicros: 20000,
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}
	if err := ledger.SetPoolCap(ctx, usage.PoolConsolidation, 5000, 20000); err != nil {
		t.Fatalf("SetPoolCap(consolidation): %v", err)
	}

	res, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "cons-1",
		Attempt:                  1,
		ModelDefinitionID:        "aux",
		BudgetPool:               usage.PoolConsolidation,
		KnownInputTokens:         2,
		RequestedMaxOutputTokens: 2,
	})
	if err != nil {
		t.Fatalf("Reserve consolidation #1: %v", err)
	}
	if _, err := ledger.Settle(ctx, &usage.SettleRequest{
		ReservationID: res.ID,
		Usage:         usage.Usage{InputTokens: 2, OutputTokens: 2},
	}); err != nil {
		t.Fatalf("Settle consolidation #1: %v", err)
	}

	_, err = ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "cons-2",
		Attempt:                  1,
		ModelDefinitionID:        "aux",
		BudgetPool:               usage.PoolConsolidation,
		KnownInputTokens:         1,
		RequestedMaxOutputTokens: 1,
	})
	if !fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) {
		t.Fatalf("Reserve consolidation #2 err = %v, want %s", err, usage.ErrorCodePoolBudgetExceeded)
	}

	chatRes, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "chat-1",
		Attempt:                  1,
		ModelDefinitionID:        "aux",
		BudgetPool:               usage.PoolChat,
		KnownInputTokens:         1,
		RequestedMaxOutputTokens: 1,
	})
	if err != nil || chatRes.BudgetPool != usage.PoolChat {
		t.Fatalf("chat reservation must remain isolated from consolidation cap: res=%+v err=%v", chatRes, err)
	}
}
