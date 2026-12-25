package selfimprove

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/usage"
)

func TestBudgetPausedWindowUsesOwnerTimezoneAndDST(t *testing.T) {
	t.Parallel()

	jakarta, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatalf("LoadLocation(Asia/Jakarta): %v", err)
	}
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatalf("LoadLocation(Europe/Berlin): %v", err)
	}

	t.Run("jakarta midnight clears budget pause", func(t *testing.T) {
		t.Parallel()
		db := sqlitetest.OpenMigrated(t, Schema())
		ctx := t.Context()
		now := time.Date(2026, 6, 15, 16, 30, 0, 0, time.UTC)
		cfg := Default()
		cfg.Enabled = true
		mod, err := New(&Deps{
			DB:       db,
			Config:   &cfg,
			Location: jakarta,
			Now:      func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if _, err := mod.store.UpdateState(ctx, func(cur *State) error {
			cur.Enabled = true
			cur.BudgetPausedWindow = usage.DayWindow(now, jakarta)
			return nil
		}); err != nil {
			t.Fatalf("UpdateState: %v", err)
		}

		res, err := mod.RunProposeCycle(ctx, "", false, OriginScheduled, "system", "scheduler")
		if err != nil || res.Outcome != CycleOutcomeBudgetPaused {
			t.Fatalf("before Jakarta midnight = (%+v, %v), want budget_paused", res, err)
		}

		now = time.Date(2026, 6, 15, 17, 0, 0, 0, time.UTC)
		if err := mod.Tick(ctx); err != nil {
			t.Fatalf("RunScheduledTick: %v", err)
		}
		st, err := mod.store.GetState(ctx)
		if err != nil {
			t.Fatalf("GetState: %v", err)
		}
		if st.BudgetPausedWindow != "" {
			t.Fatalf("BudgetPausedWindow after Jakarta midnight = %q, want empty", st.BudgetPausedWindow)
		}
	})

	t.Run("berlin DST spring-forward and fall-back rollovers", func(t *testing.T) {
		t.Parallel()
		db := sqlitetest.OpenMigrated(t, Schema())
		ctx := t.Context()
		now := time.Date(2026, 3, 29, 21, 59, 0, 0, time.UTC)
		cfg := Default()
		cfg.Enabled = true
		mod, err := New(&Deps{
			DB:       db,
			Config:   &cfg,
			Location: berlin,
			Now:      func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if _, err := mod.store.UpdateState(ctx, func(cur *State) error {
			cur.Enabled = true
			cur.BudgetPausedWindow = "2026-03-29"
			return nil
		}); err != nil {
			t.Fatalf("UpdateState: %v", err)
		}
		res, err := mod.RunProposeCycle(ctx, "", false, OriginScheduled, "system", "scheduler")
		if err != nil || res.Outcome != CycleOutcomeBudgetPaused {
			t.Fatalf("before Berlin spring-forward midnight = (%+v, %v), want budget_paused", res, err)
		}
		now = time.Date(2026, 3, 29, 22, 0, 0, 0, time.UTC)
		if err := mod.Tick(ctx); err != nil {
			t.Fatalf("RunScheduledTick spring-forward: %v", err)
		}
		st, err := mod.store.GetState(ctx)
		if err != nil || st.BudgetPausedWindow != "" {
			t.Fatalf("after Berlin spring-forward midnight = %q (%v), want empty", st.BudgetPausedWindow, err)
		}

		now = time.Date(2026, 10, 25, 22, 59, 0, 0, time.UTC)
		if _, err := mod.store.UpdateState(ctx, func(cur *State) error {
			cur.BudgetPausedWindow = "2026-10-25"
			return nil
		}); err != nil {
			t.Fatalf("UpdateState fall-back: %v", err)
		}
		res, err = mod.RunProposeCycle(ctx, "", false, OriginScheduled, "system", "scheduler")
		if err != nil || res.Outcome != CycleOutcomeBudgetPaused {
			t.Fatalf("before Berlin fall-back midnight = (%+v, %v), want budget_paused", res, err)
		}
		now = time.Date(2026, 10, 25, 23, 0, 0, 0, time.UTC)
		if err := mod.Tick(ctx); err != nil {
			t.Fatalf("RunScheduledTick fall-back: %v", err)
		}
		st, err = mod.store.GetState(ctx)
		if err != nil || st.BudgetPausedWindow != "" {
			t.Fatalf("after Berlin fall-back midnight = %q (%v), want empty", st.BudgetPausedWindow, err)
		}
	})
}
