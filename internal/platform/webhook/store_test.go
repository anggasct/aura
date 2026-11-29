package webhook

import (
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func webhookFixture(now time.Time) *Execution {
	return &Execution{
		ID:         "whex_1",
		KeyID:      "primary",
		EventID:    "evt-1",
		Nonce:      "nonce-abcdefghijklmnop",
		BodyDigest: "digest-1",
		TurnID:     "turn_1",
		SessionID:  "sess_1",
		State:      StateAccepted,
		CreatedAt:  now,
		UpdatedAt:  now,
		ExpiresAt:  now.Add(24 * time.Hour),
	}
}

func mustNewSQLiteStore(t *testing.T, db *sql.DB) *SQLiteStore {
	t.Helper()
	s, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	return s
}

func TestWebhookExecutionStore_InsertAndRead(t *testing.T) {
	if _, err := NewSQLiteStore(nil); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("NewSQLiteStore(nil) = %v, want %s", err, ErrorCodeInvalidArgument)
	}
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), Schema())
	s := mustNewSQLiteStore(t, db)
	ctx := t.Context()
	now := time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)

	withoutSession := webhookFixture(now)
	withoutSession.SessionID = ""
	if code, ok := fault.CodeOf[ErrorCode](s.InsertExecution(ctx, withoutSession)); !ok || code != ErrorCodeInvalidArgument {
		t.Fatalf("insert without a session = %v (ok=%v), want %s", code, ok, ErrorCodeInvalidArgument)
	}

	want := webhookFixture(now)
	if err := s.InsertExecution(ctx, want); err != nil {
		t.Fatalf("InsertExecution: %v", err)
	}

	got, err := s.Execution(ctx, "whex_1")
	if err != nil {
		t.Fatalf("Execution: %v", err)
	}
	if got.KeyID != "primary" || got.EventID != "evt-1" || got.Nonce != "nonce-abcdefghijklmnop" ||
		got.BodyDigest != "digest-1" || got.TurnID != "turn_1" || got.SessionID != "sess_1" || got.State != StateAccepted {
		t.Errorf("identity mismatch: %+v", got)
	}
	if !got.CreatedAt.Equal(now) || !got.UpdatedAt.Equal(now) || !got.ExpiresAt.Equal(now.Add(24*time.Hour)) {
		t.Errorf("timestamp mismatch: %+v", got)
	}
	if got.ResultEventID != "" || got.ErrorCode != "" {
		t.Errorf("expected empty result fields, got %+v", got)
	}

	byNonce, found, err := s.ExecutionByNonce(ctx, "primary", "nonce-abcdefghijklmnop")
	if err != nil || !found || byNonce.ID != "whex_1" || byNonce.SessionID != "sess_1" {
		t.Errorf("ExecutionByNonce = %+v, %v, %v; want whex_1 in sess_1, true, nil", byNonce, found, err)
	}
	byEvent, found, err := s.ExecutionByEvent(ctx, "primary", "evt-1")
	if err != nil || !found || byEvent.ID != "whex_1" || byEvent.SessionID != "sess_1" {
		t.Errorf("ExecutionByEvent = %+v, %v, %v; want whex_1 in sess_1, true, nil", byEvent, found, err)
	}
	if _, found, err := s.ExecutionByNonce(ctx, "primary", "nonce-missing"); err != nil || found {
		t.Errorf("ExecutionByNonce missing = %v, %v; want false, nil", found, err)
	}
}

