package usage_test

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/usage"
)

func TestSelfImprovementPoolMigrationPreservesUsageEntryAndIsolatesBudget(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "usage-v72.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	history, err := sqlite.History(usage.Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	var pre72 []sqlite.Migration
	for _, m := range history {
		if m.Version < 72 {
			pre72 = append(pre72, m)
		}
	}
	if err := sqlite.Migrate(ctx, db, pre72); err != nil {
		t.Fatalf("Migrate pre-72: %v", err)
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
		VALUES ('proactive', 100000, 1000000, '2026-06-15T12:00:00Z')
	`); err != nil {
		t.Fatalf("seed usage_pool_cap: %v", err)
	}

	if err := sqlite.Migrate(ctx, db, history); err != nil {
		t.Fatalf("Migrate through 72: %v", err)
	}
	var entryCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_entry WHERE id = 'ent-live-1'`).Scan(&entryCount); err != nil || entryCount != 1 {
		t.Fatalf("usage_entry preserved = %d (%v), want 1", entryCount, err)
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
			ProactiveDailyMicros:         100000,
			ProactiveMonthlyMicros:       1000000,
			SelfImprovementDailyMicros:   10000,
			SelfImprovementMonthlyMicros: 50000,
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}
	if err := ledger.SetPoolCap(ctx, usage.PoolSelfImprovement, 10000, 50000); err != nil {
		t.Fatalf("SetPoolCap(self_improvement): %v", err)
	}
	if err := ledger.SetScopeCap(ctx, "self_improve:prop-1", 8000); err != nil {
		t.Fatalf("SetScopeCap: %v", err)
	}

	res, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "si-1",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		BudgetPool:               usage.PoolSelfImprovement,
		ScopeKey:                 "self_improve:prop-1",
		KnownInputTokens:         5,
		RequestedMaxOutputTokens: 2,
	})
	if err != nil {
		t.Fatalf("Reserve self_improvement #1: %v", err)
	}
	if _, err := ledger.Settle(ctx, &usage.SettleRequest{
		ReservationID: res.ID,
		Usage:         usage.Usage{InputTokens: 5, OutputTokens: 2},
	}); err != nil {
		t.Fatalf("Settle self_improvement #1: %v", err)
	}

	if _, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "si-2",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		BudgetPool:               usage.PoolSelfImprovement,
		ScopeKey:                 "self_improve:prop-1",
		KnownInputTokens:         2,
		RequestedMaxOutputTokens: 1,
	}); !fault.HasCode(err, usage.ErrorCodeScopeBudgetExceeded) {
		t.Fatalf("scope cap err = %v, want %s", err, usage.ErrorCodeScopeBudgetExceeded)
	}

	if _, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "si-3",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		BudgetPool:               usage.PoolSelfImprovement,
		KnownInputTokens:         5,
		RequestedMaxOutputTokens: 1,
	}); !fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) {
		t.Fatalf("pool cap err = %v, want %s", err, usage.ErrorCodePoolBudgetExceeded)
	}

	chatRes, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "chat-1",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		BudgetPool:               usage.PoolChat,
		KnownInputTokens:         5,
		RequestedMaxOutputTokens: 5,
	})
	if err != nil || chatRes == nil {
		t.Fatalf("chat reservation must remain isolated from self_improvement cap: %v", err)
	}
	proRes, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "pro-1",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		BudgetPool:               usage.PoolProactive,
		KnownInputTokens:         5,
		RequestedMaxOutputTokens: 5,
	})
	if err != nil || proRes == nil {
		t.Fatalf("proactive reservation must remain isolated from self_improvement cap: %v", err)
	}

	ops, err := usage.NewOperations(&usage.OperationDeps{Ledger: ledger, Prices: prices})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	var statusBinding operation.Binding
	for _, b := range ops.Bindings() {
		if b.ID == "usage.status" {
			statusBinding = b
			break
		}
	}
	result, err := statusBinding.Handle(ctx, &operation.Call{Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("usage.status: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(result.Data, &payload); err != nil {
		t.Fatalf("unmarshal usage.status: %v", err)
	}
	pools, ok := payload["pools"].(map[string]any)
	if !ok {
		t.Fatalf("usage.status missing pools map: %+v", payload)
	}
	if _, ok := pools[usage.PoolProactive]; !ok {
		t.Fatalf("usage.status missing proactive pool: %+v", pools)
	}
	siPool, ok := pools[usage.PoolSelfImprovement].(map[string]any)
	if !ok {
		t.Fatalf("usage.status missing self_improvement pool: %+v", pools)
	}
	rawCap, ok := siPool["daily_cap_micros"].(float64)
	if !ok || int64(rawCap) != 10000 {
		t.Fatalf("self_improvement daily_cap_micros = %v (%v), want 10000", rawCap, ok)
	}
	_ = sqlitetest.OpenMigrated(t, usage.Schema())
}
