package turnstore

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
)

func openForkTestDB(t *testing.T) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fork.db")
	sqlitetest.Seed(t, path, Schema())
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func seedSessionAndEvents(t *testing.T, db *sql.DB, sessionID, ownerID, agentID string, kinds []string) []turn.Event {
	t.Helper()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	svc := NewSessionService(db)
	if err := svc.Create(t.Context(), &turn.Session{
		ID: sessionID, OwnerID: ownerID, AgentID: agentID, Metadata: json.RawMessage(`{"secret_ref":"env://X"}`),
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Create(%s): %v", sessionID, err)
	}
	evStore := NewEventStore(db)
	var events []turn.Event
	for i, kind := range kinds {
		seq := uint64(i + 1)
		ev := turn.Event{
			ID:            fmt.Sprintf("%s-ev-%d", sessionID, seq),
			SessionID:     sessionID,
			Sequence:      seq,
			TurnID:        fmt.Sprintf("turn-%d", seq),
			InvocationID:  fmt.Sprintf("inv-%d", seq),
			Author:        "user",
			Kind:          kind,
			SchemaVersion: 1,
			Payload:       json.RawMessage(fmt.Sprintf(`{"n":%d,"kind":%q}`, seq, kind)),
			CreatedAt:     now.Add(time.Duration(i) * time.Second),
		}
		if err := evStore.Append(t.Context(), &ev); err != nil {
			t.Fatalf("Append(%s, %d): %v", sessionID, seq, err)
		}
		events = append(events, ev)
	}
	return events
}

func TestForkSessionAtomicIdempotencyAndBoundaries(t *testing.T) {
	db := openForkTestDB(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	svc := NewSessionService(db)

	if err := svc.Create(t.Context(), &turn.Session{
		ID: "fork:forged", OwnerID: "owner-1", AgentID: "main", CreatedAt: now, UpdatedAt: now,
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("Create(fork:*) = %v, want %s", err, ErrorCodeInvalidArgument)
	}

	for _, runID := range []string{"wf-123", "cron:job-1", "child/ch-1", "child:ch-2"} {
		if _, err := db.ExecContext(t.Context(),
			`INSERT INTO session (id, owner_id, agent_id, metadata_json, created_at, updated_at) VALUES (?, 'owner-1', 'main', '{}', ?, ?)`,
			runID, sqlite.FormatTime(now), sqlite.FormatTime(now),
		); err != nil {
			t.Fatalf("insert run session %s: %v", runID, err)
		}
		if _, err := ForkSession(t.Context(), db, &ForkRequest{
			SourceSessionID: runID, SourceSequence: 1, CallerOwnerID: "owner-1",
		}); !fault.HasCode(err, ErrorCodeEventBoundaryInvalid) {
			t.Fatalf("ForkSession(%s) = %v, want %s", runID, err, ErrorCodeEventBoundaryInvalid)
		}
	}

	sourceEvents := seedSessionAndEvents(t, db, "sess-root", "owner-1", "reviewer", []string{"turn.message", "turn.message", "turn.message"})

	if _, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: "missing", SourceSequence: 1, CallerOwnerID: "owner-1",
	}); !fault.HasCode(err, ErrorCodeSessionNotFound) {
		t.Fatalf("missing source = %v, want %s", err, ErrorCodeSessionNotFound)
	}
	if _, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: "sess-root", SourceSequence: 1, CallerOwnerID: "owner-2",
	}); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("wrong owner = %v, want %s", err, ErrorCodePolicyDenied)
	}
	if _, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: "sess-root", SourceSequence: 0, CallerOwnerID: "owner-1",
	}); !fault.HasCode(err, ErrorCodeEventBoundaryInvalid) {
		t.Fatalf("seq 0 = %v, want %s", err, ErrorCodeEventBoundaryInvalid)
	}
	if _, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: "sess-root", SourceSequence: 99, CallerOwnerID: "owner-1",
	}); !fault.HasCode(err, ErrorCodeEventBoundaryInvalid) {
		t.Fatalf("missing seq = %v, want %s", err, ErrorCodeEventBoundaryInvalid)
	}
	if _, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: "sess-root", SourceSequence: 3, CallerOwnerID: "owner-1", MaxEvents: 2,
	}); !fault.HasCode(err, ErrorCodeReplayTooLarge) {
		t.Fatalf("exceeds max_events = %v, want %s", err, ErrorCodeReplayTooLarge)
	}
	if _, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: "sess-root", SourceSequence: 2, CallerOwnerID: "owner-1", ExpectedDigest: "sha256:0000",
	}); !fault.HasCode(err, ErrorCodeReplaySourceChanged) {
		t.Fatalf("digest mismatch = %v, want %s", err, ErrorCodeReplaySourceChanged)
	}

	wantDigest, err := ComputeEventRangeDigest(sourceEvents[:2])
	if err != nil {
		t.Fatalf("ComputeEventRangeDigest: %v", err)
	}

	const workers = 8
	results := make([]*ForkResult, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = ForkSession(t.Context(), db, &ForkRequest{
				SourceSessionID: "sess-root",
				SourceSequence:  2,
				CallerOwnerID:   "owner-1",
				ExpectedDigest:  wantDigest,
				IdempotencyKey:  "idem-fork-1",
				Now:             now,
			})
		}(i)
	}
	wg.Wait()
	var first *ForkResult
	for i := range workers {
		if errs[i] != nil {
			t.Fatalf("concurrent worker %d err = %v", i, errs[i])
		}
		if first == nil {
			first = results[i]
		} else if results[i].ForkID != first.ForkID || results[i].ChildSessionID != first.ChildSessionID {
			t.Fatalf("worker %d got %+v, want %+v", i, results[i], first)
		}
	}

	var forkSessionCount int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM session WHERE id GLOB 'fork:*'`).Scan(&forkSessionCount); err != nil {
		t.Fatalf("count fork sessions: %v", err)
	}
	if forkSessionCount != 1 {
		t.Fatalf("fork session rows after concurrent race = %d, want 1", forkSessionCount)
	}

	childSess, err := svc.Get(t.Context(), first.ChildSessionID)
	if err != nil {
		t.Fatalf("Get(child): %v", err)
	}
	if childSess.OwnerID != "owner-1" || childSess.AgentID != "reviewer" || string(childSess.Metadata) != "{}" {
		t.Fatalf("childSess = %+v", childSess)
	}
	srcAfter, err := svc.ListEvents(t.Context(), "sess-root", 0, 100)
	if err != nil || len(srcAfter) != 3 {
		t.Fatalf("source session mutated: len=%d err=%v", len(srcAfter), err)
	}

	laterMark, err := turn.EncodeTaintMark(turn.TaintMark{
		Source: turn.TaintSourceOtherPrincipal, Principal: "guest-later", AtSequence: 4,
	})
	if err != nil {
		t.Fatalf("EncodeTaintMark: %v", err)
	}
	if _, err := NewEventStore(db).AppendSequenced(t.Context(), first.ChildSessionID, &turn.Event{
		ID: "ev-later-taint", SessionID: first.ChildSessionID, TurnID: "turn-later", InvocationID: "inv-later",
		Author: "system", Kind: turn.EventKindSessionTainted, SchemaVersion: 1, Payload: laterMark, CreatedAt: now.Add(time.Second),
	}); err != nil {
		t.Fatalf("append later taint: %v", err)
	}
	retryAfterLaterTaint, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: "sess-root", SourceSequence: 2, CallerOwnerID: "owner-1",
		ExpectedDigest: wantDigest, IdempotencyKey: "idem-fork-1", Now: now,
	})
	if err != nil {
		t.Fatalf("idempotent retry after later taint: %v", err)
	}
	if retryAfterLaterTaint.Tainted {
		t.Fatalf("idempotent retry flipped Tainted=true from later child turn")
	}

	if _, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: "sess-root", SourceSequence: 3, CallerOwnerID: "owner-1", IdempotencyKey: "idem-fork-1",
	}); !fault.HasCode(err, ErrorCodeReplaySourceChanged) {
		t.Fatalf("same-owner idempotency conflict = %v, want %s", err, ErrorCodeReplaySourceChanged)
	}
	if _, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: "sess-root", SourceSequence: 2, CallerOwnerID: "owner-2", IdempotencyKey: "idem-fork-1",
	}); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("cross-owner idempotency collision = %v, want %s", err, ErrorCodePolicyDenied)
	}
}

func TestLineageListEventsAndLatestByKind(t *testing.T) {
	db := openForkTestDB(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	svc := NewSessionService(db)
	evStore := NewEventStore(db)
	kindReader := NewEventKindReader(db)

	seedSessionAndEvents(t, db, "root", "owner-1", "main", []string{
		"turn.message",
		ContextSummaryEventKind,
		turn.EventKindSkillActivated,
		"turn.message",
	})
	if err := evStore.Append(t.Context(), &turn.Event{
		ID: "root-post-summary", SessionID: "root", Sequence: 5, TurnID: "t5", InvocationID: "i5",
		Author: "system", Kind: ContextSummaryEventKind, SchemaVersion: 1, Payload: json.RawMessage(`{"post":true}`), CreatedAt: now.Add(5 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	f1, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: "root", SourceSequence: 4, CallerOwnerID: "owner-1", Now: now.Add(6 * time.Second),
	})
	if err != nil {
		t.Fatalf("ForkSession 1: %v", err)
	}
	seq, err := evStore.AppendSequenced(t.Context(), f1.ChildSessionID, &turn.Event{
		ID: "c1-ev", SessionID: f1.ChildSessionID, TurnID: "t6", InvocationID: "i6", Author: "user", Kind: "turn.message",
		SchemaVersion: 1, Payload: json.RawMessage(`{"child":1}`), CreatedAt: now.Add(7 * time.Second),
	})
	if err != nil || seq != 6 {
		t.Fatalf("AppendSequenced(child1) = %d, %v; want 6", seq, err)
	}

	f2, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: f1.ChildSessionID, SourceSequence: 6, CallerOwnerID: "owner-1", Now: now.Add(8 * time.Second),
	})
	if err != nil {
		t.Fatalf("ForkSession 2: %v", err)
	}

	all, err := svc.ListEvents(t.Context(), f2.ChildSessionID, 0, 100)
	if err != nil {
		t.Fatalf("ListEvents(grandchild): %v", err)
	}
	if len(all) != 7 {
		t.Fatalf("grandchild events len = %d, want 7", len(all))
	}
	for i := 1; i < len(all); i++ {
		if all[i].Sequence <= all[i-1].Sequence {
			t.Fatalf("non-monotonic sequences: %d <= %d", all[i].Sequence, all[i-1].Sequence)
		}
	}

	paged, err := svc.ListEvents(t.Context(), f2.ChildSessionID, 5, 2)
	if err != nil || len(paged) != 2 || paged[0].Sequence != 6 || paged[1].Sequence != 7 {
		t.Fatalf("paged = %+v, err = %v", paged, err)
	}

	summaries, err := kindReader.LatestByKind(t.Context(), f2.ChildSessionID, ContextSummaryEventKind, 10)
	if err != nil {
		t.Fatalf("LatestByKind(summary): %v", err)
	}
	if len(summaries) != 1 || summaries[0].Sequence != 2 {
		t.Fatalf("summaries = %+v, want only pre-fork summary at seq 2", summaries)
	}

	skills, err := kindReader.LatestByKind(t.Context(), f2.ChildSessionID, turn.EventKindSkillActivated, 10)
	if err != nil {
		t.Fatalf("LatestByKind(skill): %v", err)
	}
	if len(skills) != 0 {
		t.Fatalf("skills = %+v, want strictly child-local empty slice", skills)
	}

	if _, err := db.ExecContext(t.Context(), `UPDATE runtime_event SET payload_json = '{"tampered":true}' WHERE session_id = 'root' AND sequence = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ListEvents(t.Context(), f2.ChildSessionID, 5, 2); !fault.HasCode(err, ErrorCodeReplaySourceChanged) {
		t.Fatalf("paged ListEvents after ancestor tamper = %v, want %s", err, ErrorCodeReplaySourceChanged)
	}
	if _, err := kindReader.LatestByKind(t.Context(), f2.ChildSessionID, ContextSummaryEventKind, 5); !fault.HasCode(err, ErrorCodeReplaySourceChanged) {
		t.Fatalf("LatestByKind after ancestor tamper = %v, want %s", err, ErrorCodeReplaySourceChanged)
	}
}

