package telegram

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	kitclarify "github.com/anggasct/aura/internal/channels/kit/clarify"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

func seedTelegramClarificationDB(t *testing.T, runKey string, now time.Time) (*durablesqlite.ClarificationStore, *durablesqlite.ClarificationResolver) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tg-clarify.db")
	sqlitetest.Seed(t, path, durablesqlite.Schema())
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ts := now.UTC().Format(time.RFC3339Nano)
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES (?, 'turn', X'7B7D', 'running', ?, ?)`,
		runKey, ts, ts); err != nil {
		t.Fatalf("insert durable_run: %v", err)
	}
	clock := durabletest.NewManualClock(now)
	rt, err := durablesqlite.New(&durablesqlite.Options{DB: db, Clock: clock})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	store := durablesqlite.NewClarificationStore(db)
	return store, durablesqlite.NewClarificationResolver(db, rt, clock, nil, nil)
}

func TestTelegramClarificationOpenStepCloseAndSecurity(t *testing.T) {
	h := newHarness(t)
	adapter := h.adapter(t, h.cursors)
	now := time.Now().UTC()
	path := filepath.Join(t.TempDir(), "tg-clarify-e2e.db")
	sqlitetest.Seed(t, path, durablesqlite.Schema())
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ts := now.Format(time.RFC3339Nano)
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES ('run-tg-1', 'turn', X'7B7D', 'running', ?, ?)`,
		ts, ts); err != nil {
		t.Fatalf("insert durable_run: %v", err)
	}
	clock := durabletest.NewManualClock(now)
	rt, err := durablesqlite.New(&durablesqlite.Options{DB: db, Clock: clock})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	store := durablesqlite.NewClarificationStore(db)
	resolver := durablesqlite.NewClarificationResolver(db, rt, clock, adapter, adapter)
	adapter.SetClarification(store, resolver)

	qs, err := json.Marshal([]durable.ClarificationQuestion{
		{ID: "q1", Prompt: "Which repo?", Options: []durable.ClarificationOption{{Label: "aura", Recommended: true}, {Label: "vault"}}},
		{ID: "q2", Prompt: "Which checks?", MultiSelect: true, Options: []durable.ClarificationOption{{Label: "tests", Recommended: true}, {Label: "lint"}}},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	tok := "abcdefghijklmnopqrstuvwxyz"
	rec := &durable.PendingClarification{
		TokenID:         tok,
		ClarificationID: "run-tg-1:clrf-0",
		RunKey:          "run-tg-1",
		SignalName:      "clrf-0",
		SessionID:       "sess-tg-1",
		TurnID:          "run-tg-1",
		PersonaID:       "default",
		Channel:         durable.ClarificationChannelTelegram,
		AccountName:     adapter.account.Name,
		OwnerActor:      "42",
		ScopeA:          "100",
		ScopeB:          "0",
		QuestionsJSON:   string(qs),
		State:           durable.ClarificationStateOpening,
		CreatedAt:       now,
		ExpiresAt:       now.Add(15 * time.Minute),
	}
	if err := store.Create(t.Context(), rec); err != nil {
		t.Fatalf("Create: %v", err)
	}
	deliveryCh, deliveryMsgID, err := adapter.OpenPrompt(t.Context(), rec)
	if err != nil || deliveryCh != durable.ClarificationChannelTelegram || deliveryMsgID == "" {
		t.Fatalf("OpenPrompt = %q, %q, %v", deliveryCh, deliveryMsgID, err)
	}
	if err := store.MarkPending(t.Context(), tok, deliveryCh, deliveryMsgID); err != nil {
		t.Fatalf("MarkPending: %v", err)
	}

	sends := h.api.bodies("sendMessage")
	sendText, _ := sends[0]["text"].(string)
	if len(sends) != 1 || !strings.Contains(sendText, "[Question 1/2]") {
		t.Fatalf("unexpected sendMessage: %+v", sends)
	}

	cbSelect, _ := kitclarify.FormatCallback(tok, durable.ClarificationOpSelect, 0, 0)
	adapter.handleCallback(t.Context(), &callbackQuery{
		ID:   "cb-intruder",
		From: &user{ID: 999},
		Data: cbSelect,
		Message: &message{
			MessageID: 1,
			Chat:      chat{ID: 100, Type: chatTypePrivate},
		},
	})
	answers := h.api.bodies("answerCallbackQuery")
	if len(answers) != 1 {
		t.Fatalf("answerCallbackQuery count = %d, want 1", len(answers))
	}
	if _, hasText := answers[0]["text"]; hasText {
		t.Fatalf("intruder ack disclosed text: %+v", answers[0])
	}

	adapter.handleCallback(t.Context(), &callbackQuery{
		ID:   "cb-q1",
		From: &user{ID: 42},
		Data: cbSelect,
		Message: &message{
			MessageID: 1,
			Chat:      chat{ID: 100, Type: chatTypePrivate},
		},
	})
	if h.api.count("editMessageText") != 1 {
		t.Fatalf("editMessageText after q1 = %d, want 1", h.api.count("editMessageText"))
	}

	cbToggle, _ := kitclarify.FormatCallback(tok, durable.ClarificationOpToggle, 1, 0)
	adapter.handleCallback(t.Context(), &callbackQuery{
		ID:   "cb-toggle",
		From: &user{ID: 42},
		Data: cbToggle,
		Message: &message{
			MessageID: 1,
			Chat:      chat{ID: 100, Type: chatTypePrivate},
		},
	})
	cbDone, _ := kitclarify.FormatCallback(tok, durable.ClarificationOpDone, 1, 0)
	adapter.handleCallback(t.Context(), &callbackQuery{
		ID:   "cb-done",
		From: &user{ID: 42},
		Data: cbDone,
		Message: &message{
			MessageID: 1,
			Chat:      chat{ID: 100, Type: chatTypePrivate},
		},
	})

	finalRec, found, err := store.GetByToken(t.Context(), tok)
	if err != nil || !found || finalRec.State != durable.ClarificationStateAnswered || !finalRec.DeliveryClosed {
		t.Fatalf("finalRec = %+v (found=%v, err=%v), want answered + DeliveryClosed=true", finalRec, found, err)
	}

	adapter.handleCallback(t.Context(), &callbackQuery{
		ID:   "cb-dup",
		From: &user{ID: 42},
		Data: cbDone,
		Message: &message{
			MessageID: 1,
			Chat:      chat{ID: 100, Type: chatTypePrivate},
		},
	})
	answers = h.api.bodies("answerCallbackQuery")
	lastAck := answers[len(answers)-1]
	if lastAck["text"] != "This question was already answered" {
		t.Fatalf("double-click toast = %v, want already answered", lastAck["text"])
	}
}

func TestTelegramClarificationFreeTextAndEmptyMediaGuard(t *testing.T) {
	h := newHarness(t)
	adapter := h.adapter(t, h.cursors)
	now := time.Now().UTC()
	store, resolver := seedTelegramClarificationDB(t, "run-tg-ft", now)
	adapter.SetClarification(store, resolver)

	qs, err := json.Marshal([]durable.ClarificationQuestion{
		{ID: "q1", Prompt: "Which repo?", Options: []durable.ClarificationOption{{Label: "aura", Recommended: true}, {Label: "vault"}}},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	tok := "bcdefghijklmnopqrstuvwxyza"
	if err := store.Create(t.Context(), &durable.PendingClarification{
		TokenID:         tok,
		ClarificationID: "run-tg-ft:clrf-0",
		RunKey:          "run-tg-ft",
		SignalName:      "clrf-0",
		SessionID:       "sess-tg-ft",
		TurnID:          "run-tg-ft",
		PersonaID:       "default",
		Channel:         durable.ClarificationChannelTelegram,
		AccountName:     adapter.account.Name,
		OwnerActor:      "42",
		ScopeA:          "100",
		ScopeB:          "0",
		QuestionsJSON:   string(qs),
		State:           durable.ClarificationStatePending,
		CreatedAt:       now,
		ExpiresAt:       now.Add(15 * time.Minute),
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	msg := &message{From: &user{ID: 42}, Chat: chat{ID: 100, Type: chatTypePrivate}}
	env := &runtimeingress.IngressEnvelope{
		ConversationID: "sess-tg-ft",
		PrincipalClass: string(principal.ClassOwner),
	}

	if adapter.clarificationHeld(t.Context(), msg, "   ", env) {
		t.Fatalf("empty/whitespace media text must not resolve clarification")
	}
	forwarded := &message{
		From:          &user{ID: 42},
		Chat:          chat{ID: 100, Type: chatTypePrivate},
		ForwardOrigin: json.RawMessage(`{"type":"user"}`),
	}
	if adapter.clarificationHeld(t.Context(), forwarded, "forwarded answer", env) {
		t.Fatalf("forwarded/relayed message must not resolve clarification")
	}
	stillOpen, _, _ := store.GetByToken(t.Context(), tok)
	if stillOpen.State != durable.ClarificationStatePending {
		t.Fatalf("state after empty text = %s, want pending", stillOpen.State)
	}

	if !adapter.clarificationHeld(t.Context(), msg, "use both repos", env) {
		t.Fatalf("non-empty owner text should resolve clarification")
	}
	resolved, _, _ := store.GetByToken(t.Context(), tok)
	if resolved.State != durable.ClarificationStateFreeText || !strings.Contains(resolved.ResolutionJSON, "use both repos") {
		t.Fatalf("resolved = %+v, want free_text", resolved)
	}
}
