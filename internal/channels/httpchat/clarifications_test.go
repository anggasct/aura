package httpchat

import (
	"bytes"
	"context"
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

type clarifyBlockingChatHandler struct {
	entered chan struct{}
	release chan struct{}
}

func (b *clarifyBlockingChatHandler) ServeChat(w http.ResponseWriter, _ *http.Request, _ *Call) {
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

	blocker := &clarifyBlockingChatHandler{entered: make(chan struct{}), release: make(chan struct{})}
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

	reqNonOwnerMissing := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/clarifications/doesnotexist", http.NoBody)
	reqNonOwnerMissing.Header.Set("Authorization", "Bearer "+trustedRaw)
	recNonOwnerMissing := httptest.NewRecorder()
	handler.ServeHTTP(recNonOwnerMissing, reqNonOwnerMissing)
	if recNonOwnerMissing.Code != http.StatusForbidden {
		t.Fatalf("non-owner missing token status = %d, want 403 (zero existence leak)", recNonOwnerMissing.Code)
	}

	reqNonOwnerList := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/clarifications", http.NoBody)
	reqNonOwnerList.Header.Set("Authorization", "Bearer "+trustedRaw)
	recNonOwnerList := httptest.NewRecorder()
	handler.ServeHTTP(recNonOwnerList, reqNonOwnerList)
	if recNonOwnerList.Code != http.StatusForbidden {
		t.Fatalf("non-owner list status = %d, want 403", recNonOwnerList.Code)
	}

	reqNonOwnerAnswer := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/clarifications/doesnotexist/answer", bytes.NewBufferString(`{"status":"cancelled"}`))
	reqNonOwnerAnswer.Header.Set("Authorization", "Bearer "+trustedRaw)
	reqNonOwnerAnswer.Header.Set("Content-Type", "application/json")
	recNonOwnerAnswer := httptest.NewRecorder()
	handler.ServeHTTP(recNonOwnerAnswer, reqNonOwnerAnswer)
	if recNonOwnerAnswer.Code != http.StatusForbidden {
		t.Fatalf("non-owner answer status = %d, want 403 (zero existence leak)", recNonOwnerAnswer.Code)
	}

	reqBadLimit := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/clarifications?limit=101", http.NoBody)
	reqBadLimit.Header.Set("Authorization", "Bearer "+ownerRaw)
	recBadLimit := httptest.NewRecorder()
	handler.ServeHTTP(recBadLimit, reqBadLimit)
	if recBadLimit.Code != http.StatusBadRequest {
		t.Fatalf("limit=101 status = %d, want 400", recBadLimit.Code)
	}
}

type recordingClarificationCloser struct {
	closed []string
}

func (r *recordingClarificationCloser) ClosePrompt(_ context.Context, rec *durable.PendingClarification) error {
	r.closed = append(r.closed, rec.TokenID)
	return nil
}

func TestHTTPClarificationAnswerClosesCrossChannelPromptAndRejectsExpired(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "http-clarify-cross.db")
	sqlitetest.Seed(t, path, durablesqlite.Schema())
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Now().UTC()
	ts := now.Format(time.RFC3339Nano)
	for _, runKey := range []string{"run-cross-1", "run-expired-1"} {
		if _, err := db.ExecContext(t.Context(),
			`INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES (?, 'turn', X'7B7D', 'running', ?, ?)`,
			runKey, ts, ts); err != nil {
			t.Fatalf("insert durable_run %s: %v", runKey, err)
		}
	}
	clock := durabletest.NewManualClock(now)
	rt, err := durablesqlite.New(&durablesqlite.Options{DB: db, Clock: clock})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	store := durablesqlite.NewClarificationStore(db)
	closer := &recordingClarificationCloser{}
	resolver := durablesqlite.NewClarificationResolver(db, rt, clock, nil, closer)

	qs, err := json.Marshal([]durable.ClarificationQuestion{
		{ID: "q1", Prompt: "Which env?", Options: []durable.ClarificationOption{{Label: "staging", Recommended: true}, {Label: "prod"}}},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	crossTok := "cdefghijklmnopqrstuvwxyzab"
	if err := store.Create(t.Context(), &durable.PendingClarification{
		TokenID:           crossTok,
		ClarificationID:   "run-cross-1:clrf-0",
		RunKey:            "run-cross-1",
		SignalName:        "clrf-0",
		SessionID:         "sess-cross-1",
		TurnID:            "run-cross-1",
		PersonaID:         "default",
		Channel:           durable.ClarificationChannelTelegram,
		AccountName:       "main",
		DeliveryChannel:   "telegram",
		DeliveryMessageID: "77",
		QuestionsJSON:     string(qs),
		State:             durable.ClarificationStatePending,
		CreatedAt:         now,
		ExpiresAt:         now.Add(15 * time.Minute),
	}); err != nil {
		t.Fatalf("Create cross: %v", err)
	}

	expiredTok := "defghijklmnopqrstuvwxyzabc"
	if err := store.Create(t.Context(), &durable.PendingClarification{
		TokenID:         expiredTok,
		ClarificationID: "run-expired-1:clrf-0",
		RunKey:          "run-expired-1",
		SignalName:      "clrf-0",
		SessionID:       "sess-expired-1",
		TurnID:          "run-expired-1",
		PersonaID:       "default",
		Channel:         durable.ClarificationChannelHTTP,
		DeliveryClosed:  true,
		QuestionsJSON:   string(qs),
		State:           durable.ClarificationStatePending,
		CreatedAt:       now.Add(-20 * time.Minute),
		ExpiresAt:       now.Add(-5 * time.Minute),
	}); err != nil {
		t.Fatalf("Create expired: %v", err)
	}

	keys := &memoryKeys{}
	ownerRaw := keys.add(t, principal.ClassOwner, "default").Plaintext
	handler, err := NewHandler(&Options{
		Keys:                  keys,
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

	reqAns := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/clarifications/"+crossTok+"/answer", bytes.NewBufferString(`{"status":"answered","answers":[{"id":"q1","selected":["staging"]}]}`))
	reqAns.Header.Set("Authorization", "Bearer "+ownerRaw)
	reqAns.Header.Set("Content-Type", "application/json")
	recAns := httptest.NewRecorder()
	handler.ServeHTTP(recAns, reqAns)
	if recAns.Code != http.StatusOK {
		t.Fatalf("cross-channel answer status = %d %s, want 200", recAns.Code, recAns.Body.String())
	}
	if len(closer.closed) != 1 || closer.closed[0] != crossTok {
		t.Fatalf("post-commit ClosePrompt calls = %v, want [%s]", closer.closed, crossTok)
	}

	reqExp := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/clarifications/"+expiredTok+"/answer", bytes.NewBufferString(`{"status":"answered","answers":[{"id":"q1","selected":["staging"]}]}`))
	reqExp.Header.Set("Authorization", "Bearer "+ownerRaw)
	reqExp.Header.Set("Content-Type", "application/json")
	recExp := httptest.NewRecorder()
	handler.ServeHTTP(recExp, reqExp)
	if recExp.Code != http.StatusConflict || !strings.Contains(recExp.Body.String(), "clarification_expired") {
		t.Fatalf("expired answer = %d %s, want 409 clarification_expired", recExp.Code, recExp.Body.String())
	}
}

func TestHTTPClarificationsBodyCapsMediaTypeTrailingJSONAndRateLimit(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "http-clarify-limits.db")
	sqlitetest.Seed(t, path, durablesqlite.Schema())
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Now().UTC()
	clock := durabletest.NewManualClock(now)
	rt, err := durablesqlite.New(&durablesqlite.Options{DB: db, Clock: clock})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	store := durablesqlite.NewClarificationStore(db)
	resolver := durablesqlite.NewClarificationResolver(db, rt, clock, nil, nil)

	keys := &memoryKeys{}
	ownerRaw := keys.add(t, principal.ClassOwner, "default").Plaintext

	handler, err := NewHandler(&Options{
		Keys:                  keys,
		ClarificationStore:    store,
		ClarificationResolver: resolver,
		MaxBodyBytes:          64,
		RequestsPerMinute:     10,
		MaxConcurrentPerKey:   1,
		Logger:                slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	reqMedia := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/clarifications/cdefghijklmnopqrstuvwxyzab/answer", bytes.NewBufferString(`{"status":"cancelled"}`))
	reqMedia.Header.Set("Authorization", "Bearer "+ownerRaw)
	reqMedia.Header.Set("Content-Type", "text/plain")
	recMedia := httptest.NewRecorder()
	handler.ServeHTTP(recMedia, reqMedia)
	if recMedia.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain status = %d, want 415", recMedia.Code)
	}

	reqBig := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/clarifications/cdefghijklmnopqrstuvwxyzab/answer", bytes.NewBufferString(`{"status":"free_text","free_text":"`+strings.Repeat("a", 200)+`"}`))
	reqBig.Header.Set("Authorization", "Bearer "+ownerRaw)
	reqBig.Header.Set("Content-Type", "application/json")
	recBig := httptest.NewRecorder()
	handler.ServeHTTP(recBig, reqBig)
	if recBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413", recBig.Code)
	}

	reqTrailing := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/clarifications/cdefghijklmnopqrstuvwxyzab/answer", bytes.NewBufferString(`{"status":"cancelled"}{"extra":1}`))
	reqTrailing.Header.Set("Authorization", "Bearer "+ownerRaw)
	reqTrailing.Header.Set("Content-Type", "application/json")
	recTrailing := httptest.NewRecorder()
	handler.ServeHTTP(recTrailing, reqTrailing)
	if recTrailing.Code != http.StatusBadRequest {
		t.Fatalf("trailing JSON status = %d, want 400", recTrailing.Code)
	}

	tightHandler, err := NewHandler(&Options{
		Keys:                  keys,
		ClarificationStore:    store,
		ClarificationResolver: resolver,
		MaxBodyBytes:          1024,
		RequestsPerMinute:     1,
		MaxConcurrentPerKey:   1,
		Logger:                slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewHandler tight: %v", err)
	}
	for i := range 2 {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/clarifications", http.NoBody)
		req.Header.Set("Authorization", "Bearer "+ownerRaw)
		rec := httptest.NewRecorder()
		tightHandler.ServeHTTP(rec, req)
		if i == 0 && rec.Code != http.StatusOK {
			t.Fatalf("first request status = %d, want 200", rec.Code)
		}
		if i == 1 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("second request status = %d, want 429", rec.Code)
		}
	}
}
