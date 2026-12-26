package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func openMessageIndexTestDB(t *testing.T) (*sql.DB, *turnstore.TurnStore, *SQLiteStore, *MessageIndex) {
	t.Helper()
	migrations, err := sqlite.History(turnstore.Schema(), Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	db := sqlitetest.OpenMigrations(t, migrations)
	ts := turnstore.NewTurnStore(db)
	memStore, err := NewSQLiteStore(db, turnstore.NewSessionService(db))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	secrets := &fakeSecrets{known: map[string]bool{"SUPER_SECRET_API_KEY_999": true}}
	idx, err := NewMessageIndex(db, secrets, nil)
	if err != nil {
		t.Fatalf("NewMessageIndex: %v", err)
	}
	ts.RegisterSessionDeleteHook(func(ctx context.Context, _ string, deletedSessionIDs []string) error {
		return idx.DeleteSessionMessages(ctx, deletedSessionIDs)
	})
	return db, ts, memStore, idx
}

func makeTextMessagePayload(role, text string) json.RawMessage {
	type part struct {
		Text string `json:"text"`
	}
	type content struct {
		Role  string `json:"role"`
		Parts []part `json:"parts"`
	}
	type envelope struct {
		Content content `json:"content"`
	}
	raw, err := json.Marshal(envelope{
		Content: content{
			Role:  role,
			Parts: []part{{Text: text}},
		},
	})
	if err != nil {
		panic(err)
	}
	return raw
}

func TestMessageFTSResumableBackfillCapSecretsAndDeleteHooks(t *testing.T) {
	ctx := t.Context()
	db, ts, _, idx := openMessageIndexTestDB(t)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	seedSess := func(id, ownerID string) {
		t.Helper()
		if err := ts.CreateSession(ctx, &turn.Session{
			ID: id, OwnerID: ownerID, AgentID: "main", Origin: "app", Title: "Chat " + id,
			CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("CreateSession(%s): %v", id, err)
		}
	}
	seedSess("main/app/sess1", principal.OwnerID)
	seedSess("main/app/sess2", principal.OwnerID)
	seedSess("main/app/other", "other-owner")
	seedSess("cron:job1:run1", principal.OwnerID)

	totalEvents := 1205
	if err := sqlite.RunInTx(ctx, db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, db)
		for i := 1; i <= totalEvents; i++ {
			sid := "main/app/sess1"
			if i%3 == 0 {
				sid = "main/app/sess2"
			}
			text := fmt.Sprintf("Bandung trip note number %d", i)
			if i == 5 {
				text = "Do not leak SUPER_SECRET_API_KEY_999 in search"
			}
			if i == 6 {
				text = strings.Repeat("x", MaxIndexedMessageBytes+4096) + " tailmarker"
			}
			if i == 7 {
				text = turn.RecallEvidenceStart + "\nrecalled secretblock\n" + turn.RecallEvidenceEnd + "\nActual Bandung question"
			}
			payload := makeTextMessagePayload("user", text)
			if _, err := conn.ExecContext(txCtx, `
				INSERT INTO runtime_event (id, session_id, sequence, turn_id, invocation_id, branch, author, kind, schema_version, payload_json, created_at)
				VALUES (?, ?, ?, ?, 'inv', '', 'user', 'turn.message', 1, ?, ?)
			`, fmt.Sprintf("ev-%04d", i), sid, i, fmt.Sprintf("t-%d", i), string(payload), sqlite.FormatTime(now.Add(time.Duration(i)*time.Second))); err != nil {
				return err
			}
		}
		if _, err := conn.ExecContext(txCtx, `
			INSERT INTO runtime_event (id, session_id, sequence, turn_id, invocation_id, branch, author, kind, schema_version, payload_json, created_at)
			VALUES ('ev-other', 'main/app/other', 1, 't-o', 'inv', '', 'user', 'turn.message', 1, ?, ?)
		`, string(makeTextMessagePayload("user", "Bandung from other owner")), sqlite.FormatTime(now)); err != nil {
			return err
		}
		if _, err := conn.ExecContext(txCtx, `
			INSERT INTO runtime_event (id, session_id, sequence, turn_id, invocation_id, branch, author, kind, schema_version, payload_json, created_at)
			VALUES ('ev-cron', 'cron:job1:run1', 1, 't-c', 'inv', '', 'user', 'turn.message', 1, ?, ?)
		`, string(makeTextMessagePayload("user", "Bandung from cron")), sqlite.FormatTime(now)); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("seed events: %v", err)
	}

	p1, done1, err := idx.RunBackfillBatch(ctx, 500)
	if err != nil || p1 != 500 || done1 {
		t.Fatalf("batch 1 = (%d, %v, %v), want (500, false, nil)", p1, done1, err)
	}
	idx2, err := NewMessageIndex(db, &fakeSecrets{known: map[string]bool{"SUPER_SECRET_API_KEY_999": true}}, nil)
	if err != nil {
		t.Fatalf("reopen idx2: %v", err)
	}
	p2, done2, err := idx2.RunBackfillBatch(ctx, 500)
	if err != nil || p2 != 500 || done2 {
		t.Fatalf("batch 2 after crash = (%d, %v, %v), want (500, false, nil)", p2, done2, err)
	}
	idx3, err := NewMessageIndex(db, &fakeSecrets{known: map[string]bool{"SUPER_SECRET_API_KEY_999": true}}, nil)
	if err != nil {
		t.Fatalf("reopen idx3: %v", err)
	}
	p3, done3, err := idx3.RunBackfillBatch(ctx, 500)
	if err != nil || p3 != 207 || !done3 {
		t.Fatalf("batch 3 after 2nd crash = (%d, %v, %v), want (207, true, nil)", p3, done3, err)
	}

	prog, err := idx3.IndexProgress(ctx)
	if err != nil || !prog.Completed || prog.Percent != 100 {
		t.Fatalf("IndexProgress = %+v, %v", prog, err)
	}

	secRes, err := idx3.SearchMessages(ctx, principal.OwnerID, "SUPER_SECRET_API_KEY_999", "", 10)
	if err != nil || len(secRes.Hits) != 0 {
		t.Fatalf("secret leaked in message_fts: %+v, %v", secRes, err)
	}
	capRes, err := idx3.SearchMessages(ctx, principal.OwnerID, "tailmarker", "", 10)
	if err != nil || len(capRes.Hits) != 0 {
		t.Fatalf("32KiB cap exceeded in message_fts: %+v, %v", capRes, err)
	}
	recallRes, err := idx3.SearchMessages(ctx, principal.OwnerID, "secretblock", "", 10)
	if err != nil || len(recallRes.Hits) != 0 {
		t.Fatalf("recall block was not stripped from message_fts: %+v, %v", recallRes, err)
	}

	page1, err := idx3.SearchMessages(ctx, principal.OwnerID, "Bandung", "", 5)
	if err != nil || len(page1.Hits) != 5 || !page1.HasMore {
		t.Fatalf("SearchMessages page1 = %+v, %v", page1, err)
	}
	for _, h := range page1.Hits {
		if h.SessionID == "main/app/other" || h.SessionID == "cron:job1:run1" {
			t.Fatalf("leaked restricted session %q", h.SessionID)
		}
	}
	page2, err := idx3.SearchMessages(ctx, principal.OwnerID, "Bandung", page1.NextCursor, 5)
	if err != nil || len(page2.Hits) != 5 {
		t.Fatalf("SearchMessages page2 = %+v, %v", page2, err)
	}
	if page2.Hits[0].EventID == page1.Hits[0].EventID {
		t.Fatal("keyset cursor did not advance")
	}

	if _, err := idx3.SearchMessages(ctx, principal.OwnerID, "a", "", 5); err == nil {
		t.Fatal("expected error for 1-rune query")
	}
	if _, err := idx3.SearchMessages(ctx, principal.OwnerID, "Bandung", "bad-cursor", 5); err == nil {
		t.Fatal("expected error for malformed cursor")
	}
	if _, err := idx3.SearchMessages(ctx, principal.OwnerID, `NEAR(Bandung trip, 2) OR NOT body:secret ^*`, "", 5); err != nil {
		t.Fatalf("adversarial FTS5 query crashed MATCH: %v", err)
	}

	if _, err := ts.DeleteOwnerSession(ctx, &turnstore.DeleteSessionRequest{OwnerID: principal.OwnerID, SessionID: "main/app/sess1"}); err != nil {
		t.Fatalf("DeleteOwnerSession: %v", err)
	}
	var remainingSess1 int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM message_fts WHERE session_id = 'main/app/sess1'`).Scan(&remainingSess1); err != nil {
		t.Fatalf("count remaining sess1: %v", err)
	}
	if remainingSess1 != 0 {
		t.Fatalf("sess1 rows remained in message_fts after DeleteOwnerSession: %d", remainingSess1)
	}

	if _, err := ts.DeleteSessionsByIDs(ctx, []string{"main/app/sess2"}); err != nil {
		t.Fatalf("DeleteSessionsByIDs (retention): %v", err)
	}
	var remainingSess2 int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM message_fts WHERE session_id = 'main/app/sess2'`).Scan(&remainingSess2); err != nil {
		t.Fatalf("count remaining sess2: %v", err)
	}
	if remainingSess2 != 0 {
		t.Fatalf("sess2 rows remained in message_fts after retention DeleteSessionsByIDs: %d", remainingSess2)
	}
}