func TestWebhookExecutionStore_Conflicts(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), Schema())
	s := mustNewSQLiteStore(t, db)
	ctx := t.Context()
	now := time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)

	if err := s.InsertExecution(ctx, webhookFixture(now)); err != nil {
		t.Fatalf("InsertExecution: %v", err)
	}

	duplicateNonce := webhookFixture(now)
	duplicateNonce.ID = "whex_2"
	duplicateNonce.EventID = "evt-2"
	duplicateNonce.TurnID = "turn_2"
	if err := s.InsertExecution(ctx, duplicateNonce); err == nil {
		t.Fatal("expected conflict on duplicate nonce, got nil")
	} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeExecutionConflict {
		t.Fatalf("conflict code = %v (ok=%v), want %s", code, ok, ErrorCodeExecutionConflict)
	}

	duplicateEvent := webhookFixture(now)
	duplicateEvent.ID = "whex_3"
	duplicateEvent.Nonce = "nonce-other-12345678"
	duplicateEvent.TurnID = "turn_3"
	if err := s.InsertExecution(ctx, duplicateEvent); err == nil {
		t.Fatal("expected conflict on duplicate event, got nil")
	} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeExecutionConflict {
		t.Fatalf("conflict code = %v (ok=%v), want %s", code, ok, ErrorCodeExecutionConflict)
	}

	if _, err := s.Execution(ctx, "whex-missing"); err == nil {
		t.Fatal("expected not found, got nil")
	} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeExecutionNotFound {
		t.Fatalf("not-found code = %v (ok=%v), want %s", code, ok, ErrorCodeExecutionNotFound)
	}
}

func TestWebhookExecutionStore_ForwardOnlyTransitions(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), Schema())
	s := mustNewSQLiteStore(t, db)
	ctx := t.Context()
	now := time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)

	if err := s.InsertExecution(ctx, webhookFixture(now)); err != nil {
		t.Fatalf("InsertExecution: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?, ?, '{}', ?, ?)`,
		"sess_1", "webhook:primary", sqlite.FormatTime(now), sqlite.FormatTime(now)); err != nil {
		t.Fatalf("insert session fixture: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO runtime_event (id, session_id, sequence, turn_id, invocation_id, branch, author, kind, schema_version, payload_json, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"evt_r1", "sess_1", 1, "turn_1", "inv_1", "", "webhook:primary", "message.completed", 1, `{}`, sqlite.FormatTime(now)); err != nil {
		t.Fatalf("insert event fixture: %v", err)
	}

	advanced, err := s.MarkRunning(ctx, "whex_1", now.Add(time.Minute))
	if err != nil || !advanced {
		t.Fatalf("accepted→running = %v, %v; want true, nil", advanced, err)
	}
	advanced, err = s.MarkRunning(ctx, "whex_1", now.Add(2*time.Minute))
	if err != nil || advanced {
		t.Fatalf("running→running = %v, %v; want false, nil", advanced, err)
	}
	advanced, err = s.MarkTerminal(ctx, "whex_1", StateCompleted, "evt_r1", "", now.Add(3*time.Minute))
	if err != nil || !advanced {
		t.Fatalf("running→completed = %v, %v; want true, nil", advanced, err)
	}
	advanced, err = s.MarkTerminal(ctx, "whex_1", StateFailed, "", "runtime_internal", now.Add(4*time.Minute))
	if err != nil || advanced {
		t.Fatalf("completed→failed = %v, %v; want false, nil", advanced, err)
	}
	if _, err := s.MarkTerminal(ctx, "whex_1", StateRunning, "", "", now.Add(5*time.Minute)); err == nil {
		t.Fatal("expected invalid terminal state to fail, got nil")
	}

	got, err := s.Execution(ctx, "whex_1")
	if err != nil {
		t.Fatalf("Execution: %v", err)
	}
	if got.State != StateCompleted || got.ResultEventID != "evt_r1" || got.ErrorCode != "" {
		t.Errorf("terminal row = %+v; want completed/evt_r1/empty", got)
	}
	if !got.UpdatedAt.Equal(now.Add(3 * time.Minute)) {
		t.Errorf("updated_at = %v, want %v", got.UpdatedAt, now.Add(3*time.Minute))
	}

	if err := s.DeleteExecution(ctx, "whex_1"); err != nil {
		t.Fatalf("DeleteExecution: %v", err)
	}
	if _, err := s.Execution(ctx, "whex_1"); err == nil {
		t.Fatal("expected not found after delete, got nil")
	}
}

func TestWebhookExecutionStore_ListsUnfinished(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), Schema())
	s := mustNewSQLiteStore(t, db)
	ctx := t.Context()
	now := time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)
	rows := []struct {
		id, state string
		expiresAt time.Time
	}{
		{"whex_a", StateAccepted, now.Add(time.Hour)},
		{"whex_b", StateCompleted, now.Add(time.Hour)},
		{"whex_c", StateRunning, now.Add(time.Hour)},
		{"whex_d", StateFailed, now.Add(time.Hour)},
		{"whex_e", StateCancelled, now.Add(time.Hour)},
		{"whex_f", StateAccepted, now},
		{"whex_g", StateRunning, now.Add(2 * time.Hour)},
	}
	for _, row := range rows {
		execution := webhookFixture(now)
		execution.ID, execution.State, execution.ExpiresAt = row.id, row.state, row.expiresAt
		execution.EventID, execution.Nonce, execution.TurnID, execution.SessionID = "evt-"+row.id, "nonce-"+row.id, "turn-"+row.id, "sess-"+row.id
		if err := s.InsertExecution(ctx, execution); err != nil {
			t.Fatalf("InsertExecution %s: %v", row.id, err)
		}
	}
	listed := func(query *UnfinishedQuery) []string {
		t.Helper()
		executions, err := s.ListUnfinished(ctx, query)
		if err != nil {
			t.Fatalf("ListUnfinished: %v", err)
		}
		ids := make([]string, 0, len(executions))
		for _, execution := range executions {
			if execution.SessionID != "sess-"+execution.ID {
				t.Fatalf("listed execution %s has session %q", execution.ID, execution.SessionID)
			}
			ids = append(ids, execution.ID)
		}
		return ids
	}
	if got := listed(&UnfinishedQuery{Now: now, Limit: 10}); !slices.Equal(got, []string{"whex_a", "whex_c", "whex_g"}) {
		t.Fatalf("unfinished = %v, want the unexpired accepted and running rows in id order", got)
	}
	if got := listed(&UnfinishedQuery{Now: now, AfterID: "whex_a", Limit: 1}); !slices.Equal(got, []string{"whex_c"}) {
		t.Fatalf("one after whex_a = %v, want whex_c", got)
	}
	if _, err := s.ListUnfinished(ctx, &UnfinishedQuery{Now: now}); err == nil {
		t.Fatal("a list without a limit succeeded")
	} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeInvalidArgument {
		t.Fatalf("list without a limit = %v (ok=%v), want %s", code, ok, ErrorCodeInvalidArgument)
	}
}

