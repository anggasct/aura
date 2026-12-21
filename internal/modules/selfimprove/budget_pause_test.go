package selfimprove_test

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type countingLimitationPort struct {
	calls atomic.Int64
	items []selfimprove.LimitationRecord
}

func (p *countingLimitationPort) ListOpenRanked(_ context.Context, _ int) ([]selfimprove.LimitationRecord, error) {
	p.calls.Add(1)
	return p.items, nil
}

func (p *countingLimitationPort) Get(_ context.Context, id string) (selfimprove.LimitationRecord, bool, error) {
	for i := range p.items {
		if p.items[i].ID == id {
			return p.items[i], true, nil
		}
	}
	return selfimprove.LimitationRecord{}, false, nil
}

func (p *countingLimitationPort) LinkEvalCase(_ context.Context, _, _ string) error {
	return nil
}

type switchableModelPort struct {
	budgetExhausted atomic.Bool
	calls           atomic.Int64
}

func (p *switchableModelPort) InvokeZeroTool(_ context.Context, _ *selfimprove.ModelCallRequest) (selfimprove.ModelCallResult, error) {
	p.calls.Add(1)
	if p.budgetExhausted.Load() {
		return selfimprove.ModelCallResult{}, fault.New(selfimprove.ErrorCodeBudgetExceeded, "self_improvement pool budget exhausted")
	}
	return selfimprove.ModelCallResult{
		Text: `{"skip":true,"reason":"no action needed"}`,
	}, nil
}

type countingNotifierPort struct {
	notices atomic.Int64
}

func (p *countingNotifierPort) NotifyOwner(_ context.Context, _, _, _ string) error {
	p.notices.Add(1)
	return nil
}

func TestBudgetPausedWindowSuppressesScheduledCyclesUntilRolloverOrManualSuccess(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, selfimprove.Schema())

	current := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	now := func() time.Time { return current }

	cfg := selfimprove.Default()
	cfg.Enabled = true
	cfg.CycleInterval = configkit.Duration(time.Hour)
	cfg.CurationInterval = configkit.Duration(time.Hour)

	lims := &countingLimitationPort{
		items: []selfimprove.LimitationRecord{{
			ID:              "lim_budget_1",
			Kind:            "skill_gap",
			Status:          "open",
			Summary:         "Repeated lookup failure",
			Detail:          "Skill lookup timed out repeatedly",
			OccurrenceCount: 5,
			LastSeenAt:      current,
		}},
	}
	models := &switchableModelPort{}
	models.budgetExhausted.Store(true)
	notifier := &countingNotifierPort{}

	mod, err := selfimprove.New(&selfimprove.Deps{
		DB:          db,
		Config:      &cfg,
		Logger:      slog.New(slog.DiscardHandler),
		Now:         now,
		Limitations: lims,
		Models:      models,
		Notifier:    notifier,
	})
	if err != nil {
		t.Fatalf("selfimprove.New: %v", err)
	}

	if err := mod.Tick(ctx); err != nil {
		t.Fatalf("first Tick: %v", err)
	}
	st, err := mod.Store().GetState(ctx)
	if err != nil {
		t.Fatalf("GetState: %v", err)
	}
	if st.BudgetPausedWindow != "2026-12-21" {
		t.Fatalf("BudgetPausedWindow = %q, want 2026-12-21", st.BudgetPausedWindow)
	}
	if notifier.notices.Load() != 1 {
		t.Fatalf("owner notices = %d, want 1", notifier.notices.Load())
	}
	callsAfterFirst := models.calls.Load()
	limCallsAfterFirst := lims.calls.Load()
	logsAfterFirst, err := mod.Store().ListCycleLogs(ctx, 50)
	if err != nil {
		t.Fatalf("ListCycleLogs: %v", err)
	}

	for i := range 10 {
		current = current.Add(5 * time.Minute)
		if err := mod.Tick(ctx); err != nil {
			t.Fatalf("repeated Tick %d: %v", i, err)
		}
	}
	if models.calls.Load() != callsAfterFirst {
		t.Fatalf("model calls during same-day budget pause = %d, want %d", models.calls.Load(), callsAfterFirst)
	}
	if lims.calls.Load() != limCallsAfterFirst {
		t.Fatalf("limitation calls during same-day budget pause = %d, want %d", lims.calls.Load(), limCallsAfterFirst)
	}
	logsDuringPause, err := mod.Store().ListCycleLogs(ctx, 50)
	if err != nil {
		t.Fatalf("ListCycleLogs during pause: %v", err)
	}
	if len(logsDuringPause) != len(logsAfterFirst) {
		t.Fatalf("cycle logs grew during budget pause: got %d, want %d", len(logsDuringPause), len(logsAfterFirst))
	}

	proposeRes, err := mod.RunProposeCycle(ctx, "", false, selfimprove.OriginScheduled, "system", "scheduler")
	if err != nil || proposeRes.Outcome != selfimprove.CycleOutcomeBudgetPaused {
		t.Fatalf("scheduled propose during pause = (%+v, %v), want budget_paused", proposeRes, err)
	}
	curateRes, err := mod.RunCurationCycle(ctx, selfimprove.OriginScheduled, "system", "scheduler")
	if err != nil || curateRes.Outcome != selfimprove.CycleOutcomeBudgetPaused {
		t.Fatalf("scheduled curate during pause = (%+v, %v), want budget_paused", curateRes, err)
	}
	if models.calls.Load() != callsAfterFirst {
		t.Fatalf("direct scheduled calls invoked model during pause: got %d, want %d", models.calls.Load(), callsAfterFirst)
	}

	current = time.Date(2026, 12, 22, 0, 5, 0, 0, time.UTC)
	models.budgetExhausted.Store(false)
	if err := mod.Tick(ctx); err != nil {
		t.Fatalf("rollover Tick: %v", err)
	}
	stAfterRollover, err := mod.Store().GetState(ctx)
	if err != nil {
		t.Fatalf("GetState after rollover: %v", err)
	}
	if stAfterRollover.BudgetPausedWindow != "" {
		t.Fatalf("BudgetPausedWindow after UTC day rollover = %q, want empty", stAfterRollover.BudgetPausedWindow)
	}
	if models.calls.Load() <= callsAfterFirst {
		t.Fatalf("expected model invocation after UTC day rollover, calls = %d", models.calls.Load())
	}

	if _, err := mod.Store().UpdateState(ctx, func(cur *selfimprove.State) error {
		cur.BudgetPausedWindow = "2026-12-22"
		return nil
	}); err != nil {
		t.Fatalf("seed BudgetPausedWindow: %v", err)
	}
	manualRes, err := mod.RunProposeCycle(ctx, "", false, selfimprove.OriginOwner, "owner", "app")
	if err != nil || manualRes == nil {
		t.Fatalf("manual RunProposeCycle = (%+v, %v)", manualRes, err)
	}
	stAfterManual, err := mod.Store().GetState(ctx)
	if err != nil {
		t.Fatalf("GetState after manual run: %v", err)
	}
	if stAfterManual.BudgetPausedWindow != "" {
		t.Fatalf("BudgetPausedWindow after manual run success = %q, want empty", stAfterManual.BudgetPausedWindow)
	}
}
