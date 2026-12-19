package slack

import (
	"context"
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

	"github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
)

func TestFileDownloadRejectsNonSlackHostsAndProductionLoopback(t *testing.T) {
	prodClient, err := newAPIClient("", nil)
	if err != nil {
		t.Fatalf("newAPIClient(prod): %v", err)
	}
	rejected := []string{
		"https://evil.example/steal-token",
		"https://not-slack.com/files/1",
		"http://127.0.0.1:8080/internal-admin",
		"http://localhost:9000/metadata",
		"https://127.0.0.1/internal",
		"https://user:pass@files.slack.com/file",
		"http://files.slack.com/insecure",
	}
	for _, raw := range rejected {
		if err := prodClient.validateFileTransferURL(raw); err == nil {
			t.Fatalf("prod validateFileTransferURL(%q) = nil, want error", raw)
		}
	}
	allowed := []string{
		"https://files.slack.com/files-pri/T0123-F0123/download/pic.png",
		"https://files.slack-edge.com/T0123/pic.png",
		"https://edge.slack.com/files/upload",
	}
	for _, raw := range allowed {
		if err := prodClient.validateFileTransferURL(raw); err != nil {
			t.Fatalf("prod validateFileTransferURL(%q) = %v, want nil", raw, err)
		}
	}

	var evilHits atomic.Int32
	evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer evilSrv.Close()

	resp, err := prodClient.downloadFile(t.Context(), "xoxb-never-send-to-loopback-in-prod", evilSrv.URL+"/steal")
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !fault.HasCode(err, ErrorCodeAttachmentRejected) {
		t.Fatalf("downloadFile to loopback under prod baseURL err = %v, want %s", err, ErrorCodeAttachmentRejected)
	}
	if evilHits.Load() != 0 {
		t.Fatalf("evil server received %d requests, want 0", evilHits.Load())
	}
}

