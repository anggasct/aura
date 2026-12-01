package discord

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	kitclarify "github.com/anggasct/aura/internal/channels/kit/clarify"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type recordedDiscordCall struct {
	method string
	path   string
	body   map[string]any
}

func newDiscordClarifyAdapter(t *testing.T, restURL string) *Adapter {
	t.Helper()
	tokPath := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokPath, []byte("bot-token-test"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}
	tokenRef, err := secret.ParseRef("file://" + tokPath)
	if err != nil {
		t.Fatalf("ParseRef: %v", err)
	}
	a := &Adapter{
		account:    &Account{Name: "main"},
		tokenRef:   tokenRef.Reference(),
		restBase:   restURL,
		httpClient: &http.Client{Timeout: 5 * time.Second},
	}
	return a
}

func TestDiscordClarificationOpenStepCloseAndSecurity(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var calls []recordedDiscordCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		calls = append(calls, recordedDiscordCall{method: r.Method, path: r.URL.Path, body: body})
		mu.Unlock()
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"dmsg-1"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	adapter := newDiscordClarifyAdapter(t, srv.URL)
	now := time.Now().UTC()
	path := filepath.Join(t.TempDir(), "dc-clarify.db")
	sqlitetest.Seed(t, path, durablesqlite.Schema())
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ts := now.Format(time.RFC3339Nano)
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES ('run-dc-1', 'turn', X'7B7D', 'running', ?, ?)`,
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
	tok := "cdefghijklmnopqrstuvwxyzab"
	rec := &durable.PendingClarification{
		TokenID:         tok,
		ClarificationID: "run-dc-1:clrf-0",
		RunKey:          "run-dc-1",
		SignalName:      "clrf-0",
		SessionID:       "sess-dc-1",
		TurnID:          "run-dc-1",
		PersonaID:       "default",
		Channel:         durable.ClarificationChannelDiscord,
		AccountName:     "main",
		OwnerActor:      "owner-dc",
		ScopeA:          "guild-1",
		ScopeB:          "chan-1",
		QuestionsJSON:   string(qs),
		State:           durable.ClarificationStateOpening,
		CreatedAt:       now,
		ExpiresAt:       now.Add(15 * time.Minute),
	}
	if err := store.Create(t.Context(), rec); err != nil {
		t.Fatalf("Create: %v", err)
	}
	deliveryCh, deliveryMsgID, err := adapter.OpenPrompt(t.Context(), rec)
	if err != nil || deliveryCh != durable.ClarificationChannelDiscord || deliveryMsgID != "dmsg-1" {
		t.Fatalf("OpenPrompt = %q, %q, %v", deliveryCh, deliveryMsgID, err)
	}
	if err := store.MarkPending(t.Context(), tok, deliveryCh, deliveryMsgID); err != nil {
		t.Fatalf("MarkPending: %v", err)
	}

	cbSelect, _ := kitclarify.FormatCallback(tok, durable.ClarificationOpSelect, 0, 0)
	adapter.resolveComponentClick(t.Context(), &interactionPayload{
		ID:        "int-intruder",
		Token:     "tok-1",
		Type:      interactionMessageComponent,
		GuildID:   "guild-1",
		ChannelID: "chan-1",
		User:      &userPayload{ID: "intruder"},
		Data:      interactionData{CustomID: cbSelect},
	})
	mid, _, _ := store.GetByToken(t.Context(), tok)
	if mid.CurrentIndex != 0 {
		t.Fatalf("intruder advanced current_index to %d", mid.CurrentIndex)
	}

	adapter.resolveComponentClick(t.Context(), &interactionPayload{
		ID:        "int-q1",
		Token:     "tok-2",
		Type:      interactionMessageComponent,
		GuildID:   "guild-1",
		ChannelID: "chan-1",
		User:      &userPayload{ID: "owner-dc"},
		Data:      interactionData{CustomID: cbSelect},
	})

	cbToggle, _ := kitclarify.FormatCallback(tok, durable.ClarificationOpToggle, 1, 1)
	adapter.resolveComponentClick(t.Context(), &interactionPayload{
		ID:        "int-toggle",
		Token:     "tok-3",
		Type:      interactionMessageComponent,
		GuildID:   "guild-1",
		ChannelID: "chan-1",
		User:      &userPayload{ID: "owner-dc"},
		Data:      interactionData{CustomID: cbToggle},
	})
	cbDone, _ := kitclarify.FormatCallback(tok, durable.ClarificationOpDone, 1, 0)
	adapter.resolveComponentClick(t.Context(), &interactionPayload{
		ID:        "int-done",
		Token:     "tok-4",
		Type:      interactionMessageComponent,
		GuildID:   "guild-1",
		ChannelID: "chan-1",
		User:      &userPayload{ID: "owner-dc"},
		Data:      interactionData{CustomID: cbDone},
	})

	finalRec, found, err := store.GetByToken(t.Context(), tok)
	if err != nil || !found || finalRec.State != durable.ClarificationStateAnswered || !finalRec.DeliveryClosed {
		t.Fatalf("finalRec = %+v (found=%v, err=%v), want answered + DeliveryClosed=true", finalRec, found, err)
	}

	adapter.resolveComponentClick(t.Context(), &interactionPayload{
		ID:        "int-dup",
		Token:     "tok-5",
		Type:      interactionMessageComponent,
		GuildID:   "guild-1",
		ChannelID: "chan-1",
		User:      &userPayload{ID: "owner-dc"},
		Message:   &interactionMessageRef{ID: "dmsg-1", ChannelID: "chan-1"},
		Data:      interactionData{CustomID: cbDone},
	})
	mu.Lock()
	snapshot := append([]recordedDiscordCall(nil), calls...)
	mu.Unlock()
	last := snapshot[len(snapshot)-1]
	if data, _ := last.body["data"].(map[string]any); data["content"] != "This question was already answered" {
		t.Fatalf("double-click ack = %+v, want ephemeral already answered", last.body)
	}
	var sawStalePatch bool
	for _, c := range snapshot {
		if c.method == http.MethodPatch && c.path == "/channels/chan-1/messages/dmsg-1" {
			if comps, ok := c.body["components"].([]any); ok && len(comps) == 0 {
				sawStalePatch = true
			}
		}
	}
	if !sawStalePatch {
		t.Fatalf("expected stale-button PATCH with empty components on double-click")
	}
}

func TestDiscordClarificationFreeTextAndEmptyMediaGuard(t *testing.T) {
	t.Parallel()
	adapter := newDiscordClarifyAdapter(t, "http://127.0.0.1:1")
	now := time.Now().UTC()
	path := filepath.Join(t.TempDir(), "dc-ft.db")
	sqlitetest.Seed(t, path, durablesqlite.Schema())
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ts := now.Format(time.RFC3339Nano)
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES ('run-dc-ft', 'turn', X'7B7D', 'running', ?, ?)`,
		ts, ts); err != nil {
		t.Fatalf("insert durable_run: %v", err)
	}
	clock := durabletest.NewManualClock(now)
	rt, err := durablesqlite.New(&durablesqlite.Options{DB: db, Clock: clock})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	store := durablesqlite.NewClarificationStore(db)
	resolver := durablesqlite.NewClarificationResolver(db, rt, clock, nil, nil)
	adapter.SetClarification(store, resolver)

	qs, err := json.Marshal([]durable.ClarificationQuestion{
		{ID: "q1", Prompt: "Which repo?", Options: []durable.ClarificationOption{{Label: "aura", Recommended: true}, {Label: "vault"}}},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	tok := "defghijklmnopqrstuvwxyzabc"
	if err := store.Create(t.Context(), &durable.PendingClarification{
		TokenID:         tok,
		ClarificationID: "run-dc-ft:clrf-0",
		RunKey:          "run-dc-ft",
		SignalName:      "clrf-0",
		SessionID:       "sess-dc-ft",
		TurnID:          "run-dc-ft",
		PersonaID:       "default",
		Channel:         durable.ClarificationChannelDiscord,
		AccountName:     "main",
		OwnerActor:      "owner-dc",
		ScopeA:          "guild-1",
		ScopeB:          "chan-1",
		QuestionsJSON:   string(qs),
		State:           durable.ClarificationStatePending,
		CreatedAt:       now,
		ExpiresAt:       now.Add(15 * time.Minute),
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	msg := &messagePayload{GuildID: "guild-1", ChannelID: "chan-1", Author: userPayload{ID: "owner-dc"}}
	emptyEnv := &runtimeingress.IngressEnvelope{
		ConversationID: "sess-dc-ft",
		PrincipalClass: string(principal.ClassOwner),
		Parts:          []runtimeingress.InputPart{{Text: "   "}},
	}
	if adapter.clarificationHeld(t.Context(), msg, emptyEnv, "chan-1") {
		t.Fatalf("empty/whitespace media text must not resolve clarification")
	}
	relayedEnv := &runtimeingress.IngressEnvelope{
		ConversationID: "sess-dc-ft",
		PrincipalClass: string(principal.ClassOwner),
		Parts:          []runtimeingress.InputPart{{Text: "forwarded answer", Source: runtimeingress.PartSourceRelayed}},
	}
	if adapter.clarificationHeld(t.Context(), msg, relayedEnv, "chan-1") {
		t.Fatalf("relayed/forwarded message must not resolve clarification")
	}

	textEnv := &runtimeingress.IngressEnvelope{
		ConversationID: "sess-dc-ft",
		PrincipalClass: string(principal.ClassOwner),
		Parts:          []runtimeingress.InputPart{{Text: "target both"}},
	}
	if !adapter.clarificationHeld(t.Context(), msg, textEnv, "chan-1") {
		t.Fatalf("non-empty owner text should resolve clarification")
	}
	resolved, _, _ := store.GetByToken(t.Context(), tok)
	if resolved.State != durable.ClarificationStateFreeText || !strings.Contains(resolved.ResolutionJSON, "target both") {
		t.Fatalf("resolved = %+v, want free_text", resolved)
	}
}
