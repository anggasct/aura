package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"iter"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/talk"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/coder/websocket"
)

type e2eTalkTurnSubmitter struct {
	hub       *turn.SessionHub
	mu        sync.Mutex
	submitted []talk.TurnRequest
	cancelled []string
}

func (s *e2eTalkTurnSubmitter) Submit(_ context.Context, req *talk.TurnRequest) (talk.TurnSubmission, error) {
	s.mu.Lock()
	s.submitted = append(s.submitted, *req)
	s.mu.Unlock()

	turnID := "e2e_turn_1"
	d, _ := turn.EncodeModelDelta(turn.ModelDelta{Text: "Hello from Aura Talk Engine.", Index: 1})
	go func() {
		s.hub.Publish(req.OwnerID, &turn.HubFrame{
			Stream:    turn.HubStreamChat,
			Type:      turn.EventKindModelDelta,
			SessionID: req.SessionID,
			TurnID:    turnID,
			Payload:   d,
		})
		s.hub.Publish(req.OwnerID, &turn.HubFrame{
			Stream:    turn.HubStreamChat,
			Type:      turn.EventKindTurnCompleted,
			SessionID: req.SessionID,
			TurnID:    turnID,
		})
	}()
	return talk.TurnSubmission{TurnID: turnID, SessionID: req.SessionID}, nil
}

func (s *e2eTalkTurnSubmitter) Cancel(_ context.Context, sessionID string) (bool, error) {
	s.mu.Lock()
	s.cancelled = append(s.cancelled, sessionID)
	s.mu.Unlock()
	return true, nil
}

