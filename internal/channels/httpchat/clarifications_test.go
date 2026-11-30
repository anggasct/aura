package httpchat

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type blockingChatHandler struct {
	entered chan struct{}
	release chan struct{}
}

func (b *blockingChatHandler) ServeChat(w http.ResponseWriter, _ *http.Request, _ *Call) {
	close(b.entered)
	<-b.release
	w.WriteHeader(http.StatusOK)
}

func TestHTTPClarificationsEndpointsAuthValidationAndSlotExemption(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "http-clarify.db")
	sqlitetest.Seed(t, path, durablesqlite.Schema())
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Now().UTC()
	ts := now.Format(time.RFC3339Nano)
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES ('run-http-1', 'turn', X'7B7D', 'running', ?, ?)`,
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

	qs, err := json.Marshal([]durable.ClarificationQuestion{
		{ID: "q1", Prompt: "Which repo?", Options: []durable.ClarificationOption{{Label: "aura", Recommended: true}, {Label: "vault"}}},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	tok := "efghijklmnopqrstuvwxyzabcd"
	if err := store.Create(t.Context(), &durable.PendingClarification{
		TokenID:         tok,
		ClarificationID: "run-http-1:clrf-0",
		RunKey:          "run-http-1",
		SignalName:      "clrf-0",
		SessionID:       "sess-http-1",
		TurnID:          "run-http-1",
		PersonaID:       "default",
		Channel:         durable.ClarificationChannelHTTP,
		DeliveryClosed:  true,
		QuestionsJSON:   string(qs),
		State:           durable.ClarificationStatePending,
		CreatedAt:       now,
		ExpiresAt:       now.Add(15 * time.Minute),
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	keys := &memoryKeys{}
	ownerIssued := keys.add(t, principal.ClassOwner, "default")
	trustedIssued := keys.add(t, principal.ClassTrusted, "default")
	ownerRaw := ownerIssued.Plaintext
	trustedRaw := trustedIssued.Plaintext

	blocker := &blockingChatHandler{entered: make(chan struct{}), release: make(chan struct{})}
	handler, err := NewHandler(&Options{
		Keys:                  keys,
		Chat:                  blocker,
		ClarificationStore:    store,
		ClarificationResolver: resolver,
		MaxBodyBytes:          64 * 1024,
		RequestsPerMinute:     100,
		MaxConcurrentPerKey:   1,
		Logger:                slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	reqNonOwner := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/clarifications/"+tok, http.NoBody)
	reqNonOwner.Header.Set("Authorization", "Bearer "+trustedRaw)
	recNonOwner := httptest.NewRecorder()
	handler.ServeHTTP(recNonOwner, reqNonOwner)
	if recNonOwner.Code != http.StatusForbidden {
		t.Fatalf("non-owner GET status = %d, want 403", recNonOwner.Code)
	}

	chatDone := make(chan struct{})
	go func() {
		defer close(chatDone)
		chatReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`))
		chatReq.Header.Set("Authorization", "Bearer "+ownerRaw)
		chatReq.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(httptest.NewRecorder(), chatReq)
	}()
	<-blocker.entered
	defer func() {
		close(blocker.release)
		<-chatDone
	}()

	reqList := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/clarifications?session_id=sess-http-1", http.NoBody)
	reqList.Header.Set("Authorization", "Bearer "+ownerRaw)
	recList := httptest.NewRecorder()
	handler.ServeHTTP(recList, reqList)
	if recList.Code != http.StatusOK || !strings.Contains(recList.Body.String(), tok) {
		t.Fatalf("GET /v1/clarifications while chat slot held = %d %s", recList.Code, recList.Body.String())
	}

	reqBad := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/clarifications/"+tok+"/answer", bytes.NewBufferString(`{"status":"answered","answers":[],"unknown":1}`))
	reqBad.Header.Set("Authorization", "Bearer "+ownerRaw)
	reqBad.Header.Set("Content-Type", "application/json")
	recBad := httptest.NewRecorder()
	handler.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("bad JSON status = %d, want 400", recBad.Code)
	}

	reqAnswer := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/clarifications/"+tok+"/answer", bytes.NewBufferString(`{"status":"answered","answers":[{"id":"q1","selected":["aura"]}]}`))
	reqAnswer.Header.Set("Authorization", "Bearer "+ownerRaw)
	reqAnswer.Header.Set("Content-Type", "application/json")
	recAnswer := httptest.NewRecorder()
	handler.ServeHTTP(recAnswer, reqAnswer)
	if recAnswer.Code != http.StatusOK {
		t.Fatalf("POST answer status = %d %s, want 200", recAnswer.Code, recAnswer.Body.String())
	}

	reqDup := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/clarifications/"+tok+"/answer", bytes.NewBufferString(`{"status":"cancelled"}`))
	reqDup.Header.Set("Authorization", "Bearer "+ownerRaw)
	reqDup.Header.Set("Content-Type", "application/json")
	recDup := httptest.NewRecorder()
	handler.ServeHTTP(recDup, reqDup)
	if recDup.Code != http.StatusConflict {
		t.Fatalf("duplicate answer status = %d, want 409", recDup.Code)
	}

	reqMissing := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/clarifications/doesnotexist", http.NoBody)
	reqMissing.Header.Set("Authorization", "Bearer "+ownerRaw)
	recMissing := httptest.NewRecorder()
	handler.ServeHTTP(recMissing, reqMissing)
	if recMissing.Code != http.StatusNotFound {
		t.Fatalf("missing token status = %d, want 404", recMissing.Code)
	}
}
