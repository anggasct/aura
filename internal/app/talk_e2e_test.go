package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/talk"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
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
