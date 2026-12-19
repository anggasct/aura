package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/storage"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
)

func TestDeliverPreservesThreadHonors429AndHandlesAmbiguous(t *testing.T) {
	h := newSlackTestHarness(t, 0)
	const botSecret = "xoxb-deliver-canary-99881122"
	t.Setenv("TEST_SLACK_BOT_DELIV", botSecret)
	t.Setenv("TEST_SLACK_APP_DELIV", "xapp-deliver-canary-99881122")

	var postCalls atomic.Int32
	var receivedThreadTS string
	var mode atomic.Int32

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/chat.postMessage":
			n := postCalls.Add(1)
			switch mode.Load() {
			case 1:
				if n == 1 {
					w.Header().Set("Retry-After", "2")
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write([]byte(`{"ok":false,"error":"ratelimited"}`))
					return
				}
			case 2:
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(`bad gateway`))
				return
			}
			var req postMessageRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			receivedThreadTS = req.ThreadTS
			_, _ = w.Write([]byte(`{"ok":true,"channel":"C01234567","ts":"1700000100.000200"}`))
		case "/files.getUploadURLExternal":
			_, _ = w.Write([]byte(`{"ok":true,"upload_url":"http://` + r.Host + `/upload-bin","file_id":"F0123UPLOAD"}`))
		case "/upload-bin":
			w.WriteHeader(http.StatusOK)
		case "/files.completeUploadExternal":
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer apiSrv.Close()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	cfg := Default()
	cfg.Enabled = true
	cfg.Mode = ModeSocket
	cfg.TeamID = "T01234567"
	cfg.BotTokenRef = mustRef(t, "env://TEST_SLACK_BOT_DELIV")
	cfg.AppTokenRef = mustRef(t, "env://TEST_SLACK_APP_DELIV")
	cfg.AllowedUserIDs = []string{"U01234567"}

	adapter, err := New(&Deps{
		Config:     &cfg,
		Effects:    h.effects,
		Sessions:   h.sessions,
		Artifacts:  h.artifactStore,
		APIBaseURL: apiSrv.URL,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var slept []time.Duration
	adapter.sleepFn = func(_ context.Context, d time.Duration) bool {
		slept = append(slept, d)
		return true
	}

	sessionID := "main/slack:owner/C01234567:1700000000.000001"
	if err := h.sessions.EnsureSession(t.Context(), sessionID, "slack:U01234567", "main"); err != nil {
		t.Fatalf("EnsureSession: %v", err)
	}
	replyCtx, err := json.Marshal(replyReference{
		TeamID:   "T01234567",
		Channel:  "C01234567",
		ThreadTS: "1700000000.000001",
		UserID:   "U01234567",
	})
	if err != nil {
		t.Fatalf("json.Marshal(replyReference): %v", err)
	}

	mode.Store(1)
	req := &runtimechannelhost.DeliveryRequest{
		EffectID:       "eff-429-1",
		Channel:        adapter.ChannelName(),
		ConversationID: sessionID,
		ReplyContext:   replyCtx,
		Parts:          []runtimechannelhost.OutputPart{{Text: "threaded reply"}},
	}
	receipt, err := adapter.Deliver(t.Context(), req)
	if err != nil {
		t.Fatalf("Deliver after 429 = %v", err)
	}
	if receipt.ExternalID != "1700000100.000200" {
		t.Fatalf("receipt ExternalID = %q", receipt.ExternalID)
	}
	if receivedThreadTS != "1700000000.000001" {
		t.Fatalf("thread_ts = %q, want 1700000000.000001", receivedThreadTS)
	}
	if len(slept) != 1 || slept[0] != 2*time.Second {
		t.Fatalf("429 retry-after sleep = %v, want [2s]", slept)
	}

	beforeReplay := postCalls.Load()
	receipt2, err := adapter.Deliver(t.Context(), req)
	if err != nil || receipt2.ExternalID != receipt.ExternalID {
		t.Fatalf("idempotent replay failed: receipt=%+v err=%v", receipt2, err)
	}
	if postCalls.Load() != beforeReplay {
		t.Fatalf("idempotent replay re-posted to Slack API")
	}

	artRef, err := h.artifactStore.Put(t.Context(), strings.NewReader("artifact-bytes"), &storage.ArtifactMetadata{
		ID:        "art-slack-upload-1",
		SessionID: sessionID,
		Filename:  "report.txt",
		MediaType: "text/plain",
	})
	if err != nil {
		t.Fatalf("artifact Put: %v", err)
	}
	mode.Store(0)
	fileID, err := adapter.UploadArtifact(t.Context(), sessionID, "upload-key-1", &UploadOperation{
		Channel:    "C01234567",
		ThreadTS:   "1700000000.000001",
		ArtifactID: artRef.ID,
		FileName:   "report.txt",
		Title:      "Report",
	})
	if err != nil || fileID != "F0123UPLOAD" {
		t.Fatalf("UploadArtifact = (%q, %v), want (F0123UPLOAD, nil)", fileID, err)
	}

	mode.Store(2)
	ambigReq := &runtimechannelhost.DeliveryRequest{
		EffectID:       "eff-ambig-1",
		Channel:        adapter.ChannelName(),
		ConversationID: sessionID,
		ReplyContext:   replyCtx,
		Parts:          []runtimechannelhost.OutputPart{{Text: "ambiguous post"}},
	}
	_, err = adapter.Deliver(t.Context(), ambigReq)
	if !errors.Is(err, runtimechannelhost.ErrDeliveryAmbiguous) {
		t.Fatalf("502 error = %v, want ErrDeliveryAmbiguous", err)
	}
	if strings.Contains(logBuf.String(), botSecret) || strings.Contains(err.Error(), botSecret) {
		t.Fatalf("bot secret leaked into logs or errors")
	}
}

func TestApprovalTokensSingleUseScopeBindingAndRace(t *testing.T) {
	h := newSlackTestHarness(t, 0)
	t.Setenv("TEST_SLACK_BOT_APR", "xoxb-approval-canary-55443322")
	t.Setenv("TEST_SLACK_APP_APR", "xapp-approval-canary-55443322")

	var postedBlocksMu sync.Mutex
	var approveVal, rejectVal string
	var updateCalls atomic.Int32
	cardPosted := make(chan struct{}, 1)

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/chat.postMessage":
			var req postMessageRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			for _, b := range req.Blocks {
				if b.Type == "actions" {
					for _, rawElem := range b.Elements {
						m, _ := rawElem.(map[string]any)
						aid, _ := m["action_id"].(string)
						val, _ := m["value"].(string)
						postedBlocksMu.Lock()
						if aid == approvalActionIDPrefix+approvalActionApprove {
							approveVal = val
						}
						if aid == approvalActionIDPrefix+approvalActionReject {
							rejectVal = val
						}
						postedBlocksMu.Unlock()
					}
				}
			}
			select {
			case cardPosted <- struct{}{}:
			default:
			}
			_, _ = w.Write([]byte(`{"ok":true,"channel":"C01234567","ts":"1700000200.000300"}`))
		case "/chat.update":
			updateCalls.Add(1)
			_, _ = w.Write([]byte(`{"ok":true,"channel":"C01234567","ts":"1700000200.000300"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer apiSrv.Close()

	cfg := Default()
	cfg.Enabled = true
	cfg.Mode = ModeSocket
	cfg.TeamID = "T01234567"
	cfg.BotTokenRef = mustRef(t, "env://TEST_SLACK_BOT_APR")
	cfg.AppTokenRef = mustRef(t, "env://TEST_SLACK_APP_APR")
	cfg.AllowedUserIDs = []string{"U01234567", "UOTHER001"}
	cfg.AllowedConversationIDs = []string{"C01234567", "COTHER001"}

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

	sessionID := "main/slack:owner/C01234567:1700000000.000001"
	if err := h.sessions.EnsureSession(t.Context(), sessionID, "slack:U01234567", "main"); err != nil {
		t.Fatalf("EnsureSession: %v", err)
	}
	adapter.rememberTarget(sessionID, &replyReference{
		TeamID:   "T01234567",
		Channel:  "C01234567",
		ThreadTS: "1700000000.000001",
		UserID:   "U01234567",
	})

	type decideResult struct {
		approved bool
		err      error
	}
	decideDone := make(chan decideResult, 1)
	go func() {
		approved, err := adapter.Decide(t.Context(), &approval.Prompt{
			ToolName:  "shell_exec",
			SessionID: sessionID,
			TurnID:    "turn-apr-1",
			Arguments: `{"cmd":"ls"}`,
			ExpiresAt: time.Now().UTC().Add(time.Minute),
		})
		decideDone <- decideResult{approved: approved, err: err}
	}()

	<-cardPosted
	postedBlocksMu.Lock()
	aVal, rVal := approveVal, rejectVal
	postedBlocksMu.Unlock()
	if aVal == "" || rVal == "" {
		t.Fatalf("missing approval button values: approve=%q reject=%q", aVal, rVal)
	}

	mutated := aVal[:len(aVal)-1] + "0"
	if mutated == aVal {
		mutated = aVal[:len(aVal)-1] + "1"
	}
	if err := adapter.handleInteractive(t.Context(), &interactivePayload{
		Type: "block_actions", TriggerID: "trig-mut", Team: interactiveEntity{ID: "T01234567"},
		User: interactiveEntity{ID: "U01234567"}, Channel: interactiveEntity{ID: "C01234567"},
		Actions: []interactiveAction{{ActionID: approvalActionIDPrefix + approvalActionApprove, Value: mutated, ActionTS: "1.1"}},
	}); !fault.HasCode(err, ErrorCodeApprovalRejected) {
		t.Fatalf("mutated token err = %v, want %s", err, ErrorCodeApprovalRejected)
	}

	if err := adapter.handleInteractive(t.Context(), &interactivePayload{
		Type: "block_actions", TriggerID: "trig-wrong-user", Team: interactiveEntity{ID: "T01234567"},
		User: interactiveEntity{ID: "UOTHER001"}, Channel: interactiveEntity{ID: "C01234567"},
		Actions: []interactiveAction{{ActionID: approvalActionIDPrefix + approvalActionApprove, Value: aVal, ActionTS: "1.2"}},
	}); !fault.HasCode(err, ErrorCodeApprovalRejected) {
		t.Fatalf("wrong user err = %v, want %s", err, ErrorCodeApprovalRejected)
	}

	if err := adapter.handleInteractive(t.Context(), &interactivePayload{
		Type: "block_actions", TriggerID: "trig-wrong-conv", Team: interactiveEntity{ID: "T01234567"},
		User: interactiveEntity{ID: "U01234567"}, Channel: interactiveEntity{ID: "COTHER001"},
		Actions: []interactiveAction{{ActionID: approvalActionIDPrefix + approvalActionApprove, Value: aVal, ActionTS: "1.3"}},
	}); !fault.HasCode(err, ErrorCodeApprovalRejected) {
		t.Fatalf("wrong conversation err = %v, want %s", err, ErrorCodeApprovalRejected)
	}

	if err := adapter.handleInteractive(t.Context(), &interactivePayload{
		Type: "block_actions", TriggerID: "trig-wrong-team", Team: interactiveEntity{ID: "T99999999"},
		User: interactiveEntity{ID: "U01234567"}, Channel: interactiveEntity{ID: "C01234567"},
		Actions: []interactiveAction{{ActionID: approvalActionIDPrefix + approvalActionApprove, Value: aVal, ActionTS: "1.4"}},
	}); !fault.HasCode(err, ErrorCodeUnauthorized) {
		t.Fatalf("wrong team err = %v, want %s", err, ErrorCodeUnauthorized)
	}

	var winners atomic.Int32
	var wg sync.WaitGroup
	presses := []struct {
		trigger string
		action  string
		value   string
	}{
		{"trig-race-1", approvalActionApprove, aVal},
		{"trig-race-2", approvalActionReject, rVal},
	}
	for _, p := range presses {
		wg.Go(func() {
			err := adapter.handleInteractive(t.Context(), &interactivePayload{
				Type: "block_actions", TriggerID: p.trigger, Team: interactiveEntity{ID: "T01234567"},
				User: interactiveEntity{ID: "U01234567"}, Channel: interactiveEntity{ID: "C01234567"},
				Message: interactiveMessage{TS: "1700000200.000300"},
				Actions: []interactiveAction{{ActionID: approvalActionIDPrefix + p.action, Value: p.value, ActionTS: "2.0"}},
			})
			if err == nil {
				winners.Add(1)
			}
		})
	}
	wg.Wait()

	if winners.Load() != 1 {
		t.Fatalf("concurrent approval winners = %d, want exactly 1", winners.Load())
	}
	select {
	case res := <-decideDone:
		if res.err != nil {
			t.Fatalf("Decide error = %v", res.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Decide did not complete after winning action")
	}
	if updateCalls.Load() != 1 {
		t.Fatalf("approval card chat.update calls = %d, want 1", updateCalls.Load())
	}
}

func TestApprovalTokenExpiryRejected(t *testing.T) {
	mgr, err := newApprovalManager()
	if err != nil {
		t.Fatalf("newApprovalManager: %v", err)
	}
	now := time.Date(2026, 12, 19, 20, 0, 0, 0, time.UTC)
	_, approveVal, _, err := mgr.issue("apr-1", "U01234567", "T01234567", "C01234567", "sess-1", "1.1", "exec", now, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if _, _, err := mgr.resolve(approveVal, "U01234567", "T01234567", "C01234567", now.Add(2*time.Minute)); !fault.HasCode(err, ErrorCodeApprovalRejected) {
		t.Fatalf("expired token err = %v, want %s", err, ErrorCodeApprovalRejected)
	}
}

var _ effect.Provider = (*Adapter)(nil)