func TestWebhookExecutionBaselineSchemaAndUnfinishedIndex(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), Schema())
	if _, err := db.ExecContext(ctx,
		`INSERT INTO webhook_execution (id, key_id, event_id, nonce, body_digest, turn_id, state, created_at, updated_at, expires_at)
		 VALUES ('whex_default_session', 'primary', 'evt-default', 'nonce-default', 'digest', 'turn-default', 'accepted', '2026-09-07T12:00:00Z', '2026-09-07T12:00:00Z', '2030-01-01T00:00:00Z')`); err != nil {
		t.Fatalf("insert default session execution: %v", err)
	}
	s := mustNewSQLiteStore(t, db)
	got, err := s.Execution(ctx, "whex_default_session")
	if err != nil || got.SessionID != "" {
		t.Fatalf("default session_id = %q, %v; want empty string", got.SessionID, err)
	}
	var index string
	if err := db.QueryRowContext(ctx,
		`SELECT name FROM sqlite_master WHERE type = 'index' AND tbl_name = 'webhook_execution' AND name = 'webhook_execution_unfinished_idx'`).Scan(&index); err != nil {
		t.Fatalf("index webhook_execution_unfinished_idx: %v", err)
	}
}

func TestWebhookExecutionStore_DeleteExpiredTerminal(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), Schema())
	s := mustNewSQLiteStore(t, db)
	now := time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)

	for _, limit := range []int{0, -1} {
		if _, err := s.DeleteExpiredTerminal(ctx, now, limit); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Fatalf("DeleteExpiredTerminal(limit=%d) = %v, want %s", limit, err, ErrorCodeInvalidArgument)
		}
	}

	rows := []struct {
		id        string
		state     string
		expiresAt time.Time
	}{
		{"whex_exp_completed_1", StateCompleted, now.Add(-3 * time.Hour)},
		{"whex_exp_failed_2", StateFailed, now.Add(-2 * time.Hour)},
		{"whex_exp_cancelled_3", StateCancelled, now.Add(-time.Hour)},
		{"whex_exp_boundary", StateCompleted, now},
		{"whex_unexp_completed", StateCompleted, now.Add(time.Second)},
		{"whex_exp_accepted", StateAccepted, now.Add(-4 * time.Hour)},
		{"whex_exp_running", StateRunning, now.Add(-4 * time.Hour)},
	}
	for _, row := range rows {
		execution := webhookFixture(now)
		execution.ID, execution.State, execution.ExpiresAt = row.id, row.state, row.expiresAt
		execution.EventID, execution.Nonce, execution.TurnID, execution.SessionID = "evt-"+row.id, "nonce-"+row.id, "turn-"+row.id, "sess-"+row.id
		if err := s.InsertExecution(ctx, execution); err != nil {
			t.Fatalf("InsertExecution %s: %v", row.id, err)
		}
	}

	deleted, err := s.DeleteExpiredTerminal(ctx, now, 2)
	if err != nil || deleted != 2 {
		t.Fatalf("first bounded batch = (%d, %v), want (2, nil)", deleted, err)
	}
	for _, id := range []string{"whex_exp_completed_1", "whex_exp_failed_2"} {
		if _, err := s.Execution(ctx, id); !fault.HasCode(err, ErrorCodeExecutionNotFound) {
			t.Fatalf("expected %s deleted in first batch, got %v", id, err)
		}
	}
	for _, id := range []string{"whex_exp_cancelled_3", "whex_exp_boundary"} {
		if _, err := s.Execution(ctx, id); err != nil {
			t.Fatalf("expected %s preserved until second batch, got %v", id, err)
		}
	}

	deleted, err = s.DeleteExpiredTerminal(ctx, now, 10)
	if err != nil || deleted != 2 {
		t.Fatalf("second bounded batch = (%d, %v), want (2, nil)", deleted, err)
	}
	for _, id := range []string{"whex_exp_cancelled_3", "whex_exp_boundary"} {
		if _, err := s.Execution(ctx, id); !fault.HasCode(err, ErrorCodeExecutionNotFound) {
			t.Fatalf("expected %s deleted in second batch, got %v", id, err)
		}
	}

	deleted, err = s.DeleteExpiredTerminal(ctx, now, 10)
	if err != nil || deleted != 0 {
		t.Fatalf("drain batch = (%d, %v), want (0, nil)", deleted, err)
	}
	for _, id := range []string{"whex_unexp_completed", "whex_exp_accepted", "whex_exp_running"} {
		if _, err := s.Execution(ctx, id); err != nil {
			t.Fatalf("expected %s preserved, got %v", id, err)
		}
	}
}

