package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestSocketModeAckOnlyAfterDurableAcceptAndReconnects(t *testing.T) {
	h := newSlackTestHarness(t, 0)
	t.Setenv("TEST_SLACK_BOT_SOCK", "xoxb-test-token-sock-1234567890")
	t.Setenv("TEST_SLACK_APP_SOCK", "xapp-test-token-sock-1234567890")

	var ackMu sync.Mutex
	var acks []string
	var wsConnCount atomic.Int32
	ackReceived := make(chan string, 4)

	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		n := wsConnCount.Add(1)
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"hello"}`))
		payload := `{"type":"event_callback","team_id":"T01234567","event_id":"EvSock01","event":{"type":"message","channel":"C01234567","user":"U01234567","text":"socket hello","ts":"10.1"}}`
		if n == 1 {
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"envelope_id":"env-fail-1","type":"events_api","payload":`+payload+`}`))
			time.Sleep(150 * time.Millisecond)
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"disconnect","reason":"refresh_requested"}`))
			return
		}
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"envelope_id":"env-ok-2","type":"events_api","payload":`+payload+`}`))
		for {
			_, raw, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var ack socketAck
			if json.Unmarshal(raw, &ack) == nil && ack.EnvelopeID != "" {
				ackMu.Lock()
				acks = append(acks, ack.EnvelopeID)
				ackMu.Unlock()
				ackReceived <- ack.EnvelopeID
			}
		}
	}))
	defer wsSrv.Close()

	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/auth.test":
			_, _ = w.Write([]byte(`{"ok":true,"team_id":"T01234567","user_id":"U999BOT00"}`))
		case "/apps.connections.open":
			_, _ = w.Write([]byte(`{"ok":true,"url":"` + wsURL + `"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer apiSrv.Close()

	cfg := Default()
	cfg.Enabled = true
	cfg.Mode = ModeSocket
	cfg.TeamID = "T01234567"
	cfg.BotTokenRef = mustRef(t, "env://TEST_SLACK_BOT_SOCK")
	cfg.AppTokenRef = mustRef(t, "env://TEST_SLACK_APP_SOCK")
	cfg.AllowedUserIDs = []string{"U01234567"}
	cfg.AllowedConversationIDs = []string{"C01234567"}

	adapter, err := New(&Deps{
		Config:     &cfg,
		Effects:    h.effects,
		Sessions:   h.sessions,
		Dedupe:     h.dedupe,
		APIBaseURL: apiSrv.URL,
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	adapter.sleepFn = func(ctx context.Context, _ time.Duration) bool {
		return ctx.Err() == nil
	}

	sink := &recordingSink{dedupe: h.dedupe, failErr: errors.New("transient db failure")}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- adapter.Start(ctx, sink)
	}()

	deadline := time.After(5 * time.Second)
	for wsConnCount.Load() < 1 {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for first socket connection")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	time.Sleep(100 * time.Millisecond)
	ackMu.Lock()
	if len(acks) != 0 {
		ackMu.Unlock()
		t.Fatalf("acked envelope before durable accept succeeded: %v", acks)
	}
	ackMu.Unlock()

	sink.mu.Lock()
	sink.failErr = nil
	sink.mu.Unlock()

	select {
	case id := <-ackReceived:
		if id != "env-ok-2" {
			t.Fatalf("acked id = %q, want env-ok-2", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for post-accept ack")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Start returned %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not drain on cancel")
	}
	if sink.count() != 1 {
		t.Fatalf("admitted turns = %d, want 1", sink.count())
	}
}

func TestHTTPEventsAPISignatureChallengeBoundsAndRetries(t *testing.T) {
	h := newSlackTestHarness(t, 0)
	const signSecret = "slack-http-signing-secret-canary-4412"
	t.Setenv("TEST_SLACK_BOT_HTTP", "xoxb-test-token-http-1234567890")
	t.Setenv("TEST_SLACK_SIGN_HTTP", signSecret)

	now := time.Date(2026, 12, 19, 19, 0, 0, 0, time.UTC)
	ts := strconv.FormatInt(now.Unix(), 10)

	cfg := Default()
	cfg.Enabled = true
	cfg.Mode = ModeHTTP
	cfg.TeamID = "T01234567"
	cfg.BotTokenRef = mustRef(t, "env://TEST_SLACK_BOT_HTTP")
	cfg.SigningSecretRef = mustRef(t, "env://TEST_SLACK_SIGN_HTTP")
	cfg.AllowedUserIDs = []string{"U01234567"}
	cfg.AllowedConversationIDs = []string{"C01234567"}
	cfg.MaxBodyBytes = 512

	adapter, err := New(&Deps{
		Config:   &cfg,
		Effects:  h.effects,
		Sessions: h.sessions,
		Dedupe:   h.dedupe,
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	adapter.clock = func() time.Time { return now }
	sink := &recordingSink{dedupe: h.dedupe}
	adapter.setSink(sink)

	handler, err := NewWebhookHandler(adapter)
	if err != nil {
		t.Fatalf("NewWebhookHandler: %v", err)
	}

	t.Run("wrong route returns 404", func(t *testing.T) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/wrong", http.NoBody)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("wrong method returns 405 with Allow header", func(t *testing.T) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, cfg.WebhookRoute, http.NoBody)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodPost {
			t.Fatalf("status=%d Allow=%q, want 405 POST", rec.Code, rec.Header().Get("Allow"))
		}
	})

	t.Run("compressed body rejected before read", func(t *testing.T) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, cfg.WebhookRoute, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Content-Encoding", "gzip")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Fatalf("status = %d, want 415", rec.Code)
		}
	})

	t.Run("oversized body rejected with 413", func(t *testing.T) {
		big := bytes.Repeat([]byte("a"), 1024)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, cfg.WebhookRoute, bytes.NewReader(big))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(headerTimestamp, ts)
		req.Header.Set(headerSignature, ComputeSignature(signSecret, ts, big))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413", rec.Code)
		}
	})

	t.Run("unsigned url verification challenge rejected before parse", func(t *testing.T) {
		body := []byte(`{"type":"url_verification","challenge":"secret-challenge"}`)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, cfg.WebhookRoute, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(headerTimestamp, ts)
		req.Header.Set(headerSignature, "v0="+strings.Repeat("0", 64))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "secret-challenge") {
			t.Fatalf("unsigned challenge leaked in response body")
		}
	})

	t.Run("signed url verification succeeds", func(t *testing.T) {
		body := []byte(`{"type":"url_verification","challenge":"valid-challenge-99"}`)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, cfg.WebhookRoute, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(headerTimestamp, ts)
		req.Header.Set(headerSignature, ComputeSignature(signSecret, ts, body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var out map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out["challenge"] != "valid-challenge-99" {
			t.Fatalf("unexpected challenge body: %s", rec.Body.String())
		}
	})

	t.Run("signed event with retry header dedupes durably", func(t *testing.T) {
		body := []byte(`{"type":"event_callback","team_id":"T01234567","event_id":"EvRetry01","event":{"type":"message","channel":"C01234567","user":"U01234567","text":"retry me","ts":"20.1"}}`)
		for attempt := range 2 {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, cfg.WebhookRoute, bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(headerTimestamp, ts)
			req.Header.Set(headerSignature, ComputeSignature(signSecret, ts, body))
			if attempt > 0 {
				req.Header.Set(headerRetryNum, strconv.Itoa(attempt))
				req.Header.Set(headerRetryReason, "http_timeout")
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("attempt %d status = %d, want 200", attempt, rec.Code)
			}
		}
		if sink.count() != 1 {
			t.Fatalf("admitted turns = %d, want 1", sink.count())
		}
	})
}
