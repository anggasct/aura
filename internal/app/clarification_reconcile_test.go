package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
)

type stubClarifyChannel struct {
	runtimechannelhost.ChannelPort
	name   string
	closed []string
}

func (s *stubClarifyChannel) Name() string { return s.name }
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
