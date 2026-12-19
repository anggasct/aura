package slack

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/channels/kit/media"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type slackTestHarness struct {
	db            *sql.DB
	artifactRoot  string
	artifactStore storage.ArtifactStore
	mediaStore    *media.ArtifactStore
	dedupe        turnstore.DedupeStore
	sessions      *access.SessionEnsurer
	effects       *effect.Executor
	journal       *effect.Journal
}

func newSlackTestHarness(t *testing.T, quota int64) *slackTestHarness {
	t.Helper()
	dir := t.TempDir()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema(), storage.Schema())
	artifactRoot := filepath.Join(dir, "artifacts")
	if quota <= 0 {
		quota = 10 << 20
	}
	artifactStore := storage.NewArtifactStore(db, artifactRoot, quota)
	mediaStore, err := media.NewArtifactStore(artifactStore)
	if err != nil {
		t.Fatalf("media.NewArtifactStore: %v", err)
	}
	sessions, err := access.NewSessionEnsurer(turnstore.NewSessionService(db))
	if err != nil {
		t.Fatalf("access.NewSessionEnsurer: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{
		Logger: slog.New(slog.DiscardHandler),
		Turns:  turnstore.NewTurnStore(db),
	})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	exec, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}
	return &slackTestHarness{
		db:            db,
		artifactRoot:  artifactRoot,
		artifactStore: artifactStore,
		mediaStore:    mediaStore,
		dedupe:        turnstore.NewDedupeStore(db),
		sessions:      sessions,
		effects:       exec,
		journal:       journal,
	}
}

type recordingSink struct {
	mu      sync.Mutex
	envs    []*runtimeingress.IngressEnvelope
	dedupe  turnstore.DedupeStore
	failErr error
}

func (s *recordingSink) Accept(ctx context.Context, env *runtimeingress.IngressEnvelope) (runtimeingress.TurnRef, error) {
	s.mu.Lock()
	failErr := s.failErr
	s.mu.Unlock()
	if failErr != nil {
		return runtimeingress.TurnRef{}, failErr
	}
	if s.dedupe != nil {
		now := time.Now().UTC()
		turnID := "turn-" + env.ExternalID
		origID, created, err := s.dedupe.Accept(ctx, env.Source, env.ExternalID, now.Add(time.Hour), &turn.Event{
			ID:            "evt-" + env.ExternalID,
			SessionID:     env.ConversationID,
			TurnID:        turnID,
			Kind:          "turn_accepted",
			SchemaVersion: 1,
			Payload:       []byte(`{}`),
			CreatedAt:     now,
		})
		if err != nil {
			return runtimeingress.TurnRef{}, err
		}
		if !created {
			return runtimeingress.TurnRef{TurnID: origID, SessionID: env.ConversationID, Replayed: true}, nil
		}
	}
	s.mu.Lock()
	copied := *env
	s.envs = append(s.envs, &copied)
	s.mu.Unlock()
	return runtimeingress.TurnRef{TurnID: "turn-" + env.ExternalID, SessionID: env.ConversationID}, nil
}

func (s *recordingSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.envs)
}

func (s *recordingSink) first() *runtimeingress.IngressEnvelope {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.envs) == 0 {
		return nil
	}
	return s.envs[0]
}

