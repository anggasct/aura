package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/clarify"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type stubClarifyChannel struct {
	runtimechannelhost.ChannelPort
	name   string
	closed []string
}

func (s *stubClarifyChannel) ChannelName() string { return s.name }
func (s *stubClarifyChannel) SetClarification(durable.ClarificationStore, durable.ClarificationResolver) {
}
func (s *stubClarifyChannel) OpenPrompt(context.Context, *durable.PendingClarification) (deliveryChannel, deliveryMessageID string, err error) {
	return "telegram", "10", nil
}
func (s *stubClarifyChannel) EditPrompt(context.Context, *durable.PendingClarification) error {
	return nil
}
func (s *stubClarifyChannel) ClosePrompt(_ context.Context, rec *durable.PendingClarification) error {
	s.closed = append(s.closed, rec.TokenID)
	return nil
}

func TestDurableClarificationBridgeReconcileAndMissingAdapter(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "reconcile-clarify.db")
	sqlitetest.Seed(t, path, durablesqlite.Schema())
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Now().UTC()
	ts := now.Format(time.RFC3339Nano)
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES ('run-rec-1', 'turn', X'7B7D', 'running', ?, ?)`,
		ts, ts); err != nil {
		t.Fatalf("insert durable_run: %v", err)
	}

	store := durablesqlite.NewClarificationStore(db)
	if err := store.Create(t.Context(), &durable.PendingClarification{
		TokenID:           "fghijklmnopqrstuvwxyzabcde",
		ClarificationID:   "run-rec-1:clrf-0",
		RunKey:            "run-rec-1",
		SignalName:        "clrf-0",
		SessionID:         "sess-rec-1",
		TurnID:            "run-rec-1",
		PersonaID:         "default",
		Channel:           durable.ClarificationChannelTelegram,
		AccountName:       "main",
		DeliveryChannel:   "telegram",
		DeliveryMessageID: "55",
		QuestionsJSON:     `[{"id":"q1","prompt":"Which?","options":[{"label":"a"},{"label":"b"}]}]`,
		State:             durable.ClarificationStatePending,
		CreatedAt:         now,
		ExpiresAt:         now.Add(time.Minute),
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	emptyBridge := newDurableClarificationBridge(nil)
	clock := durabletest.NewManualClock(now.Add(2 * time.Minute))
	rec1 := durablesqlite.NewClarificationReconciler(db, emptyBridge, clock)
	orphans, unclosed, err := rec1.ReconcileOnce(t.Context())
	if err != nil || orphans != 1 || unclosed != 0 {
		t.Fatalf("emptyBridge ReconcileOnce = %d, %d, %v; want 1, 0, nil", orphans, unclosed, err)
	}
	got, _, _ := store.GetByToken(t.Context(), "fghijklmnopqrstuvwxyzabcde")
	if got.State != durable.ClarificationStateExpired || got.DeliveryClosed {
		t.Fatalf("missing adapter must keep DeliveryClosed=false: state=%s closed=%v", got.State, got.DeliveryClosed)
	}

	stub := &stubClarifyChannel{name: "telegram:main"}
	loadedBridge := newDurableClarificationBridge([]runtimechannelhost.ChannelPort{stub})
	rec2 := durablesqlite.NewClarificationReconciler(db, loadedBridge, clock)
	orphans, unclosed, err = rec2.ReconcileOnce(t.Context())
	if err != nil || orphans != 0 || unclosed != 1 {
		t.Fatalf("loadedBridge ReconcileOnce = %d, %d, %v; want 0, 1, nil", orphans, unclosed, err)
	}
	got, _, _ = store.GetByToken(t.Context(), "fghijklmnopqrstuvwxyzabcde")
	if !got.DeliveryClosed || len(stub.closed) != 1 {
		t.Fatalf("loaded adapter should close delivery: closed=%v stub.closed=%v", got.DeliveryClosed, stub.closed)
	}
}

func TestResolveClarificationScopeTelegramTopicsAndDiscordThreads(t *testing.T) {
	t.Parallel()

	tgPrivate, ok := resolveClarificationScope(turn.Origin("telegram:main"), json.RawMessage(`{"chat_id":100,"from_id":42}`))
	if !ok || tgPrivate.Channel != durable.ClarificationChannelTelegram || tgPrivate.AccountName != "main" || tgPrivate.OwnerActor != "42" || tgPrivate.ScopeA != "100" || tgPrivate.ScopeB != "0" {
		t.Fatalf("telegram private = %+v, %v", tgPrivate, ok)
	}

	tgTopic, ok := resolveClarificationScope(turn.Origin("telegram:main"), json.RawMessage(`{"chat_id":-100123,"message_thread_id":777,"from_id":42}`))
	if !ok || tgTopic.ScopeA != "-100123" || tgTopic.ScopeB != "777" {
		t.Fatalf("telegram topic = %+v, %v; want ScopeA=-100123 ScopeB=777", tgTopic, ok)
	}

	dcChan, ok := resolveClarificationScope(turn.Origin("discord:main"), json.RawMessage(`{"guild_id":"g1","channel_id":"c1","author_id":"u1"}`))
	if !ok || dcChan.Channel != durable.ClarificationChannelDiscord || dcChan.ScopeA != "g1" || dcChan.ScopeB != "c1" || dcChan.OwnerActor != "u1" {
		t.Fatalf("discord channel = %+v, %v", dcChan, ok)
	}

	dcThread, ok := resolveClarificationScope(turn.Origin("discord:main"), json.RawMessage(`{"guild_id":"g1","channel_id":"c-parent","thread_id":"t-child","author_id":"u1"}`))
	if !ok || dcThread.ScopeA != "g1" || dcThread.ScopeB != "t-child" {
		t.Fatalf("discord thread = %+v, %v; want ScopeA=g1 ScopeB=t-child", dcThread, ok)
	}

	if _, ok := resolveClarificationScope(turn.Origin("telegram:main"), json.RawMessage(`{"chat_id":-100123,"message_thread_id":777}`)); ok {
		t.Fatal("telegram group without from_id must fail closed")
	}
	if _, ok := resolveClarificationScope(turn.Origin("discord:main"), json.RawMessage(`{"guild_id":"g1","channel_id":"c1"}`)); ok {
		t.Fatal("discord without author_id must fail closed")
	}

	appScope, ok := resolveClarificationScope(turn.OriginApp, nil)
	if !ok || appScope.Channel != durable.ClarificationChannelApp {
		t.Fatalf("OriginApp scope = %+v, %v; want channel=app", appScope, ok)
	}
}

func TestAskQuestionOriginAppEndToEndWithBridge(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "origin-app-bridge.db")
	sqlitetest.Seed(t, path, durablesqlite.Schema())
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Now().UTC()
	ts := now.Format(time.RFC3339Nano)
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES ('run-app-e2e', 'turn', X'7B7D', 'running', ?, ?)`,
		ts, ts); err != nil {
		t.Fatalf("insert durable_run: %v", err)
	}

	clock := durabletest.NewManualClock(now)
	store := durablesqlite.NewClarificationStore(db)
	bridge := newDurableClarificationBridge(nil)
	bridge.appEnabled = true
	bridge.bind(store, nil)

	adapter := clarify.NewAdapter(&clarify.AdapterDeps{
		Store:         store,
		Opener:        bridge,
		Closer:        bridge,
		Clock:         clock,
		ScopeResolver: resolveClarificationScope,
	})

	res, err := adapter.OpenWait(t.Context(), &toolbroker.DurableWaitOpenRequest{
		RunKey:     "run-app-e2e",
		SignalName: "clrf-app-e2e",
		SlotKey:    "call-1",
		OpenedAt:   now,
		Request: &toolbroker.ToolRequest{
			RequestID:      "req-app-e2e",
			TurnID:         "run-app-e2e",
			SessionID:      "sess-app-e2e",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginApp,
			ToolName:       clarify.ToolName,
			ToolVersion:    "v1",
			Arguments:      json.RawMessage(`{"questions":[{"prompt":"Choose layout","options":[{"label":"Compact","description":"Dense rows","recommended":true},{"label":"Cozy"}]}]}`),
		},
	})
	if err != nil || res.Refused || res.TokenID == "" {
		t.Fatalf("OpenWait(OriginApp) = %+v, %v; want success", res, err)
	}

	rec, found, err := store.GetByToken(t.Context(), res.TokenID)
	if err != nil || !found {
		t.Fatalf("GetByToken: found=%v err=%v", found, err)
	}
	if rec.Channel != durable.ClarificationChannelApp || rec.State != durable.ClarificationStatePending {
		t.Fatalf("rec = {Channel:%q State:%q}, want channel=app state=pending", rec.Channel, rec.State)
	}
	deliveries, err := store.ListDeliveries(t.Context(), res.TokenID)
	if err != nil {
		t.Fatalf("ListDeliveries: %v", err)
	}
	if len(deliveries) != 1 || deliveries[0].Surface != durable.ClarificationChannelApp {
		t.Fatalf("deliveries = %+v, want single app delivery", deliveries)
	}
}