func TestMessageFTSSearchLatencyAt200kMessages(t *testing.T) {
	ctx := t.Context()
	db, ts, _, idx := openMessageIndexTestDB(t)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	if err := ts.CreateSession(ctx, &turn.Session{
		ID: "main/app/load", OwnerID: principal.OwnerID, AgentID: "main", Origin: "app", Title: "Load Chat",
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	const total = 200000
	baseStamp := sqlite.FormatTime(now)
	if _, err := db.ExecContext(ctx, `
		WITH RECURSIVE cnt(x) AS (
			SELECT 0
			UNION ALL
			SELECT x + 1 FROM cnt WHERE x + 1 < ?
		)
		INSERT INTO message_fts (event_id, session_id, owner_id, author, created_at, body)
		SELECT
			printf('ev-%06d', x),
			'main/app/load',
			?,
			'user',
			?,
			CASE
				WHEN x = 123456 THEN 'remember the special Bandung rental contract notice period deadline'
				ELSE 'ordinary daily conversation log entry about project planning and status updates'
			END
		FROM cnt
	`, total, principal.OwnerID, baseStamp); err != nil {
		t.Fatalf("seed 200k message_fts rows: %v", err)
	}

	start := time.Now()
	page, err := idx.SearchMessages(ctx, principal.OwnerID, `"rental contract" Bandung`, "", 5)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("SearchMessages at 200k: %v", err)
	}
	if len(page.Hits) != 1 || page.Hits[0].EventID != "ev-123456" {
		t.Fatalf("SearchMessages at 200k hits = %+v, want ev-123456", page.Hits)
	}
	if elapsed > 300*time.Millisecond {
		t.Fatalf("SearchMessages at 200k took %v, want <= 300ms", elapsed)
	}
}

func TestSummaryTTLZeroAndRecallWindowApply(t *testing.T) {
	ctx := t.Context()
	_, ts, memStore, _ := openMessageIndexTestDB(t)
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	if err := ts.CreateSession(ctx, &turn.Session{
		ID: "main/app/win", OwnerID: principal.OwnerID, AgentID: "main", Origin: "app",
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	svcZero, err := NewService(memStore, &fakeSecrets{}, &ServiceOptions{
		SummaryTTL:    0,
		SummaryTTLSet: true,
		EventTTL:      0,
	})
	if err != nil {
		t.Fatalf("NewService(SummaryTTL=0): %v", err)
	}
	if svcZero.summaryTTL.Load() != 0 {
		t.Fatalf("svcZero.summaryTTL = %v, want 0 (never reset)", time.Duration(svcZero.summaryTTL.Load()))
	}

	svcDefault, err := NewService(memStore, &fakeSecrets{}, &ServiceOptions{})
	if err != nil {
		t.Fatalf("NewService(default): %v", err)
	}
	if time.Duration(svcDefault.summaryTTL.Load()) != RecallWindow1Year {
		t.Fatalf("svcDefault.summaryTTL = %v, want %v", time.Duration(svcDefault.summaryTTL.Load()), RecallWindow1Year)
	}

	if _, err := NewService(memStore, &fakeSecrets{}, &ServiceOptions{SummaryTTL: -time.Second, SummaryTTLSet: true}); err == nil {
		t.Fatal("expected error for negative SummaryTTL")
	}

	clean := false
	oldCreated := now.Add(-45 * 24 * time.Hour)
	newCreated := now.Add(-5 * 24 * time.Hour)
	for i, created := range []time.Time{oldCreated, newCreated} {
		exp := created.Add(RecallWindow1Year)
		if _, err := memStore.UpsertDocument(ctx, &StoredDocument{
			ID:           fmt.Sprintf("doc-%d", i),
			OwnerID:      principal.OwnerID,
			SessionID:    "main/app/win",
			Kind:         KindEventText,
			FromSequence: int64(i + 1),
			ToSequence:   int64(i + 1),
			Content:      fmt.Sprintf("recall content %d", i),
			TrustLabel:   "owner_input",
			Tainted:      &clean,
			AgentID:      "main",
			CreatedAt:    created,
			ExpiresAt:    &exp,
		}); err != nil {
			t.Fatalf("UpsertDocument(%d): %v", i, err)
		}
	}

	foreverRes, err := memStore.ApplyRecallWindow(ctx, principal.OwnerID, RecallWindowForever, now, false)
	if err != nil || foreverRes.Updated != 2 {
		t.Fatalf("ApplyRecallWindow(forever) = %+v, %v", foreverRes, err)
	}
	d0, ok, err := memStore.GetDocument(ctx, "doc-0")
	if err != nil || !ok || d0.ExpiresAt != nil {
		t.Fatalf("doc-0 after forever = %+v, %v, want nil ExpiresAt", d0, err)
	}

	preview, err := memStore.PreviewRecallWindowPurge(ctx, principal.OwnerID, RecallWindow30Days, now)
	if err != nil || preview != 1 {
		t.Fatalf("PreviewRecallWindowPurge(30d) = %d, %v, want 1", preview, err)
	}

	shrunk, err := memStore.ApplyRecallWindow(ctx, principal.OwnerID, RecallWindow30Days, now, true)
	if err != nil || shrunk.Purged != 1 || shrunk.Updated != 1 {
		t.Fatalf("ApplyRecallWindow(30d, purge=true) = %+v, %v, want purged=1 updated=1", shrunk, err)
	}
	if _, exists, err := memStore.GetDocument(ctx, "doc-0"); err != nil || exists {
		t.Fatalf("doc-0 should have been purged: exists=%v err=%v", exists, err)
	}
	d1, exists, err := memStore.GetDocument(ctx, "doc-1")
	if err != nil || !exists || d1.ExpiresAt == nil || !d1.ExpiresAt.Equal(newCreated.Add(RecallWindow30Days)) {
		t.Fatalf("doc-1 after 30d window = %+v, %v", d1, err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 20 {
			ttl := RecallWindow1Year
			if i%2 == 0 {
				ttl = RecallWindow30Days
			}
			_ = svcZero.UpdateRecallWindow(ttl)
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 20 {
			_ = svcZero.RecallWindow()
			_, _, _ = svcZero.ProjectEvent(ctx, principal.OwnerID, &Event{
				ID:        fmt.Sprintf("ev-race-%d", i),
				SessionID: "main/app/win",
				Sequence:  uint64(10 + i),
				TurnID:    fmt.Sprintf("turn-race-%d", i),
				Author:    "user",
				Kind:      turnstore.EventKindMessage,
				Payload:   makeTextMessagePayload("user", fmt.Sprintf("Concurrent projection check number %d with detail", i)),
				CreatedAt: now.Add(time.Duration(i) * time.Second),
			})
		}
	}()
	wg.Wait()
}

func TestMessageIndexSkipsThoughtPartsProgressWithoutStateAndDeleteHooks(t *testing.T) {
	ctx := t.Context()
	db, ts, _, idx := openMessageIndexTestDB(t)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	for _, sid := range []string{"main/app/th1", "main/app/th2"} {
		if err := ts.CreateSession(ctx, &turn.Session{
			ID: sid, OwnerID: principal.OwnerID, AgentID: "main", Origin: "app", Title: sid,
			CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("CreateSession(%s): %v", sid, err)
		}
	}

	type part struct {
		Text    string `json:"text"`
		Thought bool   `json:"thought,omitempty"`
	}
	type content struct {
		Role  string `json:"role"`
		Parts []part `json:"parts"`
	}
	type envelope struct {
		Content content `json:"content"`
	}
	raw, err := json.Marshal(envelope{
		Content: content{
			Role: "model",
			Parts: []part{
				{Text: "hidden internal reasoning chain secretword", Thought: true},
				{Text: "Visible answer about quarterly roadmap"},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal thought payload: %v", err)
	}
	ev1 := turn.Event{
		ID: "ev-th-1", SessionID: "main/app/th1", Sequence: 1, TurnID: "t-th-1",
		Author: "assistant", Kind: turnstore.EventKindMessage, SchemaVersion: 1,
		Payload: raw, CreatedAt: now,
	}
	if err := ts.AppendEvent(ctx, &ev1); err != nil {
		t.Fatalf("AppendEvent ev1: %v", err)
	}

	progBefore, err := idx.IndexProgress(ctx)
	if err != nil {
		t.Fatalf("IndexProgress before backfill: %v", err)
	}
	if progBefore.Completed || progBefore.Percent != 0 || progBefore.TotalEstimate != 1 {
		t.Fatalf("IndexProgress before backfill = %+v, want Completed=false Percent=0 TotalEstimate=1", progBefore)
	}

	if err := idx.IndexTurnEvents(ctx, principal.OwnerID, "main/app/th1", []turn.Event{ev1}); err != nil {
		t.Fatalf("IndexTurnEvents ev1: %v", err)
	}
	if err := idx.IndexTurnEvents(ctx, principal.OwnerID, "main/app/th2", []turn.Event{{
		ID: "ev-th-2", SessionID: "main/app/th2", Sequence: 1, TurnID: "t-th-2",
		Author: "user", Kind: turnstore.EventKindMessage,
		Payload: makeTextMessagePayload("user", "Archive deletion verification token"), CreatedAt: now,
	}}); err != nil {
		t.Fatalf("IndexTurnEvents ev2: %v", err)
	}

	thoughtHits, err := idx.SearchMessages(ctx, principal.OwnerID, "secretword", "", 5)
	if err != nil {
		t.Fatalf("SearchMessages thought: %v", err)
	}
	if len(thoughtHits.Hits) != 0 {
		t.Fatalf("hidden thought part leaked into message_fts: %+v", thoughtHits.Hits)
	}
	visibleHits, err := idx.SearchMessages(ctx, principal.OwnerID, "quarterly", "", 5)
	if err != nil || len(visibleHits.Hits) != 1 {
		t.Fatalf("visible answer hits = %+v, %v, want 1", visibleHits.Hits, err)
	}

	if err := ts.DeleteSessionsByID(ctx, principal.OwnerID, []string{"main/app/th1"}); err != nil {
		t.Fatalf("DeleteSessionsByID: %v", err)
	}
	var count1 int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM message_fts WHERE session_id = 'main/app/th1'`).Scan(&count1); err != nil || count1 != 0 {
		t.Fatalf("th1 rows after DeleteSessionsByID = %d, %v, want 0", count1, err)
	}

	deleted, err := ts.DeleteOwnerSessionForArchive(ctx, principal.OwnerID, "main/app/th2")
	if err != nil || !deleted {
		t.Fatalf("DeleteOwnerSessionForArchive = %v, %v", deleted, err)
	}
	var count2 int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM message_fts WHERE session_id = 'main/app/th2'`).Scan(&count2); err != nil || count2 != 0 {
		t.Fatalf("th2 rows after DeleteOwnerSessionForArchive = %d, %v, want 0", count2, err)
	}
}
