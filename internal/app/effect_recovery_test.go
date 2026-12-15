package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/email"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestEffectRecoveryWiring(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema(), durablesqlite.Schema())
	clock := durabletest.NewManualClock(time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC))
	now := clock.Now()
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
		ID: "sess-1", OwnerID: principal.OwnerID, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{
		Turns: turnstore.NewTurnStore(db),
		Clock: clock,
	})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at)
		VALUES ('turn-live', 'turn', X'', 'running', ?, ?),
		       ('turn-done', 'turn', X'', 'succeeded', ?, ?)`,
		now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano),
		now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano),
	); err != nil {
		t.Fatalf("seed durable_run: %v", err)
	}

	seed := func(provider, op, key, turnID string) *effect.Intent {
		t.Helper()
		prep, err := journal.Prepare(t.Context(), &effect.PrepareRequest{
			SessionID:        "sess-1",
			TurnID:           turnID,
			ToolCallID:       "tc-" + key,
			IdempotencyKey:   key,
			Provider:         provider,
			Operation:        op,
			Classification:   effect.ClassificationEffectful,
			Request:          json.RawMessage(`{"k":"` + key + `"}`),
			AllocateSequence: true,
		})
		if err != nil {
			t.Fatalf("Prepare(%s): %v", key, err)
		}
		started, err := journal.Start(t.Context(), prep.ID)
		if err != nil {
			t.Fatalf("Start(%s): %v", key, err)
		}
		return started
	}

	opLive := seed("operation", "aura_cron_add", "k-op-live", "turn-live")
	opDone := seed("operation", "aura_cron_add", "k-op-done", "turn-done")
	toolLiveTurn := seed("builtin-tools", "code_execute", "k-tool-live", "turn-live")

	clock.Advance(61 * time.Second)

	report, err := journal.SweepExpired(t.Context(), effect.SweepOptions{
		ActiveCheck: activeOperationIntents(db),
	})
	if err != nil {
		t.Fatalf("SweepExpired: %v", err)
	}
	if report.Scanned != 3 || report.Claimed != 2 {
		t.Fatalf("report = %+v, want scanned=3 claimed=2", report)
	}

	if got, err := journal.Get(t.Context(), opLive.ID); err != nil || got.State != effect.StateStarted {
		t.Fatalf("running-turn operation intent = %+v, %v; want started", got, err)
	}
	if got, err := journal.Get(t.Context(), opDone.ID); err != nil || got.State != effect.StateUnknown {
		t.Fatalf("ended-turn operation intent = %+v, %v; want unknown", got, err)
	}
	if got, err := journal.Get(t.Context(), toolLiveTurn.ID); err != nil || got.State != effect.StateUnknown {
		t.Fatalf("non-operation intent on live turn = %+v, %v; want unknown", got, err)
	}

	reconcilers, err := buildEffectReconcilers(db, journal, clock)
	if err != nil {
		t.Fatalf("buildEffectReconcilers: %v", err)
	}
	if _, _, ok := reconcilers.Resolve("operation", "aura_cron_add"); !ok {
		t.Fatal("expected reconciler for operation provider")
	}
	if _, _, ok := reconcilers.Resolve("builtin-tools", email.SendToolName); !ok {
		t.Fatal("expected reconciler for builtin-tools/email_send")
	}
	if _, _, ok := reconcilers.Resolve("builtin-tools", "code_execute"); ok {
		t.Fatal("unexpected reconciler for builtin-tools/code_execute")
	}
}
