package turnstore_test

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestTurnStore_ListOwnerSessionsAndForkOrigin(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "sessions.db")
	sqlitetest.Seed(t, path, turnstore.Schema())
	db, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	ts := turnstore.NewTurnStore(db)
	ss := turnstore.NewSessionService(db)
	base := time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC)

	seedSessions := []turn.Session{
		{ID: "main/discord:bot1/chan1", OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: base, UpdatedAt: base.Add(1 * time.Minute)},
		{ID: "main/telegram:bot1/chat1", OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: base, UpdatedAt: base.Add(2 * time.Minute)},
		{ID: "ops/app/0123456789abcdef0123456789", OwnerID: principal.OwnerID, AgentID: "ops", CreatedAt: base, UpdatedAt: base.Add(3 * time.Minute)},
		{ID: "wf-run-1", OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: base, UpdatedAt: base.Add(4 * time.Minute)},
		{ID: "cron:job1", OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: base, UpdatedAt: base.Add(5 * time.Minute)},
		{ID: "child/c1", OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: base, UpdatedAt: base.Add(6 * time.Minute)},
		{ID: "child:c2", OwnerID: principal.OwnerID, AgentID: "researcher", CreatedAt: base, UpdatedAt: base.Add(6*time.Minute + 30*time.Second)},
		{ID: "broadcast:b1", OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: base, UpdatedAt: base.Add(7 * time.Minute)},
		{ID: "main/http/other", OwnerID: "guest:1", AgentID: "main", CreatedAt: base, UpdatedAt: base.Add(8 * time.Minute)},
	}
	for i := range seedSessions {
		if err := ts.CreateSession(ctx, &seedSessions[i]); err != nil {
			t.Fatalf("CreateSession(%s): %v", seedSessions[i].ID, err)
		}
	}

	if err := ts.AppendEvent(ctx, &turn.Event{
		ID:            "ev-1",
		SessionID:     "main/discord:bot1/chan1",
		Sequence:      1,
		TurnID:        "t1",
		InvocationID:  "inv1",
		Author:        principal.OwnerID,
		Kind:          turn.EventKindTurnAccepted,
		SchemaVersion: 1,
		Payload:       json.RawMessage(`{"origin":"discord:bot1"}`),
		CreatedAt:     base.Add(1 * time.Minute),
	}); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}

	forkRes, err := turnstore.ForkSession(ctx, db, &turnstore.ForkRequest{
		SourceSessionID: "main/discord:bot1/chan1",
		SourceSequence:  1,
		CallerOwnerID:   principal.OwnerID,
		ChildOrigin:     string(turn.OriginApp),
		Now:             base.Add(9 * time.Minute),
	})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	forkedSess, err := ss.Get(ctx, forkRes.ChildSessionID)
	if err != nil {
		t.Fatalf("Get forked session: %v", err)
	}
	if forkedSess.Origin != string(turn.OriginApp) {
		t.Fatalf("forked origin = %q, want app", forkedSess.Origin)
	}

	latestSeq, err := ts.LatestSessionSequence(ctx, forkRes.ChildSessionID)
	if err != nil {
		t.Fatalf("LatestSessionSequence: %v", err)
	}
	if latestSeq != 2 {
		t.Fatalf("latestSeq = %d, want 2", latestSeq)
	}

	page1, err := ts.ListOwnerSessions(ctx, &turnstore.ListSessionsFilter{
		OwnerID: principal.OwnerID,
		Limit:   2,
	})
	if err != nil {
		t.Fatalf("ListOwnerSessions page1: %v", err)
	}
	if len(page1.Sessions) != 2 || page1.NextCursor == "" {
		t.Fatalf("page1 = %+v, want 2 sessions + next_cursor", page1)
	}
	if page1.Sessions[0].ID != forkRes.ChildSessionID || page1.Sessions[0].SourceSessionID != "main/discord:bot1/chan1" {
		t.Fatalf("page1[0] = %+v, want forked session", page1.Sessions[0])
	}
	if page1.Sessions[1].ID != "ops/app/0123456789abcdef0123456789" || page1.Sessions[1].Origin != "app" {
		t.Fatalf("page1[1] = %+v, want ops app session", page1.Sessions[1])
	}

	page2, err := ts.ListOwnerSessions(ctx, &turnstore.ListSessionsFilter{
		OwnerID: principal.OwnerID,
		Cursor:  page1.NextCursor,
		Limit:   2,
	})
	if err != nil {
		t.Fatalf("ListOwnerSessions page2: %v", err)
	}
	if len(page2.Sessions) != 2 || page2.NextCursor != "" {
		t.Fatalf("page2 = %+v, want 2 sessions + empty cursor", page2)
	}
	if page2.Sessions[0].Origin != "telegram" || page2.Sessions[1].Origin != "discord" {
		t.Fatalf("page2 origins = (%q,%q), want (telegram,discord)", page2.Sessions[0].Origin, page2.Sessions[1].Origin)
	}

	appOnly, err := ts.ListOwnerSessions(ctx, &turnstore.ListSessionsFilter{
		OwnerID: principal.OwnerID,
		Origin:  "app",
	})
	if err != nil {
		t.Fatalf("ListOwnerSessions origin=app: %v", err)
	}
	if len(appOnly.Sessions) != 2 {
		t.Fatalf("appOnly count = %d, want 2", len(appOnly.Sessions))
	}
}
