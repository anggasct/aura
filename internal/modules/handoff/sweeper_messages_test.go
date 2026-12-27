package handoff_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/anggasct/aura/internal/modules/handoff"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func openPersistentHandoffDB(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	migrations, err := sqlite.History(turnstore.Schema(), handoff.Schema())
	if err != nil {
		_ = db.Close()
		t.Fatalf("sqlite.History: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, migrations); err != nil {
		_ = db.Close()
		t.Fatalf("sqlite.Migrate: %v", err)
	}
	return db
}

func TestVisitorMessagesPersist50InOrderAcrossRestartWithoutPollutingReplies(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "handoff.db")
	db := openPersistentHandoffDB(t, dbPath)
	ctx := t.Context()

	sessionID := "sales/telegram:shop/chat:881"
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, agent_id, metadata_json, created_at, updated_at) VALUES (?, ?, ?, '{}', ?, ?)`,
		sessionID, "telegram:881", "sales", sqlite.FormatTime(now), sqlite.FormatTime(now)); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	store, err := handoff.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	if err := store.Open(ctx, &handoff.Handoff{
		SessionID:      sessionID,
		Reason:         "need owner",
		PrincipalID:    "telegram:881",
		AgentID:        "sales",
		Account:        "shop",
		Channel:        handoff.ChannelTelegram,
		ReplyChannelID: "881",
		OpenedAt:       now,
	}); err != nil {
		t.Fatalf("Open: %v", err)
	}

	var notified atomic.Int32
	recorder, err := handoff.NewMessageRecorder(&handoff.MessageRecorderDeps{
		Events:   turnstore.NewEventStore(db),
		Handoffs: store,
		OnVisitorMessage: func(context.Context, *handoff.VisitorMessage, *handoff.Handoff) {
			notified.Add(1)
		},
		HasConnectedApp: func(context.Context) bool { return true },
		Now:             func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewMessageRecorder: %v", err)
	}

	for i := 1; i <= 50; i++ {
		msg := &handoff.VisitorMessage{
			SessionID:      sessionID,
			PrincipalID:    "telegram:881",
			AgentID:        "sales",
			Account:        "shop",
			Channel:        handoff.ChannelTelegram,
			DisplayName:    "Rina",
			Text:           fmt.Sprintf("visitor-msg-%02d", i),
			IdempotencyKey: fmt.Sprintf("tg:update:%d", i),
			ReceivedAt:     now.Add(time.Duration(i) * time.Second),
		}
		recorded, hasApp, err := recorder.RecordVisitorMessage(ctx, msg)
		if err != nil || !recorded || !hasApp {
			t.Fatalf("msg %d RecordVisitorMessage = (%v, %v, %v)", i, recorded, hasApp, err)
		}
		dup, _, err := recorder.RecordVisitorMessage(ctx, msg)
		if err != nil || dup {
			t.Fatalf("duplicate msg %d = (%v, %v), want idempotent false", i, dup, err)
		}
	}
	if notified.Load() != 50 {
		t.Fatalf("notified = %d, want 50", notified.Load())
	}

	if err := db.Close(); err != nil {
		t.Fatalf("db.Close: %v", err)
	}
	reopened := openPersistentHandoffDB(t, dbPath)
	defer func() { _ = reopened.Close() }()

	turns := turnstore.NewTurnStore(reopened)
	events, err := turns.ListSessionEvents(ctx, sessionID, turn.EventFilter{Kind: turnstore.EventKindMessage, Limit: 100})
	if err != nil {
		t.Fatalf("ListSessionEvents: %v", err)
	}
	if len(events) != 50 {
		t.Fatalf("persisted events = %d, want 50", len(events))
	}
	for i, ev := range events {
		if ev.TurnID != "" {
			t.Fatalf("event %d turn_id = %q, want empty", i, ev.TurnID)
		}
		if ev.Author != "user" {
			t.Fatalf("event %d author = %q, want user", i, ev.Author)
		}
		decoded, err := turnstore.RuntimeEventToLLM(&ev)
		if err != nil {
			t.Fatalf("RuntimeEventToLLM(%d): %v", i, err)
		}
		if decoded.Content == nil || decoded.Content.Role != llm.RoleUser {
			t.Fatalf("event %d role = %v, want user", i, decoded.Content)
		}
		wantText := fmt.Sprintf("visitor-msg-%02d", i+1)
		if decoded.Content.Parts[0].Text != wantText {
			t.Fatalf("event %d text = %q, want %q", i, decoded.Content.Parts[0].Text, wantText)
		}
	}

	replies, err := handoff.NewReplyStore(turns)
	if err != nil {
		t.Fatalf("NewReplyStore: %v", err)
	}
	ownerReplies, err := replies.List(ctx, sessionID, 0, 100)
	if err != nil {
		t.Fatalf("replies.List: %v", err)
	}
	if len(ownerReplies) != 0 {
		t.Fatalf("visitor messages polluted owner replies: %+v", ownerReplies)
	}
}

func TestHandoffSweeperAutoReturnsAfter24hWithLeaderGateAndAtomicRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := sqlitetest.OpenMigrated(t, turnstore.Schema(), handoff.Schema())
		ctx := t.Context()
		opened := time.Now().UTC()

		for _, sid := range []string{"sales/telegram:shop/chat:1", "sales/telegram:shop/chat:2"} {
			if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, agent_id, metadata_json, created_at, updated_at) VALUES (?, 'telegram:1', 'sales', '{}', ?, ?)`,
				sid, sqlite.FormatTime(opened), sqlite.FormatTime(opened)); err != nil {
				t.Fatalf("seed session %s: %v", sid, err)
			}
		}

		store, err := handoff.NewSQLiteStore(db)
		if err != nil {
			t.Fatalf("NewSQLiteStore: %v", err)
		}
		for _, sid := range []string{"sales/telegram:shop/chat:1", "sales/telegram:shop/chat:2"} {
			if err := store.Open(ctx, &handoff.Handoff{
				SessionID:      sid,
				Reason:         "needs owner",
				PrincipalID:    "telegram:1",
				AgentID:        "sales",
				Account:        "shop",
				Channel:        handoff.ChannelTelegram,
				ReplyChannelID: "1",
				OpenedAt:       opened,
			}); err != nil {
				t.Fatalf("Open %s: %v", sid, err)
			}
		}

		replyEv := &llm.Event{
			ID:           handoff.ReplyEventID(opened.Add(time.Hour)),
			InvocationID: handoff.ReplyEventID(opened.Add(time.Hour)),
			Author:       "Sales",
			Timestamp:    opened.Add(time.Hour),
		}
		replyEv.Content = llm.NewContentFromText("Owner answered here.", llm.RoleModel)
		rtEv, err := turnstore.RuntimeEventFromLLM("sales/telegram:shop/chat:2", replyEv.ID, replyEv)
		if err != nil {
			t.Fatalf("RuntimeEventFromLLM: %v", err)
		}
		if _, err := turnstore.NewEventStore(db).AppendSequenced(ctx, "sales/telegram:shop/chat:2", &rtEv); err != nil {
			t.Fatalf("AppendSequenced reply: %v", err)
		}

		replies, err := handoff.NewReplyStore(turnstore.NewTurnStore(db))
		if err != nil {
			t.Fatalf("NewReplyStore: %v", err)
		}

		var isLeader atomic.Bool
		var deliveredMu sync.Mutex
		var delivered []string
		var timedOutSessions []string

		sweeper, err := handoff.NewSweeper(&handoff.SweeperDeps{
			Store:   store,
			Replies: replies,
			LeaderGate: durable.LeaderGateFunc(func(context.Context) (int64, bool, error) {
				if !isLeader.Load() {
					return 0, false, nil
				}
				return 1, true, nil
			}),
			Interval: 30 * time.Second,
			Timeout:  24 * time.Hour,
			Deliver: func(_ context.Context, h *handoff.Handoff, text string) error {
				deliveredMu.Lock()
				delivered = append(delivered, h.SessionID+"|"+text)
				deliveredMu.Unlock()
				return nil
			},
			OnTimedOut: func(_ context.Context, h *handoff.Handoff) {
				deliveredMu.Lock()
				timedOutSessions = append(timedOutSessions, h.SessionID)
				deliveredMu.Unlock()
			},
			Now: time.Now,
		})
		if err != nil {
			t.Fatalf("NewSweeper: %v", err)
		}

		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = sweeper.Run(runCtx)
		}()

		time.Sleep(24*time.Hour + time.Minute)
		synctest.Wait()

		deliveredMu.Lock()
		standbyCount := len(delivered)
		deliveredMu.Unlock()
		if standbyCount != 0 {
			t.Fatalf("standby sweeper released %d handoffs, want 0", standbyCount)
		}

		isLeader.Store(true)
		time.Sleep(35 * time.Second)
		synctest.Wait()

		cancel()
		<-done

		deliveredMu.Lock()
		gotDelivered := append([]string(nil), delivered...)
		gotTimedOut := append([]string(nil), timedOutSessions...)
		deliveredMu.Unlock()

		wantMsg := "sales/telegram:shop/chat:1|" + handoff.DefaultTimeoutMessage
		if len(gotDelivered) != 1 || gotDelivered[0] != wantMsg {
			t.Fatalf("delivered = %v, want [%s]", gotDelivered, wantMsg)
		}
		if len(gotTimedOut) != 1 || gotTimedOut[0] != "sales/telegram:shop/chat:1" {
			t.Fatalf("timedOutSessions = %v", gotTimedOut)
		}

		repliedStillOpen, found, err := store.Get(ctx, "sales/telegram:shop/chat:2")
		if err != nil || !found || !repliedStillOpen.ReleasedAt.IsZero() {
			t.Fatalf("replied handoff should stay open: (%+v, %v, %v)", repliedStillOpen, found, err)
		}

		unack, err := store.ListTimedOutUnacknowledged(ctx)
		if err != nil || len(unack) != 1 || unack[0].SessionID != "sales/telegram:shop/chat:1" || unack[0].ReleaseReason != handoff.ReleaseReasonTimeout {
			t.Fatalf("ListTimedOutUnacknowledged = (%+v, %v)", unack, err)
		}

		acked, err := store.AcknowledgeTimeout(ctx, "sales/telegram:shop/chat:1", time.Now().UTC())
		if err != nil || !acked {
			t.Fatalf("AcknowledgeTimeout = (%v, %v)", acked, err)
		}
		unackAfter, err := store.ListTimedOutUnacknowledged(ctx)
		if err != nil || len(unackAfter) != 0 {
			t.Fatalf("ListTimedOutUnacknowledged after ack = (%+v, %v)", unackAfter, err)
		}
	})
}