func TestForkSessionDepthLimitAndCycleDetection(t *testing.T) {
	db := openForkTestDB(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	seedSessionAndEvents(t, db, "depth-root", "owner-1", "main", []string{"turn.message"})

	current := "depth-root"
	seq := uint64(1)
	for i := range MaxForkDepth {
		res, err := ForkSession(t.Context(), db, &ForkRequest{
			SourceSessionID: current, SourceSequence: seq, CallerOwnerID: "owner-1", Now: now.Add(time.Duration(i+1) * time.Second),
		})
		if err != nil {
			t.Fatalf("fork depth %d failed: %v", i+1, err)
		}
		current = res.ChildSessionID
		seq = res.SourceSequence + 1
	}
	if _, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: current, SourceSequence: seq, CallerOwnerID: "owner-1",
	}); !fault.HasCode(err, ErrorCodeReplayTooLarge) {
		t.Fatalf("fork depth %d = %v, want %s", MaxForkDepth+1, err, ErrorCodeReplayTooLarge)
	}

	seedSessionAndEvents(t, db, "cyc-a", "owner-1", "main", []string{"turn.message"})
	seedSessionAndEvents(t, db, "cyc-b", "owner-1", "main", []string{"turn.message"})
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO session_fork (id, source_session_id, child_session_id, source_sequence, source_event_digest, created_at) VALUES
		 ('f-ab', 'cyc-a', 'cyc-b', 1, 'sha256:00', ?),
		 ('f-ba', 'cyc-b', 'cyc-a', 1, 'sha256:00', ?)`,
		sqlite.FormatTime(now), sqlite.FormatTime(now),
	); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveLineage(t.Context(), db, "cyc-a"); !fault.HasCode(err, ErrorCodeReplayEventInvalid) {
		t.Fatalf("cycle ResolveLineage = %v, want %s", err, ErrorCodeReplayEventInvalid)
	}
}

func TestForkSessionTaintPropagation(t *testing.T) {
	db := openForkTestDB(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	evStore := NewEventStore(db)
	taintReader := NewTaintReader(db)

	seedSessionAndEvents(t, db, "src-taint", "owner-1", "main", []string{"turn.message"})
	otherMark, err := turn.EncodeTaintMark(turn.TaintMark{Source: turn.TaintSourceOtherPrincipal, Principal: "guest-9", AtSequence: 2})
	if err != nil {
		t.Fatalf("EncodeTaintMark: %v", err)
	}
	if err := evStore.Append(t.Context(), &turn.Event{
		ID: "ev-taint-2", SessionID: "src-taint", Sequence: 2, TurnID: "turn-2", InvocationID: "inv-2",
		Author: "system", Kind: turn.EventKindSessionTainted, SchemaVersion: 1, Payload: otherMark, CreatedAt: now.Add(2 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	cleanFork, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: "src-taint", SourceSequence: 1, CallerOwnerID: "owner-1", Now: now.Add(3 * time.Second),
	})
	if err != nil {
		t.Fatalf("cleanFork: %v", err)
	}
	if cleanFork.Tainted {
		t.Fatalf("cleanFork.Tainted = true, want false")
	}
	if _, tainted, err := taintReader.SessionTaint(t.Context(), cleanFork.ChildSessionID, "later-turn", "owner-1"); err != nil || tainted {
		t.Fatalf("cleanFork SessionTaint = %v, %v; want false", tainted, err)
	}

	taintedFork, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: "src-taint", SourceSequence: 2, CallerOwnerID: "owner-1", Now: now.Add(4 * time.Second),
	})
	if err != nil {
		t.Fatalf("taintedFork: %v", err)
	}
	if !taintedFork.Tainted {
		t.Fatalf("taintedFork.Tainted = false, want true")
	}
	mark, tainted, err := taintReader.SessionTaint(t.Context(), taintedFork.ChildSessionID, "later-turn", "owner-1")
	if err != nil || !tainted || mark.Source != turn.TaintSourceOtherPrincipal {
		t.Fatalf("taintedFork SessionTaint = %+v, %v, %v; want tainted other_principal", mark, tainted, err)
	}

	grandchild, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: taintedFork.ChildSessionID, SourceSequence: 4, CallerOwnerID: "owner-1", Now: now.Add(5 * time.Second),
	})
	if err != nil || !grandchild.Tainted {
		t.Fatalf("grandchild = %+v, %v; want tainted", grandchild, err)
	}
	if _, tainted, err := taintReader.SessionTaint(t.Context(), grandchild.ChildSessionID, "turn-x", "owner-1"); err != nil || !tainted {
		t.Fatalf("grandchild SessionTaint = %v, %v; want true", tainted, err)
	}

	seedSessionAndEvents(t, db, "src-corrupt-taint", "owner-1", "main", []string{"turn.message"})
	if err := evStore.Append(t.Context(), &turn.Event{
		ID: "ev-corrupt-2", SessionID: "src-corrupt-taint", Sequence: 2, TurnID: "t2", InvocationID: "i2",
		Author: "system", Kind: turn.EventKindSessionTainted, SchemaVersion: 1, Payload: json.RawMessage(`{"bad":1}`), CreatedAt: now.Add(2 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	corruptFork, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: "src-corrupt-taint", SourceSequence: 2, CallerOwnerID: "owner-1", Now: now.Add(3 * time.Second),
	})
	if err != nil || !corruptFork.Tainted {
		t.Fatalf("corruptFork = %+v, %v; want tainted", corruptFork, err)
	}
	corruptMark, tainted, err := taintReader.SessionTaint(t.Context(), corruptFork.ChildSessionID, "turn-z", "owner-1")
	if err != nil || !tainted || corruptMark.Source != turn.TaintSourceLegacy {
		t.Fatalf("corruptFork SessionTaint = %+v, %v, %v; want legacy taint", corruptMark, tainted, err)
	}
}

func TestForkSessionDDLSafetyErasureAndRekey(t *testing.T) {
	db := openForkTestDB(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	seedSessionAndEvents(t, db, "ddl-root", "owner-1", "main", []string{"turn.message"})

	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO session_fork (id, source_session_id, child_session_id, source_sequence, source_event_digest, created_at)
		 VALUES ('self-1', 'ddl-root', 'ddl-root', 1, 'sha256:00', ?)`,
		sqlite.FormatTime(now),
	); !isConstraintCheck(err) {
		t.Fatalf("self-fork err = %v, want CHECK constraint", err)
	}

	f1, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: "ddl-root", SourceSequence: 1, CallerOwnerID: "owner-1", Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	f2, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: f1.ChildSessionID, SourceSequence: 2, CallerOwnerID: "owner-1", Now: now.Add(time.Second),
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := db.ExecContext(t.Context(), `DELETE FROM session WHERE id = 'ddl-root'`); err == nil || !strings.Contains(err.Error(), "FOREIGN KEY") {
		t.Fatalf("deleting source with live fork = %v, want FK RESTRICT", err)
	}

	rekeyReport, err := principal.Rekey(t.Context(), db, []principal.OwnerMove{{From: "owner-1", To: "discord:123"}}, true, []principal.Rekeyer{NewSessionRekeyer(db)})
	if err != nil || rekeyReport.Count(principal.RekeyLineSessions) != 3 {
		t.Fatalf("Rekey = %+v, %v; want 3 sessions moved", rekeyReport, err)
	}
	svc := NewSessionService(db)
	for _, id := range []string{"ddl-root", f1.ChildSessionID, f2.ChildSessionID} {
		sess, err := svc.Get(t.Context(), id)
		if err != nil || sess.OwnerID != "discord:123" {
			t.Fatalf("rekeyed session %s = %+v (%v), want discord:123", id, sess, err)
		}
	}

	report, err := principal.Erase(t.Context(), db, principal.ErasureScope{PrincipalID: "discord:123", Apply: true}, []principal.Eraser{NewSessionEraser(db, false)})
	if err != nil || report.Count(principal.ErasureLineSessions) != 3 {
		t.Fatalf("Erase bottom-up = %+v, %v; want 3 sessions erased", report, err)
	}
	var remaining int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM session WHERE owner_id = 'discord:123'`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("remaining sessions = %d (%v), want 0", remaining, err)
	}
}

func TestNestedForkAtEarlierAncestorSequence(t *testing.T) {
	db := openForkTestDB(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	svc := NewSessionService(db)
	evSvc := NewEventStore(db)
	kindReader := NewEventKindReader(db)

	if err := svc.Create(t.Context(), &turn.Session{
		ID: "s0", OwnerID: "owner-1", AgentID: "main", Metadata: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create s0: %v", err)
	}
	taintPayload, err := turn.EncodeTaintMark(turn.TaintMark{
		Source: turn.TaintSourceOtherPrincipal, Principal: "other-principal", AtSequence: 3,
	})
	if err != nil {
		t.Fatalf("EncodeTaintMark: %v", err)
	}
	s0Specs := []struct {
		id      string
		kind    string
		payload json.RawMessage
	}{
		{id: "s0-1", kind: "turn.message", payload: json.RawMessage(`{"n":1}`)},
		{id: "s0-2", kind: "turn.message", payload: json.RawMessage(`{"n":2}`)},
		{id: "s0-3", kind: turn.EventKindSessionTainted, payload: taintPayload},
		{id: "s0-4", kind: ContextSummaryEventKind, payload: json.RawMessage(`{"summary":"s0-at-4"}`)},
		{id: "s0-5", kind: "turn.message", payload: json.RawMessage(`{"n":5}`)},
	}
	for i, sp := range s0Specs {
		if _, err := evSvc.AppendSequenced(t.Context(), "s0", &turn.Event{
			ID: sp.id, SessionID: "s0", TurnID: "turn-s0", InvocationID: "inv-s0",
			Author: "system", Kind: sp.kind, SchemaVersion: 1, Payload: sp.payload,
			CreatedAt: now.Add(time.Duration(i+1) * time.Second),
		}); err != nil {
			t.Fatalf("append %s: %v", sp.id, err)
		}
	}

	s1, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: "s0", SourceSequence: 4, CallerOwnerID: "owner-1", Now: now.Add(10 * time.Second),
	})
	if err != nil {
		t.Fatalf("fork s1: %v", err)
	}
	if !s1.Tainted {
		t.Fatalf("s1 should be tainted from s0@3")
	}

	s2, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: s1.ChildSessionID, SourceSequence: 2, CallerOwnerID: "owner-1", Now: now.Add(11 * time.Second),
	})
	if err != nil {
		t.Fatalf("fork s2 at earlier ancestor seq 2: %v", err)
	}
	if s2.Tainted {
		t.Fatalf("s2 forked at seq 2 before s0@3 taint must be clean")
	}
	if _, err := evSvc.AppendSequenced(t.Context(), s2.ChildSessionID, &turn.Event{
		ID: "s2-4", SessionID: s2.ChildSessionID, TurnID: "turn-s2", InvocationID: "inv-s2",
		Author: "assistant", Kind: ContextSummaryEventKind, SchemaVersion: 1,
		Payload: json.RawMessage(`{"summary":"s2-at-4"}`), CreatedAt: now.Add(12 * time.Second),
	}); err != nil {
		t.Fatalf("append s2-4: %v", err)
	}

	s3, err := ForkSession(t.Context(), db, &ForkRequest{
		SourceSessionID: s2.ChildSessionID, SourceSequence: 4, CallerOwnerID: "owner-1", Now: now.Add(13 * time.Second),
	})
	if err != nil {
		t.Fatalf("fork s3 from s2@4: %v", err)
	}
	if s3.Tainted {
		t.Fatalf("s3 forked from clean s2@4 must be clean")
	}

	s2Events, err := svc.ListEvents(t.Context(), s2.ChildSessionID, 0, 100)
	if err != nil {
		t.Fatalf("ListEvents(s2): %v", err)
	}
	if len(s2Events) != 4 || s2Events[0].ID != "s0-1" || s2Events[1].ID != "s0-2" || s2Events[2].Kind != EventKindSessionForked || s2Events[3].ID != "s2-4" {
		t.Fatalf("s2Events = %+v, want [s0-1, s0-2, session.forked.v1, s2-4]", s2Events)
	}

	s3Events, err := svc.ListEvents(t.Context(), s3.ChildSessionID, 0, 100)
	if err != nil {
		t.Fatalf("ListEvents(s3): %v", err)
	}
	if len(s3Events) != 5 || s3Events[0].ID != "s0-1" || s3Events[1].ID != "s0-2" || s3Events[3].ID != "s2-4" || s3Events[4].Kind != EventKindSessionForked {
		t.Fatalf("s3Events = %+v, want [s0-1, s0-2, s2-forked, s2-4, s3-forked]", s3Events)
	}

	s3Summaries, err := kindReader.LatestByKind(t.Context(), s3.ChildSessionID, ContextSummaryEventKind, 10)
	if err != nil {
		t.Fatalf("LatestByKind(s3): %v", err)
	}
	if len(s3Summaries) != 1 || s3Summaries[0].ID != "s2-4" {
		t.Fatalf("s3Summaries = %+v, want only [s2-4] without s0-4", s3Summaries)
	}

	if _, err := db.ExecContext(t.Context(), `UPDATE runtime_event SET payload_json = '{"n":999}' WHERE id = 's0-1'`); err != nil {
		t.Fatalf("tamper s0-1: %v", err)
	}
	if _, err := svc.ListEvents(t.Context(), s3.ChildSessionID, 0, 100); !fault.HasCode(err, ErrorCodeReplaySourceChanged) {
		t.Fatalf("ListEvents(s3) after s0 tamper = %v, want %s", err, ErrorCodeReplaySourceChanged)
	}
}

func FuzzComputeEventRangeDigest(f *testing.F) {
	f.Add("ev1", "turn\n1", "inv\"1", "main", "user", "turn.message", `{"a":1,"b":"x\ny"}`)
	f.Add("ev2", "t\x00x", "i\\2", "", "assistant", "tool.result", `{"b":2,"a":[1,2]}`)
	f.Fuzz(func(t *testing.T, id, turnID, invID, branch, author, kind, payload string) {
		if !json.Valid([]byte(payload)) {
			return
		}
		ts := time.Date(2026, 11, 30, 12, 0, 0, 123456789, time.UTC)
		ev := turn.Event{
			ID: id, Sequence: 1, TurnID: turnID, InvocationID: invID, Branch: branch,
			Author: author, Kind: kind, SchemaVersion: 1, Payload: json.RawMessage(payload), CreatedAt: ts,
		}
		d1, err1 := ComputeEventRangeDigest([]turn.Event{ev})
		d2, err2 := ComputeEventRangeDigest([]turn.Event{ev})
		if (err1 != nil) != (err2 != nil) || d1 != d2 {
			t.Fatalf("non-deterministic digest: (%q, %v) vs (%q, %v)", d1, err1, d2, err2)
		}
		if err1 == nil {
			evAlt := ev
			evAlt.TurnID = turnID + "\n"
			dAlt, errAlt := ComputeEventRangeDigest([]turn.Event{evAlt})
			if errAlt == nil && dAlt == d1 {
				t.Fatalf("newline injection collision on turn_id")
			}
		}
	})
}