func TestAppChannelTalkModeWebSocketE2E(t *testing.T) {
	t.Parallel()

	setupCtx := t.Context()

	tmpDir := t.TempDir()
	db, err := sqlite.Open(setupCtx, filepath.Join(tmpDir, "talk-e2e.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := sqlite.Migrate(setupCtx, db, Migrations()); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}

	ctx, cancel := context.WithTimeout(setupCtx, 30*time.Second)
	defer cancel()

	identity, err := appdevice.LoadOrCreateIdentity(tmpDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	cards := durablesqlite.NewApprovalCardStore(db)
	devStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: cards,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		UnlockVerifier: devStore,
		SettlementHook: devStore,
	})
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	submitter := &e2eTalkTurnSubmitter{hub: hub}

	talkMod, err := talk.New(&talk.ModuleDeps{
		DB:     db,
		Turns:  submitter,
		Hub:    &appTalkHubSubscriber{hub: hub},
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("talk.New: %v", err)
	}
	t.Cleanup(talkMod.Close)

	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = "https://aura.example.com"
	handler, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:           &cfg,
		Identity:         identity,
		Store:            devStore,
		Hub:              hub,
		ApprovalCards:    cards,
		ApprovalResolver: resolver,
		Talk:             newAppTalkServiceAdapter(talkMod.Manager()),
		Logger:           slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("appchannel.NewHandler: %v", err)
	}
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	setupCode, _, err := devStore.CreatePairingCode(ctx, principal.OwnerID, "cli:owner")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	redeemResp := doE2EJSON(t, ts.Client(), http.MethodPost, ts.URL+"/v1/app/pair/redeem", "", map[string]any{
		"setup_code":             setupCode,
		"device_name":            "Pixel Talk",
		"platform":               "android",
		"public_key_alg":         "ed25519",
		"public_key_b64":         base64.StdEncoding.EncodeToString(pub),
		"requested_capabilities": []string{appdevice.CapabilityChat, appdevice.CapabilityVoice},
		"match":                  1,
	})
	if redeemResp.Status != http.StatusAccepted {
		t.Fatalf("pair redeem status=%d body=%s", redeemResp.Status, string(redeemResp.Body))
	}
	var redeemBody struct {
		RequestID string `json:"request_id"`
		PollToken string `json:"poll_token"`
	}
	if err := json.Unmarshal(redeemResp.Body, &redeemBody); err != nil {
		t.Fatalf("unmarshal redeem: %v", err)
	}
	openCards, err := cards.ListOpenCards(ctx, "", 10)
	if err != nil || len(openCards) == 0 {
		t.Fatalf("ListOpenCards: len=%d err=%v", len(openCards), err)
	}
	pairCard := &openCards[0]
	if _, err := resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:         pairCard.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         "cli",
		ResolvedBy:      principal.OwnerID,
		DeviceLabel:     "CLI",
		ArgumentsDigest: pairCard.ArgumentsDigest,
		CheckDigest:     true,
	}); err != nil {
		t.Fatalf("approve pairing: %v", err)
	}
	statusResp := doE2EJSON(t, ts.Client(), http.MethodGet, ts.URL+"/v1/app/pair/status/"+redeemBody.RequestID, redeemBody.PollToken, nil)
	var statusBody struct {
		State      string `json:"state"`
		Credential string `json:"credential"`
	}
	if err := json.Unmarshal(statusResp.Body, &statusBody); err != nil || statusBody.State != "approved" || statusBody.Credential == "" {
		t.Fatalf("pair status=%d body=%s", statusResp.Status, string(statusResp.Body))
	}

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/v1/app/realtime"
	conn, wsResp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + statusBody.Credential}},
	})
	if wsResp != nil && wsResp.Body != nil {
		_ = wsResp.Body.Close()
	}
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}

	sendFrame := func(frameType string, payload any) {
		t.Helper()
		rawPayload, mErr := json.Marshal(payload)
		if mErr != nil {
			t.Fatalf("marshal payload: %v", mErr)
		}
		rawFrame, mErr := json.Marshal(turn.HubFrame{
			Stream:  turn.HubStreamAudio,
			Type:    frameType,
			Payload: rawPayload,
		})
		if mErr != nil {
			t.Fatalf("marshal frame: %v", mErr)
		}
		if wErr := conn.Write(ctx, websocket.MessageText, rawFrame); wErr != nil {
			t.Fatalf("ws write %s: %v", frameType, wErr)
		}
	}

	sendFrame(talk.FrameTypeTalkStart, talk.StartPayload{
		SessionID: "app/main/e2e_talk",
		Mode:      talk.ModeAuto,
		TTSMode:   talk.TTSModeAuto,
	})

	var talkID string
	for talkID == "" {
		_, data, rErr := conn.Read(ctx)
		if rErr != nil {
			t.Fatalf("read talk.started: %v", rErr)
		}
		var fr turn.HubFrame
		if json.Unmarshal(data, &fr) == nil && fr.Stream == turn.HubStreamAudio && fr.Type == talk.FrameTypeTalkStarted {
			var sp talk.StartedPayload
			if err := json.Unmarshal(fr.Payload, &sp); err != nil {
				t.Fatalf("decode talk.started: %v", err)
			}
			if sp.EffectiveSTT != talk.EffectiveDevice || sp.EffectiveTTS != talk.EffectiveDevice {
				t.Fatalf("expected auto device fallback, got %+v", sp)
			}
			talkID = sp.TalkID
		}
	}

	finalTrue := true
	sendFrame(talk.FrameTypeTalkUtterance, talk.UtterancePayload{
		TalkID:       talkID,
		Text:         "Say hello",
		Final:        &finalTrue,
		DeliveryMode: "steer",
	})

	var sawSpeakText, sawAudioEnd bool
	for !sawSpeakText || !sawAudioEnd {
		_, data, rErr := conn.Read(ctx)
		if rErr != nil {
			t.Fatalf("read audio stream: %v", rErr)
		}
		var fr turn.HubFrame
		if json.Unmarshal(data, &fr) != nil || fr.Stream != turn.HubStreamAudio {
			continue
		}
		switch fr.Type {
		case talk.FrameTypeTalkSpeakText:
			var sp talk.SpeakTextPayload
			if json.Unmarshal(fr.Payload, &sp) == nil && strings.Contains(sp.Text, "Hello from Aura Talk Engine.") {
				sawSpeakText = true
			}
		case talk.FrameTypeTalkAudioEnd:
			sawAudioEnd = true
		}
	}

	sendFrame(talk.FrameTypeTalkEnd, talk.EndPayload{TalkID: talkID})
	_ = conn.Close(websocket.StatusNormalClosure, "done")

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(talkMod.Manager().ListSessions(principal.OwnerID)) == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected 0 active talk sessions after talk.end, got %d", len(talkMod.Manager().ListSessions(principal.OwnerID)))
}

type recordingTalkTurnExecutor struct {
	mu       sync.Mutex
	requests []turn.TurnRequest
	done     chan turn.TurnRequest
}

func (e *recordingTalkTurnExecutor) Execute(_ context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	return func(yield func(turn.Event, error) bool) {
		copied := *req
		e.mu.Lock()
		e.requests = append(e.requests, copied)
		e.mu.Unlock()
		select {
		case e.done <- copied:
		default:
		}
		payload, _ := json.Marshal(struct {
			Text string `json:"text"`
		}{Text: "acknowledged"})
		yield(turn.Event{
			Kind:    turn.EventKindMessageCompleted,
			Author:  "assistant",
			Payload: payload,
		}, nil)
	}
}

