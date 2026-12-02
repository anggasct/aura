package email

import (
	"encoding/json"
	"strings"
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

func TestSendToolEffectMetadataAndRedactedReconcile(t *testing.T) {
	def := SendToolDefinition()
	if def.EffectMetadata == nil {
		t.Fatalf("SendToolDefinition().EffectMetadata is nil")
	}

	t.Run("extracts safe metadata without subject or body and reconciles redacted intent", func(t *testing.T) {
		db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema())
		now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
		if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
			ID: "sess-redacted", OwnerID: principal.OwnerID, CreatedAt: now, UpdatedAt: now,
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

		args := json.RawMessage(`{"to":"  Alice@Example.COM ","subject":"Secret Subject","body":"Confidential body text"}`)
		meta, err := def.EffectMetadata("sess-redacted", "outer-ok", args)
		if err != nil {
			t.Fatalf("EffectMetadata: %v", err)
		}
		if meta["recipient_email"] != "alice@example.com" {
			t.Fatalf("recipient_email = %q, want alice@example.com", meta["recipient_email"])
		}
		if meta["inner_idempotency_key"] == "" {
			t.Fatalf("expected non-empty inner_idempotency_key")
		}
		encodedStored, err := json.Marshal(map[string]string{
			"tool_name":             SendToolName,
			"tool_version":          def.Version,
			"recipient_email":       meta["recipient_email"],
			"inner_idempotency_key": meta["inner_idempotency_key"],
		})
		if err != nil {
			t.Fatalf("marshal stored: %v", err)
		}
		if strings.Contains(string(encodedStored), "Confidential body text") || strings.Contains(string(encodedStored), "Secret Subject") {
			t.Fatalf("stored metadata leaked subject or body: %s", encodedStored)
		}

		prepInner, err := journal.Prepare(t.Context(), &effect.PrepareRequest{
			SessionID:        "sess-redacted",
			IdempotencyKey:   meta["inner_idempotency_key"],
			Provider:         ProviderName,
			Operation:        OpSendMessage,
			Classification:   effect.ClassificationEffectful,
			Request:          json.RawMessage(`{}`),
			EventKind:        effect.EventKindChannelRequested,
			AllocateSequence: true,
		})
		if err != nil {
			t.Fatalf("Prepare inner: %v", err)
		}
		startedInner, err := journal.Start(t.Context(), prepInner.ID)
		if err != nil {
			t.Fatalf("Start inner: %v", err)
		}
		if _, err := journal.Succeed(t.Context(), startedInner.ID, startedInner.LeaseToken, json.RawMessage(`{"message_id":"<redacted@example.com>"}`)); err != nil {
			t.Fatalf("Succeed inner: %v", err)
		}

		ev, err := rec.Reconcile(t.Context(), &effect.Intent{
			SessionID:       "sess-redacted",
			IdempotencyKey:  "outer-ok",
			Provider:        "builtin-tools",
			Operation:       SendToolName,
			RequestJSON:     encodedStored,
			RequestRedacted: true,
		})
		if err != nil || !ev.Definitive || !ev.Succeeded || string(ev.Receipt) != `{"message_id":"<redacted@example.com>"}` {
			t.Fatalf("redacted Reconcile = (%+v, %v)", ev, err)
		}
	})

	t.Run("omits inner_idempotency_key when cleaned body is empty", func(t *testing.T) {
		meta, err := def.EffectMetadata("sess-1", "key-empty-body", json.RawMessage(`{"to":"bob@example.com","subject":"Hi","body":"   \r\n  "}`))
		if err != nil {
			t.Fatalf("EffectMetadata empty body: %v", err)
		}
		if meta["recipient_email"] != "bob@example.com" {
			t.Fatalf("recipient_email = %q, want bob@example.com", meta["recipient_email"])
		}
		if _, hasInner := meta["inner_idempotency_key"]; hasInner {
			t.Fatalf("expected inner_idempotency_key to be omitted when cleaned body is empty, got %q", meta["inner_idempotency_key"])
		}
	})
}