func TestSocketAndHTTPProduceEquivalentIngress(t *testing.T) {
	h := newSlackTestHarness(t, 0)
	t.Setenv("TEST_SLACK_BOT_EQ", "xoxb-test-token-eq-1234567890")
	t.Setenv("TEST_SLACK_APP_EQ", "xapp-test-token-eq-1234567890")
	t.Setenv("TEST_SLACK_SIGN_EQ", "test-signing-secret-eq-123456")

	now := time.Date(2026, 12, 19, 18, 30, 0, 0, time.UTC)
	eventPayload := []byte(`{"type":"event_callback","team_id":"T01234567","event_id":"Ev0001EQUIV","event":{"type":"message","channel":"C01234567","channel_type":"channel","user":"U01234567","text":"hello slack","ts":"1700000001.000100","thread_ts":"1700000000.000001"}}`)

	socketCfg := Default()
	socketCfg.Enabled = true
	socketCfg.Mode = ModeSocket
	socketCfg.TeamID = "T01234567"
	socketCfg.BotTokenRef = mustRef(t, "env://TEST_SLACK_BOT_EQ")
	socketCfg.AppTokenRef = mustRef(t, "env://TEST_SLACK_APP_EQ")
	socketCfg.AllowedUserIDs = []string{"U01234567"}
	socketCfg.AllowedConversationIDs = []string{"C01234567"}

	socketAdapter, err := New(&Deps{
		Config:   &socketCfg,
		Effects:  h.effects,
		Sessions: h.sessions,
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New(socket): %v", err)
	}
	socketAdapter.clock = func() time.Time { return now }
	socketSink := &recordingSink{}
	socketAdapter.setSink(socketSink)

	if !socketAdapter.processSocketEnvelope(t.Context(), &socketEnvelope{
		EnvelopeID: "env-1",
		Type:       "events_api",
		Payload:    eventPayload,
	}) {
		t.Fatal("processSocketEnvelope returned false, want true")
	}

	httpCfg := Default()
	httpCfg.Enabled = true
	httpCfg.Mode = ModeHTTP
	httpCfg.TeamID = "T01234567"
	httpCfg.BotTokenRef = mustRef(t, "env://TEST_SLACK_BOT_EQ")
	httpCfg.SigningSecretRef = mustRef(t, "env://TEST_SLACK_SIGN_EQ")
	httpCfg.AllowedUserIDs = []string{"U01234567"}
	httpCfg.AllowedConversationIDs = []string{"C01234567"}

	httpAdapter, err := New(&Deps{
		Config:   &httpCfg,
		Effects:  h.effects,
		Sessions: h.sessions,
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New(http): %v", err)
	}
	httpAdapter.clock = func() time.Time { return now }
	httpSink := &recordingSink{}
	httpAdapter.setSink(httpSink)

	handler, err := NewWebhookHandler(httpAdapter)
	if err != nil {
		t.Fatalf("NewWebhookHandler: %v", err)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, httpCfg.WebhookRoute, bytes.NewReader(eventPayload))
	ts := strconv.FormatInt(now.Unix(), 10)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(headerTimestamp, ts)
	req.Header.Set(headerSignature, ComputeSignature("test-signing-secret-eq-123456", ts, eventPayload))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("HTTP status = %d, want 200", rec.Code)
	}

	sEnv := socketSink.first()
	hEnv := httpSink.first()
	if sEnv == nil || hEnv == nil {
		t.Fatalf("missing envelopes: socket=%v http=%v", sEnv, hEnv)
	}
	if sEnv.Source != hEnv.Source ||
		sEnv.ExternalID != hEnv.ExternalID ||
		sEnv.PrincipalID != hEnv.PrincipalID ||
		sEnv.ConversationID != hEnv.ConversationID ||
		string(sEnv.ReplyContext) != string(hEnv.ReplyContext) ||
		len(sEnv.Parts) != len(hEnv.Parts) ||
		sEnv.Parts[0].Text != hEnv.Parts[0].Text {
		t.Fatalf("socket and http envelopes diverged:\nsocket=%+v\nhttp=%+v", sEnv, hEnv)
	}
}

func TestUnauthorizedIdentityOrScopeTriggersNoDownloadOrTurn(t *testing.T) {
	h := newSlackTestHarness(t, 0)
	t.Setenv("TEST_SLACK_BOT_AUTH", "xoxb-test-token-auth-1234567890")
	t.Setenv("TEST_SLACK_APP_AUTH", "xapp-test-token-auth-1234567890")

	var downloadCalls atomic.Int32
	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloadCalls.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("\x89PNG\r\n\x1a\nfake-png-content"))
	}))
	defer fileSrv.Close()

	cfg := Default()
	cfg.Enabled = true
	cfg.Mode = ModeSocket
	cfg.TeamID = "T01234567"
	cfg.BotTokenRef = mustRef(t, "env://TEST_SLACK_BOT_AUTH")
	cfg.AppTokenRef = mustRef(t, "env://TEST_SLACK_APP_AUTH")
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

	deniedCases := []struct {
		name string
		cb   eventCallback
	}{
		{
			name: "wrong team",
			cb: eventCallback{
				TeamID:  "T99999999",
				EventID: "EvDeny1",
				Event: &messageEvent{
					Type: "message", Channel: "C01234567", User: "U01234567", Text: "hi", TS: "1.1",
					Files: []slackFile{{ID: "F1", Name: "pic.png", MIMEType: "image/png", Size: 20, URLPrivateDownload: fileSrv.URL + "/f1"}},
				},
			},
		},
		{
			name: "denied user",
			cb: eventCallback{
				TeamID:  "T01234567",
				EventID: "EvDeny2",
				Event: &messageEvent{
					Type: "message", Channel: "C01234567", User: "U99999999", Text: "hi", TS: "1.2",
					Files: []slackFile{{ID: "F2", Name: "pic.png", MIMEType: "image/png", Size: 20, URLPrivateDownload: fileSrv.URL + "/f2"}},
				},
			},
		},
		{
			name: "denied conversation",
			cb: eventCallback{
				TeamID:  "T01234567",
				EventID: "EvDeny3",
				Event: &messageEvent{
					Type: "message", Channel: "C99999999", User: "U01234567", Text: "hi", TS: "1.3",
					Files: []slackFile{{ID: "F3", Name: "pic.png", MIMEType: "image/png", Size: 20, URLPrivateDownload: fileSrv.URL + "/f3"}},
				},
			},
		},
		{
			name: "bot message ignored",
			cb: eventCallback{
				TeamID:  "T01234567",
				EventID: "EvDeny4",
				Event: &messageEvent{
					Type: "message", BotID: "B12345678", Channel: "C01234567", User: "U01234567", Text: "hi", TS: "1.4",
					Files: []slackFile{{ID: "F4", Name: "pic.png", MIMEType: "image/png", Size: 20, URLPrivateDownload: fileSrv.URL + "/f4"}},
				},
			},
		},
	}

	for _, tc := range deniedCases {
		if err := adapter.handleEventCallback(t.Context(), &tc.cb); err != nil {
			t.Fatalf("%s: handleEventCallback = %v", tc.name, err)
		}
	}
	if downloadCalls.Load() != 0 {
		t.Fatalf("denied events triggered %d file downloads, want 0", downloadCalls.Load())
	}
	if sink.count() != 0 {
		t.Fatalf("denied events admitted %d turns, want 0", sink.count())
	}

	allowed := &eventCallback{
		TeamID:  "T01234567",
		EventID: "EvAllow1",
		Event: &messageEvent{
			Type: "message", Channel: "C01234567", User: "U01234567", Text: "check image", TS: "2.1",
			Files: []slackFile{
				{ID: "FOK", Name: "../evil\x00pic.png", MIMEType: "image/png", Size: 24, URLPrivateDownload: fileSrv.URL + "/ok"},
				{ID: "FBAD", Name: "script.exe", MIMEType: "application/x-msdownload", Size: 24, URLPrivateDownload: fileSrv.URL + "/bad"},
			},
		},
	}
	if err := adapter.handleEventCallback(t.Context(), allowed); err != nil {
		t.Fatalf("allowed handleEventCallback = %v", err)
	}
	if downloadCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 eligible file download, got %d", downloadCalls.Load())
	}
	if sink.count() != 1 {
		t.Fatalf("expected 1 admitted turn, got %d", sink.count())
	}
	env := sink.first()
	if len(env.Parts) != 2 || env.Parts[1].Source != runtimeingress.PartSourceAttachment || len(env.Parts[1].Image) == 0 {
		t.Fatalf("expected text + stored image artifact part, got %+v", env.Parts)
	}
	var summary media.ArtifactSummary
	if err := json.Unmarshal(env.Parts[1].Image, &summary); err != nil {
		t.Fatalf("unmarshal artifact summary: %v", err)
	}
	if summary.Filename != "evilpic.png" {
		t.Fatalf("sanitized filename = %q, want evilpic.png", summary.Filename)
	}
	rc, _, err := h.artifactStore.Open(t.Context(), summary.RefID)
	if err != nil {
		t.Fatalf("artifact not stored: %v", err)
	}
	_, _ = io.ReadAll(rc)
	_ = rc.Close()
}