func TestWebhookExecutionStore_DeleteExpiredTerminalSubSecond(t *testing.T) {
	subDB := sqlitetest.OpenMigrated(t, turnstore.Schema(), Schema())
	subStore := mustNewSQLiteStore(t, subDB)
	ctx := t.Context()
	base := time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)

	seedSub := func(id string, expiresAt time.Time) {
		t.Helper()
		exec := webhookFixture(base)
		exec.ID, exec.State, exec.ExpiresAt = id, StateCompleted, expiresAt
		exec.EventID, exec.Nonce, exec.TurnID, exec.SessionID = "evt-"+id, "nonce-"+id, "turn-"+id, "sess-"+id
		if err := subStore.InsertExecution(ctx, exec); err != nil {
			t.Fatalf("InsertExecution %s: %v", id, err)
		}
	}

	seedSub("whex_000", base)
	seedSub("whex_100_b", base.Add(100*time.Millisecond))
	seedSub("whex_100_a", base.Add(100*time.Millisecond))
	seedSub("whex_120", base.Add(120*time.Millisecond))
	seedSub("whex_500", base.Add(500*time.Millisecond))

	if deleted, err := subStore.DeleteExpiredTerminal(ctx, base, 10); err != nil || deleted != 1 {
		t.Fatalf("at 12:00:00Z: deleted = (%d, %v), want (1, nil)", deleted, err)
	}
	if _, err := subStore.Execution(ctx, "whex_000"); !fault.HasCode(err, ErrorCodeExecutionNotFound) {
		t.Fatalf("whex_000 should be deleted at 12:00:00Z, got %v", err)
	}
	for _, id := range []string{"whex_100_a", "whex_100_b", "whex_120", "whex_500"} {
		if _, err := subStore.Execution(ctx, id); err != nil {
			t.Fatalf("%s must not be deleted at 12:00:00Z: %v", id, err)
		}
	}

	if deleted, err := subStore.DeleteExpiredTerminal(ctx, base.Add(100*time.Millisecond), 1); err != nil || deleted != 1 {
		t.Fatalf("at 12:00:00.1Z limit=1: deleted = (%d, %v), want (1, nil)", deleted, err)
	}
	if _, err := subStore.Execution(ctx, "whex_100_a"); !fault.HasCode(err, ErrorCodeExecutionNotFound) {
		t.Fatalf("whex_100_a should win id tiebreaker, got %v", err)
	}
	for _, id := range []string{"whex_100_b", "whex_120", "whex_500"} {
		if _, err := subStore.Execution(ctx, id); err != nil {
			t.Fatalf("%s must remain after limit=1 at 12:00:00.1Z: %v", id, err)
		}
	}

	if deleted, err := subStore.DeleteExpiredTerminal(ctx, base.Add(100*time.Millisecond), 10); err != nil || deleted != 1 {
		t.Fatalf("at 12:00:00.1Z drain: deleted = (%d, %v), want (1, nil)", deleted, err)
	}
	if _, err := subStore.Execution(ctx, "whex_100_b"); !fault.HasCode(err, ErrorCodeExecutionNotFound) {
		t.Fatalf("whex_100_b should be deleted at 12:00:00.1Z, got %v", err)
	}
	for _, id := range []string{"whex_120", "whex_500"} {
		if _, err := subStore.Execution(ctx, id); err != nil {
			t.Fatalf("%s must not be deleted at 12:00:00.1Z: %v", id, err)
		}
	}

	seedSub("whex_000_late", base)
	if deleted, err := subStore.DeleteExpiredTerminal(ctx, base.Add(500*time.Millisecond), 2); err != nil || deleted != 2 {
		t.Fatalf("at 12:00:00.5Z limit=2: deleted = (%d, %v), want (2, nil)", deleted, err)
	}
	for _, id := range []string{"whex_000_late", "whex_120"} {
		if _, err := subStore.Execution(ctx, id); !fault.HasCode(err, ErrorCodeExecutionNotFound) {
			t.Fatalf("%s should be deleted chronologically before whex_500, got %v", id, err)
		}
	}
	if _, err := subStore.Execution(ctx, "whex_500"); err != nil {
		t.Fatalf("whex_500 should remain after limit=2, got %v", err)
	}

	coarse := base.Add(500 * time.Millisecond).Truncate(time.Second).Format(time.RFC3339)
	exact := base.Add(500 * time.Millisecond).Format(fixedNanoTimeFormat)
	planRows, err := subDB.QueryContext(ctx,
		`EXPLAIN QUERY PLAN DELETE FROM webhook_execution WHERE id IN (
			SELECT id FROM webhook_execution
			WHERE state IN ('completed','failed','cancelled')
			  AND expires_at <= ?
			  AND `+normalizedExpiresAtExpr+` <= ?
			ORDER BY `+normalizedExpiresAtExpr+`, id LIMIT ?
		)`,
		coarse, exact, 10)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}
	defer func() { _ = planRows.Close() }()
	usedExpiryIdx := false
	for planRows.Next() {
		var id, parent, notused int
		var detail string
		if err := planRows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan query plan: %v", err)
		}
		if strings.Contains(detail, "webhook_execution_expiry_idx") {
			usedExpiryIdx = true
		}
	}
	if err := planRows.Err(); err != nil {
		t.Fatalf("query plan rows: %v", err)
	}
	if !usedExpiryIdx {
		t.Fatal("DeleteExpiredTerminal query plan did not use webhook_execution_expiry_idx")
	}
}
