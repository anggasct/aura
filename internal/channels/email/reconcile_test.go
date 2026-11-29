package email

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestSendToolReconcilerCorrelatesInnerSendIntent(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema())
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
		ID: "sess-1", OwnerID: principal.OwnerID, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	rec, err := NewSendToolReconciler(journal)
	if err != nil {
		t.Fatalf("NewSendToolReconciler: %v", err)
	}

	makeOuter := func(key, session string) *effect.Intent {
		return &effect.Intent{
			SessionID:      session,
			IdempotencyKey: key,
			Provider:       "builtin-tools",
			Operation:      SendToolName,
			RequestJSON:    json.RawMessage(`{"tool_name":"email_send","arguments":{"to":"alice@example.com","subject":"Hello","body":"Hi there"}}`),
		}
	}
	innerKeyFor := func(key, session string) string {
		base := freshKeyPrefix + key
		op := sendOperation{To: "alice@example.com", Subject: freshSubject("Hello"), Body: cleanBody("Hi there")}
		return idempotencyKey(base, session, "|"+op.To+"|"+op.Subject, &op)
	}

	prepOK, err := journal.Prepare(t.Context(), &effect.PrepareRequest{
		SessionID:        "sess-1",
		IdempotencyKey:   innerKeyFor("ok-key", "sess-1"),
		Provider:         ProviderName,
		Operation:        OpSendMessage,
		Classification:   effect.ClassificationEffectful,
		Request:          json.RawMessage(`{}`),
		EventKind:        effect.EventKindChannelRequested,
		AllocateSequence: true,
	})
	if err != nil {
		t.Fatalf("Prepare ok: %v", err)
	}
	startedOK, err := journal.Start(t.Context(), prepOK.ID)
	if err != nil {
		t.Fatalf("Start ok: %v", err)
	}
	if _, err := journal.Succeed(t.Context(), startedOK.ID, startedOK.LeaseToken, json.RawMessage(`{"message_id":"<m1@example.com>"}`)); err != nil {
		t.Fatalf("Succeed ok: %v", err)
	}

	ev, err := rec.Reconcile(t.Context(), makeOuter("ok-key", "sess-1"))
	if err != nil || !ev.Definitive || !ev.Succeeded || string(ev.Receipt) != `{"message_id":"<m1@example.com>"}` {
		t.Fatalf("succeeded inner = %+v, %v", ev, err)
	}

	prepFail, err := journal.Prepare(t.Context(), &effect.PrepareRequest{
		SessionID:        "sess-1",
		IdempotencyKey:   innerKeyFor("fail-key", "sess-1"),
		Provider:         ProviderName,
		Operation:        OpSendMessage,
		Classification:   effect.ClassificationEffectful,
		Request:          json.RawMessage(`{}`),
		EventKind:        effect.EventKindChannelRequested,
		AllocateSequence: true,
	})
	if err != nil {
		t.Fatalf("Prepare fail: %v", err)
	}
	startedFail, err := journal.Start(t.Context(), prepFail.ID)
	if err != nil {
		t.Fatalf("Start fail: %v", err)
	}
	if _, err := journal.Fail(t.Context(), startedFail.ID, startedFail.LeaseToken, string(ErrorCodeDeliveryFailed)); err != nil {
		t.Fatalf("Fail: %v", err)
	}

	ev, err = rec.Reconcile(t.Context(), makeOuter("fail-key", "sess-1"))
	if err != nil || !ev.Definitive || ev.Succeeded || ev.SafeErrorCode != string(ErrorCodeDeliveryFailed) {
		t.Fatalf("failed inner = %+v, %v", ev, err)
	}

	ev, err = rec.Reconcile(t.Context(), makeOuter("missing-key", "sess-1"))
	if err != nil || ev.Definitive {
		t.Fatalf("missing inner = %+v, %v; want non-definitive", ev, err)
	}
}