func TestTalkSubmitMaterializesNativeAppSession(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "talk-native-session.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := sqlite.Migrate(ctx, db, Migrations()); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}

	cfg := appconfig.Default()
	cfg.Agents = &auraagent.Config{Definitions: []auraagent.Persona{{ID: "writer", Name: "Writer", Description: "Writes", Instructions: "Write."}}}
	registry, err := buildAgentRegistry(&cfg)
	if err != nil {
		t.Fatalf("buildAgentRegistry: %v", err)
	}
	personas := &appPersonaLookup{registry: registry}
	exec := &recordingTalkTurnExecutor{done: make(chan turn.TurnRequest, 8)}
	engine, err := runtimeengine.New(&runtimeengine.Deps{
		Events:         turnstore.NewEventStore(db),
		Dedupe:         turnstore.NewDedupeStore(db),
		Executor:       exec,
		Config:         runtimeengine.Default(),
		DefaultAgentID: personas.DefaultAgentID(),
	})
	if err != nil {
		t.Fatalf("runtimeengine.New: %v", err)
	}

	sessions := turnstore.NewSessionService(db)
	turns := turnstore.NewTurnStore(db)
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	sub := &appTalkTurnSubmitter{
		sessions:  sessions,
		turns:     turns,
		submitter: &appTurnSubmitter{engine: engine, hub: hub, logger: slog.New(slog.DiscardHandler)},
		personas:  personas,
		clock:     func() time.Time { return time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC) },
	}

	t.Run("materializes_unsent_native_app_session_with_agent_and_project", func(t *testing.T) {
		nativeID := "writer/app/abcdefghijklmnop2345672345"
		res, err := sub.Submit(ctx, &talk.TurnRequest{
			OwnerID:      principal.OwnerID,
			SessionID:    nativeID,
			AgentID:      "main",
			ProjectID:    "proj_voice_1",
			Text:         "Run diagnostics",
			DeliveryMode: turn.DeliveryModeSteer,
		})
		if err != nil {
			t.Fatalf("Submit native app session: %v", err)
		}
		if res.SessionID != nativeID || res.TurnID == "" {
			t.Fatalf("unexpected submission result: %+v", res)
		}

		stored, err := sessions.Get(ctx, nativeID)
		if err != nil {
			t.Fatalf("sessions.Get(%q): %v", nativeID, err)
		}
		if stored.AgentID != "writer" {
			t.Fatalf("stored.AgentID = %q, want writer", stored.AgentID)
		}
		if stored.OwnerID != principal.OwnerID {
			t.Fatalf("stored.OwnerID = %q, want %q", stored.OwnerID, principal.OwnerID)
		}
		if stored.Origin != string(turn.OriginApp) {
			t.Fatalf("stored.Origin = %q, want %q", stored.Origin, turn.OriginApp)
		}
		if stored.ProjectID != "proj_voice_1" {
			t.Fatalf("stored.ProjectID = %q, want proj_voice_1", stored.ProjectID)
		}

		select {
		case gotReq := <-exec.done:
			if gotReq.AgentID != "writer" {
				t.Fatalf("submitted TurnRequest.AgentID = %q, want writer", gotReq.AgentID)
			}
			if gotReq.ExecutionTarget == nil || gotReq.ExecutionTarget.ProjectID != "proj_voice_1" {
				t.Fatalf("submitted TurnRequest.ExecutionTarget = %+v, want proj_voice_1", gotReq.ExecutionTarget)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for admitted turn execution")
		}
	})

	t.Run("rejects_unknown_agent_in_native_app_session", func(t *testing.T) {
		badAgentID := "nonexistent/app/abcdefghijklmnop2345672345"
		_, err := sub.Submit(ctx, &talk.TurnRequest{
			OwnerID:   principal.OwnerID,
			SessionID: badAgentID,
			Text:      "Hello",
		})
		if !fault.HasCode(err, talk.ErrorCodeInvalidArgument) {
			t.Fatalf("err = %v, want %q", err, talk.ErrorCodeInvalidArgument)
		}
		if _, getErr := sessions.Get(ctx, badAgentID); !errors.Is(getErr, sql.ErrNoRows) && !fault.HasCode(getErr, turnstore.ErrorCodeSessionNotFound) {
			t.Fatalf("expected unknown agent session not to be materialized, got %v", getErr)
		}
	})

	t.Run("rejects_malformed_and_non_native_session_ids", func(t *testing.T) {
		for _, badID := range []string{"main/app/short", "main/telegram/12345"} {
			_, err := sub.Submit(ctx, &talk.TurnRequest{
				OwnerID:   principal.OwnerID,
				SessionID: badID,
				Text:      "Hello",
			})
			if !fault.HasCode(err, talk.ErrorCodeNotFound) {
				t.Fatalf("Submit(%q) err = %v, want %q", badID, err, talk.ErrorCodeNotFound)
			}
		}
	})

	t.Run("rejects_foreign_owner_existing_session", func(t *testing.T) {
		foreignID := "main/app/zyxwvutsrqponmlk7654327654"
		now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
		if err := sessions.Create(ctx, &turn.Session{
			ID:        foreignID,
			OwnerID:   "other-owner",
			AgentID:   "main",
			Origin:    string(turn.OriginApp),
			Metadata:  json.RawMessage(`{}`),
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("seed foreign session: %v", err)
		}
		_, err := sub.Submit(ctx, &talk.TurnRequest{
			OwnerID:   principal.OwnerID,
			SessionID: foreignID,
			Text:      "Hello",
		})
		if !fault.HasCode(err, talk.ErrorCodeForbidden) {
			t.Fatalf("Submit foreign session err = %v, want %q", err, talk.ErrorCodeForbidden)
		}
	})
}
