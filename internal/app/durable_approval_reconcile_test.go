package app

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type testApprovalCardCloser func(ctx context.Context, card *durable.ApprovalCard) error

func (f testApprovalCardCloser) CloseCard(ctx context.Context, card *durable.ApprovalCard) error {
	return f(ctx, card)
}

func seedReconcileApprovalCards(t *testing.T, now time.Time) (*durablesqlite.ApprovalCardStore, *durabletest.ManualClock) {
	t.Helper()
	clock := durabletest.NewManualClock(now)
	dbPath := filepath.Join(t.TempDir(), "reconcile-appr.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), durablesqlite.Schema())
	db, err := dbsqlite.Open(t.Context(), dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	rt, err := durablesqlite.New(&durablesqlite.Options{
		DB:           db,
		Logger:       slog.New(slog.DiscardHandler),
		Clock:        clock,
		PollInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	rt.DeclareHandlers("turn")
	if _, err := rt.Start(t.Context(), durable.StartRequest{Handler: "turn", Key: "turn-expired", Payload: []byte(`{}`)}); err != nil {
		t.Fatalf("Start turn-expired: %v", err)
	}
	if _, err := rt.Start(t.Context(), durable.StartRequest{Handler: "turn", Key: "turn-cli", Payload: []byte(`{}`)}); err != nil {
		t.Fatalf("Start turn-cli: %v", err)
	}

	store := durablesqlite.NewApprovalCardStore(db)
	full := "full args"
	if err := store.CreateCard(t.Context(), &durable.ApprovalCard{
		TokenID:           "aaaaaaaaaaaaaaaaaaaaaaaaaa",
		ApprovalID:        durable.FormatApprovalAddr("turn-expired", "appr-call-1-0"),
		RunKey:            "turn-expired",
		SignalName:        "appr-call-1-0",
		SessionID:         "sess-1",
		TurnID:            "turn-expired",
		ToolName:          "exec",
		ToolVersion:       "v1",
		ArgumentsDigest:   strings.Repeat("a", 64),
		Requester:         "owner",
		RequesterClass:    "owner",
		PersonaID:         "main",
		Channel:           durable.ApprovalChannelDiscord,
		AccountName:       "main",
		DeliveryChannel:   "chan-1",
		DeliveryMessageID: "msg-exp",
		CardText:          "Run exec?",
		FullArgumentsText: &full,
		State:             durable.ApprovalCardStatePending,
		CreatedAt:         now,
		ExpiresAt:         now.Add(5 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateCard expired: %v", err)
	}
	if err := store.CreateCard(t.Context(), &durable.ApprovalCard{
		TokenID:           "bbbbbbbbbbbbbbbbbbbbbbbbbb",
		ApprovalID:        durable.FormatApprovalAddr("turn-cli", "appr-call-1-0"),
		RunKey:            "turn-cli",
		SignalName:        "appr-call-1-0",
		SessionID:         "sess-2",
		TurnID:            "turn-cli",
		ToolName:          "exec",
		ToolVersion:       "v1",
		ArgumentsDigest:   strings.Repeat("b", 64),
		Requester:         "owner",
		RequesterClass:    "owner",
		PersonaID:         "main",
		Channel:           durable.ApprovalChannelDiscord,
		AccountName:       "main",
		DeliveryChannel:   "chan-2",
		DeliveryMessageID: "msg-cli",
		DeliveryClosed:    false,
		CardText:          "Run exec?",
		State:             durable.ApprovalCardStateResolved,
		Decision:          durable.ApprovalDecisionApproved,
		ResolvedBy:        "owner",
		CreatedAt:         now,
		ExpiresAt:         now.Add(30 * time.Minute),
		ResolvedAt:        now.Add(time.Minute),
	}); err != nil {
		t.Fatalf("CreateCard cli-resolved: %v", err)
	}
	return store, clock
}

func TestDurableApprovalReconcileClosesOrphansAndUnclosedTerminalCards(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	store, clock := seedReconcileApprovalCards(t, now)

	clock.Advance(10 * time.Minute)
	bridge := newDurableApprovalBridge(store, nil, nil, nil, nil, clock, slog.New(slog.DiscardHandler))
	closed := make(map[string]int)
	bridge.closer = testApprovalCardCloser(func(_ context.Context, card *durable.ApprovalCard) error {
		closed[card.TokenID]++
		return nil
	})
	orphansClosed, unclosedClosed, err := bridge.ReconcileOnce(t.Context())
	if err != nil {
		t.Fatalf("ReconcileOnce: %v", err)
	}
	if orphansClosed != 1 || unclosedClosed != 1 {
		t.Fatalf("ReconcileOnce = (orphans=%d, unclosed=%d), want (1, 1)", orphansClosed, unclosedClosed)
	}
	if closed["aaaaaaaaaaaaaaaaaaaaaaaaaa"] != 1 || closed["bbbbbbbbbbbbbbbbbbbbbbbbbb"] != 1 {
		t.Fatalf("CloseCard calls = %v, want 1 each for orphan and cli cards", closed)
	}

	expCard, found, err := store.GetCardByToken(t.Context(), "aaaaaaaaaaaaaaaaaaaaaaaaaa")
	if err != nil || !found {
		t.Fatalf("GetCardByToken expired: found=%v err=%v", found, err)
	}
	if expCard.State != durable.ApprovalCardStateExpired || expCard.FullArgumentsText != nil || !expCard.DeliveryClosed {
		t.Fatalf("expCard = %+v, want expired, nil full_arguments_text, delivery_closed=true", expCard)
	}

	cliCard, found, err := store.GetCardByToken(t.Context(), "bbbbbbbbbbbbbbbbbbbbbbbbbb")
	if err != nil || !found {
		t.Fatalf("GetCardByToken cli: found=%v err=%v", found, err)
	}
	if !cliCard.DeliveryClosed {
		t.Fatalf("cliCard.DeliveryClosed = false, want true")
	}
}

func TestDurableApprovalReconcileLeavesDeliveryUnclosedWithoutAdapter(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	store, clock := seedReconcileApprovalCards(t, now)

	clock.Advance(10 * time.Minute)
	bridge := newDurableApprovalBridge(store, nil, nil, nil, nil, clock, slog.New(slog.DiscardHandler))
	orphansClosed, unclosedClosed, err := bridge.ReconcileOnce(t.Context())
	if err != nil {
		t.Fatalf("ReconcileOnce: %v", err)
	}
	if orphansClosed != 1 || unclosedClosed != 0 {
		t.Fatalf("ReconcileOnce = (orphans=%d, unclosed=%d), want (1, 0)", orphansClosed, unclosedClosed)
	}

	expCard, found, err := store.GetCardByToken(t.Context(), "aaaaaaaaaaaaaaaaaaaaaaaaaa")
	if err != nil || !found {
		t.Fatalf("GetCardByToken expired: found=%v err=%v", found, err)
	}
	if expCard.State != durable.ApprovalCardStateExpired || expCard.FullArgumentsText != nil || expCard.DeliveryClosed {
		t.Fatalf("expCard = %+v, want expired, nil full_arguments_text, delivery_closed=false", expCard)
	}

	cliCard, found, err := store.GetCardByToken(t.Context(), "bbbbbbbbbbbbbbbbbbbbbbbbbb")
	if err != nil || !found {
		t.Fatalf("GetCardByToken cli: found=%v err=%v", found, err)
	}
	if cliCard.DeliveryClosed {
		t.Fatalf("cliCard.DeliveryClosed = true, want false when no adapter is loaded")
	}
}