func TestDurableClarificationBridgeDiscoversRealTelegramAndDiscordAdapters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "real-adapters-clarify.db")
	sqlitetest.Seed(t, path, Schemas()...)
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	journal, err := effect.NewJournal(db, effect.Options{Logger: slog.New(slog.DiscardHandler), Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	effects, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}

	tg := newOptedInTelegramAdapter(t, db, effects, http.DefaultTransport)
	dc := newOptedInDiscordAdapter(t, db, effects, http.DefaultTransport)

	bridge := newDurableClarificationBridge([]runtimechannelhost.ChannelPort{tg, dc})
	store := durablesqlite.NewClarificationStore(db)
	rt, err := durablesqlite.New(&durablesqlite.Options{DB: db})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	resolver := durablesqlite.NewClarificationResolver(db, rt, durable.RealClock(), bridge, bridge)
	bridge.bind(store, resolver)

	if _, ok := bridge.lookup(&durable.PendingClarification{Channel: durable.ClarificationChannelTelegram, AccountName: "pocket"}); !ok {
		t.Fatal("bridge failed to discover real *telegram.Adapter by ChannelName()")
	}
	if _, ok := bridge.lookup(&durable.PendingClarification{Channel: durable.ClarificationChannelDiscord, AccountName: "home"}); !ok {
		t.Fatal("bridge failed to discover real *discord.Adapter by ChannelName()")
	}
}
