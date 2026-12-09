package harness

import (
	"context"
	"database/sql"
	"github.com/anggasct/aura/internal/platform/llm"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

func newSessionTestDB(t *testing.T) (*sql.DB, turnstore.SessionService, turnstore.EventStore) {
	t.Helper()
	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "aura.db")
	sqlitetest.Seed(t, dsn, turnstore.Schema(), durablesqlite.Schema(), effect.Schema(), usage.Schema(), storage.Schema())
	db, err := sqlite.Open(ctx, dsn, sqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, turnstore.NewSessionService(db), turnstore.NewEventStore(db)
}

func mustCreateSession(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	sess := turn.Session{ID: id, OwnerID: "user-1"}
	if err := turnstore.NewSessionService(db).Create(context.Background(), &sess); err != nil {
		t.Fatalf("create session %s: %v", id, err)
	}
}

func TestSessionServiceCreateGet(t *testing.T) {
	_, sessions, _ := newSessionTestDB(t)
	svc, err := NewSessionService(sessions)
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}

	sess, err := svc.Create(context.Background(), &CreateSessionRequest{
		UserID:    "user-1",
		SessionID: "session-1",
		State:     map[string]any{"mode": "fast"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if sess.ID() != "session-1" {
		t.Errorf("Session.ID = %q, want session-1", sess.ID())
	}
	if sess.UserID() != "user-1" {
		t.Errorf("Session.UserID = %q, want user-1", sess.UserID())
	}
	if v, err := sess.State().Get("mode"); err != nil || v != "fast" {
		t.Errorf("state mode = %v, %v; want fast, nil", v, err)
	}

	got, err := svc.Get(context.Background(), "session-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ID() != "session-1" || got.UserID() != "user-1" {
		t.Errorf("Get = %+v", got)
	}
	if got.Events().Len() != 0 {
		t.Errorf("events = %d, want 0", got.Events().Len())
	}
}

func TestSessionServiceAppendValidatesButDoesNotPersist(t *testing.T) {
	_, sessions, events := newSessionTestDB(t)
	svc, err := NewSessionService(sessions)
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}
	ctx := context.Background()

	created, err := svc.Create(ctx, &CreateSessionRequest{UserID: "user-1", SessionID: "session-1"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	ev := &llm.Event{
		ID:           "event-1",
		Timestamp:    time.Now().UTC().Truncate(time.Millisecond),
		InvocationID: "inv-1",
		Branch:       "agent_1",
		Author:       "model",
	}
	ev.Content = llm.NewContentFromText("hello", llm.RoleModel)
	if err := svc.AppendEvent(ctx, created, ev); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}

	got, err := svc.Get(ctx, "session-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Events().Len() != 0 {
		t.Fatalf("events = %d, want 0 (AppendEvent must not persist)", got.Events().Len())
	}

	re, err := turnstore.RuntimeEventFromADK("session-1", "turn-1", ev)
	if err != nil {
		t.Fatalf("RuntimeEventFromADK: %v", err)
	}
	re.Sequence = 1
	if err := events.Append(ctx, &re); err != nil {
		t.Fatalf("Append: %v", err)
	}

	got, err = svc.Get(ctx, "session-1")
	if err != nil {
		t.Fatalf("Get after store write: %v", err)
	}
	if got.Events().Len() != 1 {
		t.Fatalf("events = %d, want 1", got.Events().Len())
	}
	reloaded := got.Events().At(0)
	if reloaded.ID != "event-1" || reloaded.InvocationID != "inv-1" || reloaded.Branch != "agent_1" {
		t.Errorf("reloaded event = %+v, want preserved fidelity", reloaded)
	}
	if !reflect.DeepEqual(reloaded.Content, ev.Content) {
		t.Errorf("content = %+v, want %+v", reloaded.Content, ev.Content)
	}
}

func TestSessionServiceUnsupportedOps(t *testing.T) {
	_, sessions, _ := newSessionTestDB(t)
	svc, err := NewSessionService(sessions)
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}
	ctx := context.Background()

	if _, err := svc.Get(ctx, "missing"); err == nil {
		t.Fatal("Get(missing) returned nil, want error")
	}
	if _, err := svc.Create(ctx, &CreateSessionRequest{UserID: ""}); err == nil {
		t.Fatal("Create with empty user accepted")
	}
}

func TestADKSessionHistoryIgnoresSkillActivations(t *testing.T) {
	db, sessions, events := newSessionTestDB(t)
	mustCreateSession(t, db, "session-1")
	payload := []byte(`{"skill_id":"local/pdf@0123456789ab","body":"SKILL-RULES"}`)
	if _, err := events.AppendSequenced(context.Background(), "session-1", &turn.Event{
		ID: "ev-skill", SessionID: "session-1", TurnID: "turn-1", Author: turn.AuthorSystem,
		Kind: turn.EventKindSkillActivated, SchemaVersion: 1, Payload: payload, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("append: %v", err)
	}
	svc, err := NewSessionService(sessions)
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}
	got, err := svc.Get(context.Background(), "session-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Events().Len() != 0 {
		t.Fatalf("history events = %d, want the activation excluded", got.Events().Len())
	}
}

func TestSessionHistoryLeavesOutTheTurnBeingExecuted(t *testing.T) {
	db, sessions, events := newSessionTestDB(t)
	mustCreateSession(t, db, "session-1")
	for _, turnID := range []string{"turn-1", "turn-2"} {
		ev := &llm.Event{
			ID:           "event-" + turnID,
			Timestamp:    time.Now().UTC().Truncate(time.Millisecond),
			InvocationID: "inv-" + turnID,
			Author:       "model",
		}
		ev.Content = llm.NewContentFromText("answer of "+turnID, llm.RoleModel)
		re, err := turnstore.RuntimeEventFromADK("session-1", turnID, ev)
		if err != nil {
			t.Fatalf("RuntimeEventFromADK: %v", err)
		}
		if _, err := events.AppendSequenced(t.Context(), "session-1", &re); err != nil {
			t.Fatalf("append the event of %s: %v", turnID, err)
		}
	}
	cases := []struct {
		name     string
		leaveOut string
		want     []string
	}{
		{name: "told to leave out turn-2", leaveOut: "turn-2", want: []string{"event-turn-1"}},
		{name: "told nothing", want: []string{"event-turn-1", "event-turn-2"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, err := NewSessionService(sessions)
			if err != nil {
				t.Fatalf("NewSessionService: %v", err)
			}
			svc.leaveOutTurn = tc.leaveOut
			got, err := svc.Get(t.Context(), "session-1")
			if err != nil {
				t.Fatalf("Get: %v", err)
			}
			var ids []string
			for ev := range got.Events().All() {
				ids = append(ids, ev.ID)
			}
			if !slices.Equal(ids, tc.want) {
				t.Errorf("history = %v, want %v", ids, tc.want)
			}
		})
	}
}