func TestSpoofedMIMETypeRejectedBySniffing(t *testing.T) {
	h := newSlackTestHarness(t, 0)
	t.Setenv("TEST_SLACK_BOT_SPOOF", "xoxb-test-token-spoof-1234567890")
	t.Setenv("TEST_SLACK_APP_SPOOF", "xapp-test-token-spoof-1234567890")

	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/html-as-png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("<!DOCTYPE html><html><body><script>alert(1)</script></body></html>"))
		case "/elf-as-png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("\x7fELF\x02\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fileSrv.Close()

	cfg := Default()
	cfg.Enabled = true
	cfg.Mode = ModeSocket
	cfg.TeamID = "T01234567"
	cfg.BotTokenRef = mustRef(t, "env://TEST_SLACK_BOT_SPOOF")
	cfg.AppTokenRef = mustRef(t, "env://TEST_SLACK_APP_SPOOF")
	cfg.AllowedUserIDs = []string{"U01234567"}
	cfg.AllowedConversationIDs = []string{"C01234567"}

	adapter, err := New(&Deps{
		Config:     &cfg,
		Effects:    h.effects,
		Sessions:   h.sessions,
		Media:      h.mediaStore,
		APIBaseURL: fileSrv.URL,
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	sink := &recordingSink{}
	adapter.setSink(sink)

	cb := &eventCallback{
		TeamID:  "T01234567",
		EventID: "EvSpoof01",
		Event: &messageEvent{
			Type: "message", Channel: "C01234567", User: "U01234567", Text: "", TS: "30.1",
			Files: []slackFile{
				{ID: "FSPOOF1", Name: "evil.png", MIMEType: "image/png", Size: 66, URLPrivateDownload: fileSrv.URL + "/html-as-png"},
				{ID: "FSPOOF2", Name: "bin.png", MIMEType: "image/png", Size: 16, URLPrivateDownload: fileSrv.URL + "/elf-as-png"},
			},
		},
	}
	if err := adapter.handleEventCallback(t.Context(), cb); err != nil {
		t.Fatalf("handleEventCallback: %v", err)
	}
	if sink.count() != 0 {
		t.Fatalf("spoofed attachments were admitted as %d turns, want 0", sink.count())
	}
}

func TestHTTPModeRetriesIdentityUntilLive(t *testing.T) {
	h := newSlackTestHarness(t, 0)
	t.Setenv("TEST_SLACK_BOT_HTTPR", "xoxb-test-token-httpr-1234567890")
	t.Setenv("TEST_SLACK_SIGN_HTTPR", "test-signing-secret-httpr-1234")

	var authCalls atomic.Int32
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth.test" {
			if authCalls.Add(1) < 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"team_id":"T09876543","user_id":"U0987BOT"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer apiSrv.Close()

	cfg := Default()
	cfg.Enabled = true
	cfg.Mode = ModeHTTP
	cfg.BotTokenRef = mustRef(t, "env://TEST_SLACK_BOT_HTTPR")
	cfg.SigningSecretRef = mustRef(t, "env://TEST_SLACK_SIGN_HTTPR")
	cfg.AllowedUserIDs = []string{"U01234567"}
	cfg.AllowedConversationIDs = []string{"C01234567"}

	adapter, err := New(&Deps{
		Config:     &cfg,
		Effects:    h.effects,
		Sessions:   h.sessions,
		APIBaseURL: apiSrv.URL,
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	adapter.sleepFn = func(ctx context.Context, _ time.Duration) bool {
		return ctx.Err() == nil
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- adapter.Start(ctx, &recordingSink{})
	}()

	deadline := time.After(5 * time.Second)
	for adapter.Health(t.Context()).Status != runtimechannelhost.ChannelHealthy {
		select {
		case <-deadline:
			t.Fatalf("adapter never recovered to healthy; health=%+v calls=%d", adapter.Health(t.Context()), authCalls.Load())
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	if got := adapter.boundTeamID(); got != "T09876543" {
		t.Fatalf("boundTeamID = %q, want T09876543", got)
	}
	cancel()
	<-done
}

func TestSocketBackoffResetsAfterLiveDisconnect(t *testing.T) {
	h := newSlackTestHarness(t, 0)
	t.Setenv("TEST_SLACK_BOT_RST", "xoxb-test-token-rst-1234567890")
	t.Setenv("TEST_SLACK_APP_RST", "xapp-test-token-rst-1234567890")

	var wsConns atomic.Int32
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		wsConns.Add(1)
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"hello"}`))
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"disconnect","reason":"refresh_requested"}`))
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
		}
	}))
	defer apiSrv.Close()

	cfg := Default()
	cfg.Enabled = true
	cfg.Mode = ModeSocket
	cfg.TeamID = "T01234567"
	cfg.BotTokenRef = mustRef(t, "env://TEST_SLACK_BOT_RST")
	cfg.AppTokenRef = mustRef(t, "env://TEST_SLACK_APP_RST")
	cfg.AllowedUserIDs = []string{"U01234567"}

	adapter, err := New(&Deps{
		Config:     &cfg,
		Effects:    h.effects,
		Sessions:   h.sessions,
		APIBaseURL: apiSrv.URL,
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var delaysMu sync.Mutex
	var delays []time.Duration
	ctx, cancel := context.WithCancel(t.Context())
	adapter.sleepFn = func(c context.Context, d time.Duration) bool {
		delaysMu.Lock()
		delays = append(delays, d)
		count := len(delays)
		delaysMu.Unlock()
		if count >= 4 {
			cancel()
			return false
		}
		return c.Err() == nil
	}

	if err := adapter.Start(ctx, &recordingSink{}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	delaysMu.Lock()
	defer delaysMu.Unlock()
	if len(delays) < 4 {
		t.Fatalf("expected at least 4 reconnect sleeps, got %d", len(delays))
	}
	maxAttemptZero := socketBaseBackoff + socketBaseBackoff/2
	for i, d := range delays {
		if d > maxAttemptZero {
			t.Fatalf("disconnect %d delay = %v, exceeds reset attempt-0 bound %v", i, d, maxAttemptZero)
		}
	}
}

type capturingSessionEnsurer struct {
	mu      sync.Mutex
	ownerID string
}

func (c *capturingSessionEnsurer) EnsureSession(_ context.Context, _, ownerID, _ string) error {
	c.mu.Lock()
	c.ownerID = ownerID
	c.mu.Unlock()
	return nil
}

func TestCanonicalPrincipalIDConsistentAcrossSessionAndEnvelope(t *testing.T) {
	h := newSlackTestHarness(t, 0)
	t.Setenv("TEST_SLACK_BOT_PID", "xoxb-test-token-pid-1234567890")
	t.Setenv("TEST_SLACK_APP_PID", "xapp-test-token-pid-1234567890")

	cfg := Default()
	cfg.Enabled = true
	cfg.Mode = ModeSocket
	cfg.TeamID = "T01234567"
	cfg.BotTokenRef = mustRef(t, "env://TEST_SLACK_BOT_PID")
	cfg.AppTokenRef = mustRef(t, "env://TEST_SLACK_APP_PID")
	cfg.AllowedUserIDs = []string{"U01234567"}
	cfg.AllowedConversationIDs = []string{"C01234567"}

	ensurer := &capturingSessionEnsurer{}
	adapter, err := New(&Deps{
		Config:   &cfg,
		Effects:  h.effects,
		Sessions: ensurer,
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	sink := &recordingSink{}
	adapter.setSink(sink)

	cb := &eventCallback{
		TeamID:  "T01234567",
		EventID: "EvCanon01",
		Event:   &messageEvent{Type: "message", Channel: "C01234567", User: "U01234567", Text: "hello", TS: "40.1"},
	}
	if err := adapter.handleEventCallback(t.Context(), cb); err != nil {
		t.Fatalf("handleEventCallback: %v", err)
	}
	env := sink.first()
	if env == nil {
		t.Fatal("expected admitted envelope")
	}
	want := "slack:T01234567:U01234567"
	if env.PrincipalID != want || ensurer.ownerID != want {
		t.Fatalf("principal mismatch: envelope=%q session=%q want=%q", env.PrincipalID, ensurer.ownerID, want)
	}
}

func TestApprovalQueueFailsClosedAndUsesInjectedClock(t *testing.T) {
	mgr, err := newApprovalManager()
	if err != nil {
		t.Fatalf("newApprovalManager: %v", err)
	}
	now := time.Date(2026, 12, 19, 21, 0, 0, 0, time.UTC)
	for i := range approvalMaxPending {
		if _, _, _, err := mgr.issue("apr-"+strconv.Itoa(i), "U01234567", "T01234567", "C01234567", "s", "1.1", "exec", now, now.Add(time.Minute)); err != nil {
			t.Fatalf("issue %d: %v", i, err)
		}
	}
	if _, _, _, err := mgr.issue("overflow", "U01234567", "T01234567", "C01234567", "s", "1.1", "exec", now, now.Add(time.Minute)); !errors.Is(err, approval.ErrUnavailable) {
		t.Fatalf("full active queue err = %v, want approval.ErrUnavailable", err)
	}
	if _, _, _, err := mgr.issue("after-expiry", "U01234567", "T01234567", "C01234567", "s", "1.1", "exec", now.Add(2*time.Minute), now.Add(3*time.Minute)); err != nil {
		t.Fatalf("issue after sweeping expired entries = %v, want nil", err)
	}

	h := newSlackTestHarness(t, 0)
	t.Setenv("TEST_SLACK_BOT_CLK", "xoxb-test-token-clk-1234567890")
	t.Setenv("TEST_SLACK_APP_CLK", "xapp-test-token-clk-1234567890")

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"channel":"C01234567","ts":"1700000300.000100"}`))
	}))
	defer apiSrv.Close()

	cfg := Default()
	cfg.Enabled = true
	cfg.Mode = ModeSocket
	cfg.TeamID = "T01234567"
	cfg.BotTokenRef = mustRef(t, "env://TEST_SLACK_BOT_CLK")
	cfg.AppTokenRef = mustRef(t, "env://TEST_SLACK_APP_CLK")
	cfg.AllowedUserIDs = []string{"U01234567"}

	adapter, err := New(&Deps{
		Config:     &cfg,
		Effects:    h.effects,
		Sessions:   h.sessions,
		APIBaseURL: apiSrv.URL,
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	adapter.clock = func() time.Time { return now.Add(10 * time.Minute) }
	sessionID := "main/slack:owner/C01234567:1.1"
	if err := h.sessions.EnsureSession(t.Context(), sessionID, "slack:T01234567:U01234567", "main"); err != nil {
		t.Fatalf("EnsureSession: %v", err)
	}
	adapter.rememberTarget(sessionID, &replyReference{TeamID: "T01234567", Channel: "C01234567", ThreadTS: "1.1", UserID: "U01234567"})

	_, err = adapter.Decide(t.Context(), &approval.Prompt{
		ToolName:  "shell_exec",
		SessionID: sessionID,
		TurnID:    "turn-clk-1",
		ExpiresAt: now.Add(time.Minute),
	})
	if !errors.Is(err, approval.ErrTimeout) {
		t.Fatalf("Decide with injected clock past expiry err = %v, want approval.ErrTimeout", err)
	}
}