func TestDurableEventDedupeAcrossConcurrentRetriesAndRestart(t *testing.T) {
	h := newSlackTestHarness(t, 0)
	t.Setenv("TEST_SLACK_BOT_DD", "xoxb-test-token-dd-1234567890")
	t.Setenv("TEST_SLACK_APP_DD", "xapp-test-token-dd-1234567890")

	cfg := Default()
	cfg.Enabled = true
	cfg.Mode = ModeSocket
	cfg.TeamID = "T01234567"
	cfg.BotTokenRef = mustRef(t, "env://TEST_SLACK_BOT_DD")
	cfg.AppTokenRef = mustRef(t, "env://TEST_SLACK_APP_DD")
	cfg.AllowedUserIDs = []string{"U01234567"}
	cfg.AllowedConversationIDs = []string{"C01234567"}

	sink := &recordingSink{dedupe: h.dedupe}
	newAdapter := func() *Adapter {
		a, err := New(&Deps{
			Config:   &cfg,
			Effects:  h.effects,
			Sessions: h.sessions,
			Dedupe:   h.dedupe,
			Logger:   slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		a.setSink(sink)
		return a
	}

	adapter1 := newAdapter()
	cb := &eventCallback{
		TeamID:  "T01234567",
		EventID: "EvConcurrent001",
		Event:   &messageEvent{Type: "message", Channel: "C01234567", User: "U01234567", Text: "once only", TS: "3.1"},
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			_ = adapter1.handleEventCallback(t.Context(), cb)
		})
	}
	wg.Wait()

	adapter2 := newAdapter()
	if err := adapter2.handleEventCallback(t.Context(), cb); err != nil {
		t.Fatalf("post-restart replay: %v", err)
	}
	if sink.count() != 1 {
		t.Fatalf("admitted turns = %d, want exactly 1", sink.count())
	}
}