func TestHandoffReleaseTimeoutRaceSendsNoticeAtMostOnce(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), handoff.Schema())
	ctx := t.Context()
	opened := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	now := opened.Add(25 * time.Hour)
	sid := "sales/telegram:shop/chat:race"
	if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, agent_id, metadata_json, created_at, updated_at) VALUES (?, 'telegram:1', 'sales', '{}', ?, ?)`,
		sid, sqlite.FormatTime(opened), sqlite.FormatTime(opened)); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	store, err := handoff.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	if err := store.Open(ctx, &handoff.Handoff{
		SessionID: sid, Reason: "help", PrincipalID: "telegram:1", AgentID: "sales",
		Account: "shop", Channel: handoff.ChannelTelegram, ReplyChannelID: "1", OpenedAt: opened,
	}); err != nil {
		t.Fatalf("Open: %v", err)
	}

	var delivered atomic.Int32
	sweeper, err := handoff.NewSweeper(&handoff.SweeperDeps{
		Store:   store,
		Timeout: 24 * time.Hour,
		Deliver: func(context.Context, *handoff.Handoff, string) error {
			delivered.Add(1)
			return nil
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewSweeper: %v", err)
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	var totalReleased atomic.Int32
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			n, err := sweeper.SweepOnce(ctx)
			if err == nil {
				totalReleased.Add(int32(n))
			}
		}()
	}
	close(start)
	wg.Wait()

	if totalReleased.Load() != 1 || delivered.Load() != 1 {
		t.Fatalf("released=%d delivered=%d, want 1 and 1", totalReleased.Load(), delivered.Load())
	}
}

func TestGateTimeoutInvokesHookAndReleaseOperationAcknowledgesTimeout(t *testing.T) {
	db := operationtest.OpenDatabase(t, handoff.Schema())
	ctx := t.Context()
	opened := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	now := opened.Add(25 * time.Hour)
	sid := "sales/telegram:shop/chat:ack-timeout"

	if _, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, agent_id, metadata_json, created_at, updated_at) VALUES (?, 'telegram:9', 'sales', '{}', ?, ?)`,
		sid, sqlite.FormatTime(opened), sqlite.FormatTime(opened)); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	var timedOutSessions []string
	var delivered int
	var changed int
	mod, err := handoff.New(&handoff.ModuleDeps{
		DB:      db,
		Timeout: 24 * time.Hour,
		Now:     func() time.Time { return now },
		Deliver: func(context.Context, *handoff.Handoff, string) error {
			delivered++
			return nil
		},
		ClosedMessage: func(string) string { return "Handed back." },
		OnTimedOut: func(_ context.Context, h *handoff.Handoff) {
			timedOutSessions = append(timedOutSessions, h.SessionID)
		},
		OnChanged: func(context.Context) {
			changed++
		},
	})
	if err != nil {
		t.Fatalf("handoff.New: %v", err)
	}
	if err := mod.Store().Open(ctx, &handoff.Handoff{
		SessionID: sid, Reason: "help", PrincipalID: "telegram:9", AgentID: "sales",
		Account: "shop", Channel: handoff.ChannelTelegram, ReplyChannelID: "9", OpenedAt: opened,
	}); err != nil {
		t.Fatalf("Open: %v", err)
	}

	state, err := mod.Gate().Check(ctx, sid)
	if err != nil || state != handoff.StateExpired {
		t.Fatalf("Gate.Check = (%q, %v), want %q", state, err, handoff.StateExpired)
	}
	if len(timedOutSessions) != 1 || timedOutSessions[0] != sid {
		t.Fatalf("OnTimedOut = %v, want [%s]", timedOutSessions, sid)
	}

	unack, err := mod.Store().ListTimedOutUnacknowledged(ctx)
	if err != nil || len(unack) != 1 || unack[0].SessionID != sid {
		t.Fatalf("ListTimedOutUnacknowledged = (%+v, %v), want 1 item", unack, err)
	}

	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{handoff.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return mod.Bindings() },
	})
	caller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner}
	if _, err := rig.Registry.Invoke(ctx, "handoff.release", &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(fmt.Sprintf(`{"session":%q}`, sid)),
	}); err != nil {
		t.Fatalf("handoff.release acknowledge timeout: %v", err)
	}
	if delivered != 0 {
		t.Fatalf("acknowledging timeout sent %d channel notices, want 0", delivered)
	}
	if changed != 1 {
		t.Fatalf("OnChanged calls = %d, want 1", changed)
	}
	unackAfter, err := mod.Store().ListTimedOutUnacknowledged(ctx)
	if err != nil || len(unackAfter) != 0 {
		t.Fatalf("ListTimedOutUnacknowledged after release = (%+v, %v), want 0", unackAfter, err)
	}
}
