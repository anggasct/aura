package staff

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func testChildRunSchema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "child_stub",
		Steps: []sqlite.Step{{
			Version: 65,
			SQL:     `CREATE TABLE child_run (id TEXT PRIMARY KEY);`,
		}},
	}
}

func openStaffTestDB(t *testing.T) *sql.DB {
	t.Helper()
	return sqlitetest.OpenMigrated(t, turnstore.Schema(), testChildRunSchema(), Schema())
}

func seedStaffTestSession(ctx context.Context, t *testing.T, db *sql.DB, sessionID string) {
	t.Helper()
	now := sqlite.FormatTime(time.Now().UTC())
	if _, err := db.ExecContext(ctx,
		`INSERT OR IGNORE INTO session (id, owner_id, agent_id, created_at, updated_at) VALUES (?, 'local-owner', 'main', ?, ?)`,
		sessionID, now, now,
	); err != nil {
		t.Fatalf("seed session %s: %v", sessionID, err)
	}
}

func seedStaffTestSessionAndChild(ctx context.Context, t *testing.T, db *sql.DB, parentSess, childSess, childID string) {
	t.Helper()
	now := sqlite.FormatTime(time.Now().UTC())
	for _, s := range []string{parentSess, childSess} {
		if _, err := db.ExecContext(ctx,
			`INSERT OR IGNORE INTO session (id, owner_id, agent_id, created_at, updated_at) VALUES (?, 'local-owner', 'main', ?, ?)`,
			s, now, now,
		); err != nil {
			t.Fatalf("seed session %s: %v", s, err)
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO child_run(id) VALUES (?)`, childID); err != nil {
		t.Fatalf("seed child_run %s: %v", childID, err)
	}
}

func TestSQLiteStoreClarificationLifecycle(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openStaffTestDB(t)
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	seedStaffTestSessionAndChild(ctx, t, db, "sess-parent", "child:c1", "c1")
	seedStaffTestSessionAndChild(ctx, t, db, "sess-parent", "child:c2", "c2")

	base := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	rec1 := &ClarificationRecord{
		TokenID:           "sc_tok1",
		ClarificationID:   "run-1:sig-1",
		RunKey:            "run-1",
		SignalName:        "sig-1",
		ChildID:           "c1",
		ChildSessionID:    "child:c1",
		SpecialistAgentID: "researcher",
		ParentSessionID:   "sess-parent",
		ParentTurnID:      "turn-1",
		ParentAgentID:     "main",
		ParentOrigin:      "terminal",
		Question:          "Which quarter should I analyze?",
		ContextSummary:    "Found Q1 and Q2 reports.",
		State:             ClarificationStatePending,
		CreatedAt:         base,
		ExpiresAt:         base.Add(10 * time.Minute),
	}
	if err := store.Open(ctx, rec1); err != nil {
		t.Fatalf("Open rec1: %v", err)
	}

	dupChild := *rec1
	dupChild.TokenID = "sc_tok1_dup"
	dupChild.ClarificationID = "run-1:sig-2"
	if err := store.Open(ctx, &dupChild); !fault.HasCode(err, ErrorCodeConflict) {
		t.Fatalf("expected conflict on second pending clarification for same child, got %v", err)
	}

	got, found, err := store.GetByClarificationID(ctx, "run-1:sig-1")
	if err != nil || !found || got.TokenID != "sc_tok1" {
		t.Fatalf("GetByClarificationID = (%+v, %v, %v)", got, found, err)
	}

	count, err := store.CountForChild(ctx, "c1")
	if err != nil || count != 1 {
		t.Fatalf("CountForChild = (%d, %v), want 1", count, err)
	}

	claimed, err := store.ClaimPendingWakeups(ctx, base.Add(time.Second), time.Minute, 5, 10)
	if err != nil || len(claimed) != 1 || claimed[0].WakeupAttempts != 1 {
		t.Fatalf("ClaimPendingWakeups = (%+v, %v)", claimed, err)
	}
	claimedAgain, err := store.ClaimPendingWakeups(ctx, base.Add(10*time.Second), time.Minute, 5, 10)
	if err != nil || len(claimedAgain) != 0 {
		t.Fatalf("expected leased wakeup not re-claimed within lease, got (%+v, %v)", claimedAgain, err)
	}

	if err := store.MarkWakeupDeliveredIfPending(ctx, "sc_tok1", base.Add(2*time.Second)); err != nil {
		t.Fatalf("MarkWakeupDeliveredIfPending: %v", err)
	}
	claimedAfterDelivery, err := store.ClaimPendingWakeups(ctx, base.Add(2*time.Minute), time.Minute, 5, 10)
	if err != nil || len(claimedAfterDelivery) != 0 {
		t.Fatalf("expected delivered wakeup never claimed again, got (%+v, %v)", claimedAfterDelivery, err)
	}

	answered, err := store.MarkAnswered(ctx, "sc_tok1", "Use Q2 numbers.", "main", base.Add(3*time.Second))
	if err != nil || answered.State != ClarificationStateAnswered || answered.Answer != "Use Q2 numbers." {
		t.Fatalf("MarkAnswered = (%+v, %v)", answered, err)
	}
	if _, err := store.MarkAnswered(ctx, "sc_tok1", "Second answer", "main", base.Add(4*time.Second)); !fault.HasCode(err, ErrorCodeConflict) {
		t.Fatalf("expected conflict on double answer, got %v", err)
	}

	rec2 := &ClarificationRecord{
		TokenID:           "sc_tok2",
		ClarificationID:   "run-2:sig-1",
		RunKey:            "run-2",
		SignalName:        "sig-1",
		ChildID:           "c2",
		ChildSessionID:    "child:c2",
		SpecialistAgentID: "coder",
		ParentSessionID:   "sess-parent",
		ParentTurnID:      "turn-2",
		ParentAgentID:     "main",
		Question:          "Should I refactor module A?",
		State:             ClarificationStatePending,
		CreatedAt:         base,
		ExpiresAt:         base.Add(5 * time.Minute),
	}
	if err := store.Open(ctx, rec2); err != nil {
		t.Fatalf("Open rec2: %v", err)
	}
	expired, err := store.ExpireOverdue(ctx, base.Add(6*time.Minute), 10)
	if err != nil || len(expired) != 1 || expired[0].TokenID != "sc_tok2" || expired[0].State != ClarificationStateExpired {
		t.Fatalf("ExpireOverdue = (%+v, %v)", expired, err)
	}

	pruned, err := store.Prune(ctx, base.Add(7*time.Minute), 10)
	if err != nil || pruned != 2 {
		t.Fatalf("Prune = (%d, %v), want 2", pruned, err)
	}
}

func TestSQLiteStoreCancelByParentTurn(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openStaffTestDB(t)
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	seedStaffTestSessionAndChild(ctx, t, db, "sess-parent", "child:c1", "c1")
	seedStaffTestSessionAndChild(ctx, t, db, "sess-parent", "child:c2", "c2")

	base := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		tok, cid, turnID string
	}{
		{"sc_turn1", "c1", "turn-A"},
		{"sc_turn2", "c2", "turn-B"},
	} {
		if err := store.Open(ctx, &ClarificationRecord{
			TokenID:           tc.tok,
			ClarificationID:   "run:" + tc.tok,
			RunKey:            "run:" + tc.cid,
			SignalName:        "sig",
			ChildID:           tc.cid,
			ChildSessionID:    "child:" + tc.cid,
			SpecialistAgentID: "researcher",
			ParentSessionID:   "sess-parent",
			ParentTurnID:      tc.turnID,
			ParentAgentID:     "main",
			Question:          "Clarify?",
			CreatedAt:         base,
			ExpiresAt:         base.Add(10 * time.Minute),
		}); err != nil {
			t.Fatalf("Open %s: %v", tc.tok, err)
		}
	}

	cancelled, err := store.CancelByParentTurn(ctx, "sess-parent", "turn-A", base.Add(time.Minute))
	if err != nil || len(cancelled) != 1 || cancelled[0].TokenID != "sc_turn1" {
		t.Fatalf("CancelByParentTurn = (%+v, %v)", cancelled, err)
	}
	r1, _, _ := store.GetByToken(ctx, "sc_turn1")
	r2, _, _ := store.GetByToken(ctx, "sc_turn2")
	if r1.State != ClarificationStateCancelled {
		t.Fatalf("turn-A clarification state = %q, want cancelled", r1.State)
	}
	if r2.State != ClarificationStatePending {
		t.Fatalf("turn-B clarification state = %q, want pending", r2.State)
	}
}
