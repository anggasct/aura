package app

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/canvas"
	"github.com/anggasct/aura/internal/modules/devices"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/relayproto"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/coder/websocket"
)

type e2eTurnSubmitter struct {
	mu      sync.Mutex
	submits []turn.TurnRequest
}

func (s *e2eTurnSubmitter) Submit(_ context.Context, req *turn.TurnRequest) (appchannel.SubmitResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.submits = append(s.submits, *req)
	return appchannel.SubmitResult{TurnID: "turn_e2e_1"}, nil
}

func (s *e2eTurnSubmitter) Cancel(context.Context, string) (bool, error) {
	return true, nil
}

func (s *e2eTurnSubmitter) HasActiveTurn(context.Context, string) (bool, error) {
	return false, nil
}

type e2ePersonaLookup struct{}

func (e2ePersonaLookup) HasAgent(id string) bool { return id == "main" }
func (e2ePersonaLookup) DefaultAgentID() string  { return "main" }
func (e2ePersonaLookup) ListPersonas() []appchannel.PersonaSummary {
	return []appchannel.PersonaSummary{{
		ID:          "main",
		Name:        "Aura",
		Description: "Default assistant",
		IsDefault:   true,
		ModelRoute:  "primary",
	}}
}

type e2eFailingPushSender struct {
	mu    sync.Mutex
	calls int
}

func (s *e2eFailingPushSender) Send(context.Context, *appdevice.Device, *appdevice.PushWakeupPayload) error {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return &appdevice.PushSendError{
		Kind:    appdevice.PushErrorTransient,
		Code:    "temp_outage",
		Message: "temporary push outage",
	}
}

type e2eRecordingPushSender struct {
	mu       sync.Mutex
	messages []*appdevice.PushWakeupPayload
}

func (s *e2eRecordingPushSender) Send(_ context.Context, _ *appdevice.Device, msg *appdevice.PushWakeupPayload) error {
	s.mu.Lock()
	s.messages = append(s.messages, msg)
	s.mu.Unlock()
	return nil
}

type e2eJSONResponse struct {
	Status int
	Body   []byte
}

func doE2EJSON(t *testing.T, client *http.Client, method, url, bearer string, payload any) e2eJSONResponse {
	t.Helper()
	var bodyReader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s %s: %v", method, url, err)
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, url, bodyReader)
	if err != nil {
		t.Fatalf("NewRequest %s %s: %v", method, url, err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body %s %s: %v", method, url, err)
	}
	return e2eJSONResponse{Status: resp.StatusCode, Body: data}
}

func invokeDeviceOpE2E(t *testing.T, reg *operation.Registry, opID string, input any) operation.Result {
	t.Helper()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatalf("marshal %s: %v", opID, err)
	}
	res, err := reg.Invoke(t.Context(), opID, &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceCLI,
			PrincipalID: principal.OwnerID,
			Class:       principal.ClassOwner,
			Direct:      true,
		},
		Input: raw,
	})
	if err != nil {
		t.Fatalf("invoke %s: %v", opID, err)
	}
	return res
}

func TestAppAPIEndToEndLifecycle(t *testing.T) {
	t.Parallel()
	clock := durabletest.NewManualClock(time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC))
	db := sqlitetest.OpenMigrated(t, Schemas()...)

	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	cards := durablesqlite.NewApprovalCardStore(db)
	clarStore := durablesqlite.NewClarificationStore(db)
	hub := turn.NewSessionHub(turn.SessionHubOptions{Clock: clock.Now})
	pushSender := &e2eRecordingPushSender{}

	var handler *appchannel.Handler
	appStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: cards,
		Clock:         clock.Now,
		OnDeviceRevoked: func(deviceID string) {
			if handler != nil {
				handler.CloseDeviceConnections(deviceID)
			}
		},
	})
	pushDisp := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:     db,
		Store:  appStore,
		Sender: pushSender,
		Clock:  clock.Now,
		Logger: slog.New(slog.DiscardHandler),
	})
	approvalBridge := &durableApprovalBridge{
		store:      cards,
		clock:      clock,
		logger:     slog.New(slog.DiscardHandler),
		appEnabled: true,
		hub:        hub,
		push:       pushDisp,
	}
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clock,
		Closer:         approvalBridge,
		UnlockVerifier: appStore,
		SettlementHook: appStore,
	})
	approvalBridge.resolver = resolver

	clarBridge := &durableClarificationBridge{
		store:      clarStore,
		appEnabled: true,
		hub:        hub,
		push:       pushDisp,
	}
	clarResolver := durablesqlite.NewClarificationResolver(db, nil, clock, clarBridge, clarBridge)

	sessionSvc := turnstore.NewSessionService(db)
	eventSvc := turnstore.NewTurnStore(db)
	sessAdapter := &appSessionStoreAdapter{db: db, ss: sessionSvc, ts: eventSvc}
	submitter := &e2eTurnSubmitter{}

	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = "https://aura.example.com"
	handler, err = appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:                &cfg,
		Identity:              identity,
		Store:                 appStore,
		Sessions:              sessAdapter,
		Turns:                 submitter,
		Personas:              e2ePersonaLookup{},
		Hub:                   hub,
		ApprovalCards:         cards,
		ApprovalResolver:      resolver,
		ClarificationStore:    clarStore,
		ClarificationResolver: clarResolver,
		OnPairingOpened: func(ctx context.Context, card *durable.ApprovalCard) {
			approvalBridge.NotifyExternalCardOpened(ctx, card)
		},
		Clock:  clock.Now,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	devicesMod, err := devices.New(&devices.ModuleDeps{
		Store:            appStore,
		Identity:         identity,
		ApprovalCards:    cards,
		ApprovalResolver: resolver,
		Status:           buildAppDevicesStatus(&cfg),
		ActiveWSCount:    handler.ActiveWSCount,
		OnGrantOpened: func(ctx context.Context, card *durable.ApprovalCard) {
			approvalBridge.NotifyExternalCardOpened(ctx, card)
		},
		Clock: clock.Now,
	})
	if err != nil {
		t.Fatalf("devices.New: %v", err)
	}
	devicesOpRig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{devices.Catalog(), devices.WebCatalog(), devices.SetupCatalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return devicesMod.Bindings() },
	})
	devicesReg := devicesOpRig.Registry

	ts := httptest.NewServer(handler)
	defer ts.Close()
	client := ts.Client()

	pairOut := invokeDeviceOpE2E(t, devicesReg, "devices.pair", map[string]any{"qr": true})
	var pairData struct {
		Code string `json:"code"`
		URI  string `json:"uri"`
	}
	if err := json.Unmarshal(pairOut.Data, &pairData); err != nil {
		t.Fatalf("unmarshal pair: %v", err)
	}

	unlockPub, unlockPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	redeemResp := doE2EJSON(t, client, http.MethodPost, ts.URL+"/v1/app/pair/redeem", "", map[string]any{
		"setup_code":             pairData.Code,
		"device_name":            "iPhone 16",
		"platform":               "ios",
		"public_key_alg":         "ed25519",
		"public_key_b64":         base64.StdEncoding.EncodeToString(unlockPub),
		"requested_capabilities": []string{"chat", "approvals"},
		"match":                  1,
	})
	if redeemResp.Status != http.StatusAccepted {
		t.Fatalf("redeem status = %d, body = %s", redeemResp.Status, redeemResp.Body)
	}
	var redeemBody struct {
		RequestID string `json:"request_id"`
		PollToken string `json:"poll_token"`
	}
	if err := json.Unmarshal(redeemResp.Body, &redeemBody); err != nil {
		t.Fatalf("unmarshal redeem: %v", err)
	}

	openCards, err := cards.ListOpenCards(t.Context(), "", 10)
	if err != nil || len(openCards) == 0 {
		t.Fatalf("ListOpenCards pairing: len=%d err=%v", len(openCards), err)
	}
	pairCard := &openCards[0]
	if _, err := resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
		TokenID:         pairCard.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         "cli",
		ResolvedBy:      principal.OwnerID,
		DeviceLabel:     "CLI",
		ArgumentsDigest: pairCard.ArgumentsDigest,
		CheckDigest:     true,
	}); err != nil {
		t.Fatalf("approve pairing card: %v", err)
	}

	pollResp := doE2EJSON(t, client, http.MethodGet, ts.URL+"/v1/app/pair/status/"+redeemBody.RequestID, redeemBody.PollToken, nil)
	if pollResp.Status != http.StatusOK {
		t.Fatalf("poll status = %d, body = %s", pollResp.Status, pollResp.Body)
	}
	var pollBody struct {
		State      string `json:"state"`
		DeviceID   string `json:"device_id"`
		Credential string `json:"credential"`
	}
	if err := json.Unmarshal(pollResp.Body, &pollBody); err != nil {
		t.Fatalf("unmarshal poll: %v", err)
	}
	if pollBody.State != "approved" || pollBody.DeviceID == "" || pollBody.Credential == "" {
		t.Fatalf("unexpected poll response: %+v", pollBody)
	}

	pollResp2 := doE2EJSON(t, client, http.MethodGet, ts.URL+"/v1/app/pair/status/"+redeemBody.RequestID, redeemBody.PollToken, nil)
	if pollResp2.Status != http.StatusGone {
		t.Fatalf("second poll status = %d, want 410 (body=%s)", pollResp2.Status, pollResp2.Body)
	}

	grantOut := invokeDeviceOpE2E(t, devicesReg, "devices.grant", map[string]any{
		"id":           pollBody.DeviceID,
		"capabilities": "chat,approvals,voice",
	})
	var grantData struct {
		ApprovalTokenID string `json:"approval_token_id"`
	}
	if err := json.Unmarshal(grantOut.Data, &grantData); err != nil {
		t.Fatalf("unmarshal grant: %v", err)
	}

	grantCard, found, err := cards.GetCardByToken(t.Context(), grantData.ApprovalTokenID)
	if err != nil || !found {
		t.Fatalf("GetCardByToken grant: found=%v err=%v", found, err)
	}

	noProofResp := doE2EJSON(t, client, http.MethodPost, ts.URL+"/v1/app/approvals/"+grantCard.TokenID+"/resolve", pollBody.Credential, map[string]any{
		"action":           "approve",
		"arguments_digest": grantCard.ArgumentsDigest,
	})
	if noProofResp.Status != http.StatusForbidden {
		t.Fatalf("resolve without unlock proof = %d, want 403 (body=%s)", noProofResp.Status, noProofResp.Body)
	}

	chalResp := doE2EJSON(t, client, http.MethodPost, ts.URL+"/v1/app/approvals/"+grantCard.TokenID+"/challenge", pollBody.Credential, nil)
	if chalResp.Status != http.StatusOK {
		t.Fatalf("challenge status = %d, body = %s", chalResp.Status, chalResp.Body)
	}
	var chalBody appdevice.ApprovalChallenge
	if err := json.Unmarshal(chalResp.Body, &chalBody); err != nil {
		t.Fatalf("unmarshal challenge: %v", err)
	}
	payload, err := appdevice.BuildUnlockMessage(
		grantCard.TokenID,
		pollBody.DeviceID,
		chalBody.ArgumentsDigest,
		chalBody.PreviewDigest,
		chalBody.Nonce,
		durable.ApprovalActionApprove,
	)
	if err != nil {
		t.Fatalf("BuildUnlockMessage: %v", err)
	}
	sig := ed25519.Sign(unlockPriv, payload)

	resolveResp := doE2EJSON(t, client, http.MethodPost, ts.URL+"/v1/app/approvals/"+grantCard.TokenID+"/resolve", pollBody.Credential, map[string]any{
		"action":           "approve",
		"arguments_digest": grantCard.ArgumentsDigest,
		"preview_digest":   grantCard.PreviewDigest,
		"unlock_proof": map[string]any{
			"nonce":         chalBody.Nonce,
			"sig_format":    appdevice.SigFormatEd25519,
			"signature_b64": base64.StdEncoding.EncodeToString(sig),
		},
	})
	if resolveResp.Status != http.StatusOK {
		t.Fatalf("resolve with unlock proof = %d, body = %s", resolveResp.Status, resolveResp.Body)
	}

	updatedCard, found, err := cards.GetCardByToken(t.Context(), grantCard.TokenID)
	if err != nil || !found {
		t.Fatalf("GetCardByToken after resolve: found=%v err=%v", found, err)
	}
	if updatedCard.State != durable.ApprovalCardStateResolved || updatedCard.ResolvedSurface != durable.ApprovalChannelApp || updatedCard.ResolvedDeviceLabel != "iPhone 16" {
		t.Fatalf("unexpected resolved card attribution: %+v", updatedCard)
	}
	updatedDev, found, err := appStore.GetDevice(t.Context(), pollBody.DeviceID)
	if err != nil || !found {
		t.Fatalf("GetDevice: found=%v err=%v", found, err)
	}
	if !updatedDev.HasCapability(appdevice.CapabilityVoice) {
		t.Fatalf("expected voice capability granted, got %v", updatedDev.Capabilities)
	}

	tgSession := turn.Session{
		ID:        "sess_tg_origin_1",
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    "telegram",
		CreatedAt: clock.Now().UTC(),
		UpdatedAt: clock.Now().UTC(),
	}
	if err := sessionSvc.Create(t.Context(), &tgSession); err != nil {
		t.Fatalf("create telegram session: %v", err)
	}
	taintPayload, err := turn.EncodeTaintMark(turn.TaintMark{
		Source:     "web_fetch",
		AtSequence: 1,
	})
	if err != nil {
		t.Fatalf("EncodeTaintMark: %v", err)
	}
	if err := eventSvc.AppendEvent(t.Context(), &turn.Event{
		ID:            "ev_tg_1",
		SessionID:     tgSession.ID,
		Sequence:      1,
		Author:        "system",
		Kind:          turn.EventKindSessionTainted,
		SchemaVersion: 1,
		Payload:       taintPayload,
		CreatedAt:     clock.Now().UTC(),
	}); err != nil {
		t.Fatalf("append taint event: %v", err)
	}

	contResp := doE2EJSON(t, client, http.MethodPost, ts.URL+"/v1/app/sessions/"+tgSession.ID+"/continue", pollBody.Credential, map[string]any{})
	if contResp.Status != http.StatusCreated {
		t.Fatalf("continue status = %d, body = %s", contResp.Status, contResp.Body)
	}
	var contBody struct {
		SessionID string `json:"session_id"`
		Tainted   bool   `json:"tainted"`
	}
	if err := json.Unmarshal(contResp.Body, &contBody); err != nil {
		t.Fatalf("unmarshal continue: %v", err)
	}
	if contBody.SessionID == "" || !contBody.Tainted {
		t.Fatalf("unexpected continue result: %+v", contBody)
	}
	forkedSess, err := sessionSvc.Get(t.Context(), contBody.SessionID)
	if err != nil {
		t.Fatalf("get forked session: %v", err)
	}
	if forkedSess.Origin != string(turn.OriginApp) {
		t.Fatalf("forked origin = %q, want %q", forkedSess.Origin, turn.OriginApp)
	}

	listResp := doE2EJSON(t, client, http.MethodGet, ts.URL+"/v1/app/sessions", pollBody.Credential, nil)
	if listResp.Status != http.StatusOK {
		t.Fatalf("list sessions status = %d, body = %s", listResp.Status, listResp.Body)
	}
	if !strings.Contains(string(listResp.Body), tgSession.ID) || !strings.Contains(string(listResp.Body), contBody.SessionID) {
		t.Fatalf("expected both sessions in list: %s", listResp.Body)
	}

	personasResp := doE2EJSON(t, client, http.MethodGet, ts.URL+"/v1/app/personas", pollBody.Credential, nil)
	if personasResp.Status != http.StatusOK {
		t.Fatalf("list personas status = %d, body = %s", personasResp.Status, personasResp.Body)
	}
	var personasBody struct {
		DefaultAgentID string                      `json:"default_agent_id"`
		Personas       []appchannel.PersonaSummary `json:"personas"`
	}
	if err := json.Unmarshal(personasResp.Body, &personasBody); err != nil {
		t.Fatalf("unmarshal personas: %v", err)
	}
	if personasBody.DefaultAgentID != "main" {
		t.Fatalf("default_agent_id = %q, want main", personasBody.DefaultAgentID)
	}
	if len(personasBody.Personas) != 1 || personasBody.Personas[0].ID != "main" || personasBody.Personas[0].Name != "Aura" || !personasBody.Personas[0].IsDefault || personasBody.Personas[0].ModelRoute != "primary" {
		t.Fatalf("unexpected personas response: %+v", personasBody.Personas)
	}

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/v1/app/realtime"
	conn, wsResp, err := websocket.Dial(t.Context(), wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + pollBody.Credential}},
	})
	if wsResp != nil && wsResp.Body != nil {
		_ = wsResp.Body.Close()
	}
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	defer func() { _ = conn.CloseNow() }()

	_, helloBytes, err := conn.Read(t.Context())
	if err != nil {
		t.Fatalf("read hello: %v", err)
	}
	if !strings.Contains(string(helloBytes), `"type":"resumed"`) {
		t.Fatalf("expected resumed frame, got %s", helloBytes)
	}

	hub.Publish(principal.OwnerID, &turn.HubFrame{
		Stream:    turn.HubStreamChat,
		Type:      "turn.delta",
		SessionID: contBody.SessionID,
		Payload:   json.RawMessage(`{"text":"hello from hub"}`),
	})
	_, deltaBytes, err := conn.Read(t.Context())
	if err != nil {
		t.Fatalf("read hub delta: %v", err)
	}
	if !strings.Contains(string(deltaBytes), "hello from hub") {
		t.Fatalf("expected hub delta, got %s", deltaBytes)
	}

	invokeDeviceOpE2E(t, devicesReg, "devices.revoke", map[string]any{"id": pollBody.DeviceID, "force": true})

	readCtx, readCancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer readCancel()
	_, _, closeErr := conn.Read(readCtx)
	if closeErr == nil {
		t.Fatal("expected WS close after device revoke")
	}
	if code := websocket.CloseStatus(closeErr); code != 4001 {
		t.Fatalf("WS close status = %d, want 4001 (err=%v)", code, closeErr)
	}

	afterRevoke := doE2EJSON(t, client, http.MethodGet, ts.URL+"/v1/app/sessions", pollBody.Credential, nil)
	if afterRevoke.Status != http.StatusUnauthorized {
		t.Fatalf("status after revoke = %d, want 401", afterRevoke.Status)
	}
}

func TestAppPushQuietHoursAndFallback(t *testing.T) {
	t.Parallel()
	clock := durabletest.NewManualClock(time.Date(2026, 12, 9, 23, 30, 0, 0, time.UTC))
	db := sqlitetest.OpenMigrated(t, Schemas()...)

	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	cards := durablesqlite.NewApprovalCardStore(db)
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: cards,
		Clock:         clock.Now,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clock,
		UnlockVerifier: store,
		SettlementHook: store,
	})

	setupCode, _, err := store.CreatePairingCode(t.Context(), principal.OwnerID, "cli")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	redeemRes, err := store.RedeemPairingCode(t.Context(), &appdevice.RedeemPairingRequest{
		SetupCode:             setupCode,
		DeviceName:            "Pixel",
		Platform:              appdevice.PlatformAndroid,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
		RequestedCapabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals, appdevice.CapabilityNotifications},
	})
	if err != nil {
		t.Fatalf("RedeemPairingCode: %v", err)
	}
	if _, err := resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
		TokenID:         redeemRes.ApprovalCard.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         "cli",
		ResolvedBy:      principal.OwnerID,
		ArgumentsDigest: redeemRes.ApprovalCard.ArgumentsDigest,
		CheckDigest:     true,
	}); err != nil {
		t.Fatalf("Resolve pairing: %v", err)
	}
	polled, err := store.ClaimPairingStatus(t.Context(), redeemRes.Request.ID, redeemRes.PollToken)
	if err != nil {
		t.Fatalf("ClaimPairingStatus: %v", err)
	}
	pushPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate p256 key: %v", err)
	}
	pushAuth := make([]byte, relayproto.PushAuthSecretBytes)
	if _, err := rand.Read(pushAuth); err != nil {
		t.Fatalf("generate auth secret: %v", err)
	}
	if _, err := store.UpsertDevicePush(t.Context(), &appdevice.UpsertDevicePushRequest{
		DeviceID: polled.DeviceID,
		Provider: appdevice.PushProviderFCM,
		Target:   "fcm-registration-token-0123456789abcdef",
		P256DH:   base64.RawURLEncoding.EncodeToString(pushPriv.PublicKey().Bytes()),
		Auth:     base64.RawURLEncoding.EncodeToString(pushAuth),
	}, nil); err != nil {
		t.Fatalf("UpsertDevicePush: %v", err)
	}

	bCfg := broadcast.Default()
	bCfg.Timezone = "UTC"
	bCfg.QuietHours.Enabled = true
	bCfg.QuietHours.Start = "22:00"
	bCfg.QuietHours.End = "07:00"
	quietPolicy := newBroadcastQuietHoursPolicy(&bCfg)
	quiet, resumeAt := quietPolicy.InQuietHours(clock.Now())
	if !quiet {
		t.Fatal("expected 23:30 UTC to be in quiet hours 22:00-07:00")
	}
	if resumeAt.Hour() != 7 || resumeAt.Day() != 10 {
		t.Fatalf("resumeAt = %v, want 2026-12-10 07:00 UTC", resumeAt)
	}

	failingSender := &e2eFailingPushSender{}
	var fallbackMu sync.Mutex
	var fallbackReasons []string
	fallbackFn := fallbackFunc(func(_ context.Context, msg *appdevice.FallbackMessage) error {
		fallbackMu.Lock()
		if msg != nil {
			fallbackReasons = append(fallbackReasons, msg.EventType)
		}
		fallbackMu.Unlock()
		return nil
	})
	disp := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:         db,
		Store:      store,
		Sender:     failingSender,
		QuietHours: quietPolicy,
		Fallback:   fallbackFn,
		Clock:      clock.Now,
		Logger:     slog.New(slog.DiscardHandler),
	})

	if err := disp.EnqueueForOwner(t.Context(), principal.OwnerID, appdevice.PushEventTurnCompleted, "turn_quiet_1", appdevice.PushPriorityNormal, "turn:1"); err != nil {
		t.Fatalf("EnqueueForOwner non-urgent: %v", err)
	}
	if err := disp.ProcessOnce(t.Context()); err != nil {
		t.Fatalf("ProcessOnce quiet: %v", err)
	}
	if failingSender.calls != 0 {
		t.Fatalf("non-urgent push sent during quiet hours: calls=%d", failingSender.calls)
	}

	if err := disp.EnqueueForOwner(t.Context(), principal.OwnerID, appdevice.PushEventApproval, "tok_urgent_1", appdevice.PushPriorityUrgent, "approval:tok_urgent_1"); err != nil {
		t.Fatalf("EnqueueForOwner urgent: %v", err)
	}
	for range 3 {
		if err := disp.ProcessOnce(t.Context()); err != nil {
			t.Fatalf("ProcessOnce urgent: %v", err)
		}
		clock.Advance(2 * time.Minute)
	}
	if failingSender.calls != 3 {
		t.Fatalf("urgent push attempts = %d, want 3", failingSender.calls)
	}
	fallbackMu.Lock()
	gotFallbacks := len(fallbackReasons)
	fallbackMu.Unlock()
	if gotFallbacks != 1 {
		t.Fatalf("fallback notifications = %d, want 1", gotFallbacks)
	}
}

type fallbackFunc func(ctx context.Context, msg *appdevice.FallbackMessage) error

func (f fallbackFunc) NotifyOwnerFallback(ctx context.Context, msg *appdevice.FallbackMessage) error {
	return f(ctx, msg)
}

func TestAppAPIPersonaLookupListPersonas(t *testing.T) {
	t.Parallel()
	nilLookup := &appPersonaLookup{}
	nilList := nilLookup.ListPersonas()
	if len(nilList) != 1 || nilList[0].ID != auraagent.DefaultID || nilList[0].Name != auraagent.DefaultName || !nilList[0].IsDefault {
		t.Fatalf("nil registry personas = %+v", nilList)
	}

	reg, err := auraagent.Build([]auraagent.Persona{
		{
			ID:           "zebra",
			Name:         "Zebra Helper",
			Description:  "  Handles zebra tasks  ",
			Instructions: "Help with zebra tasks.",
			ModelRoute:   "secondary",
		},
		{
			ID:           "analyst",
			Description:  "  Deep analysis  ",
			Instructions: "Perform deep analysis.",
			ModelRoute:   "primary",
		},
	}, nil, nil, []string{"primary", "secondary"}, "")
	if err != nil {
		t.Fatalf("agent.Build: %v", err)
	}
	lookup := &appPersonaLookup{registry: reg}
	got := lookup.ListPersonas()
	if len(got) < 3 {
		t.Fatalf("expected at least 3 personas, got %+v", got)
	}
	if got[0].ID != auraagent.DefaultID || !got[0].IsDefault || got[0].Name != auraagent.DefaultName {
		t.Fatalf("first persona must be default main, got %+v", got[0])
	}
	var foundAnalyst, foundZebra bool
	for i := 1; i < len(got); i++ {
		if got[i].IsDefault {
			t.Fatalf("non-first persona marked default: %+v", got[i])
		}
		if i > 1 {
			prevName := strings.ToLower(got[i-1].Name)
			curName := strings.ToLower(got[i].Name)
			if prevName > curName || (prevName == curName && got[i-1].ID > got[i].ID) {
				t.Fatalf("personas out of order at %d: %+v before %+v", i, got[i-1], got[i])
			}
		}
		switch got[i].ID {
		case "analyst":
			foundAnalyst = true
			if got[i].Name != "analyst" || got[i].Description != "Deep analysis" || got[i].ModelRoute != "primary" {
				t.Fatalf("unexpected analyst persona: %+v", got[i])
			}
		case "zebra":
			foundZebra = true
			if got[i].Name != "Zebra Helper" || got[i].Description != "Handles zebra tasks" || got[i].ModelRoute != "secondary" {
				t.Fatalf("unexpected zebra persona: %+v", got[i])
			}
		}
	}
	if !foundAnalyst || !foundZebra {
		t.Fatalf("missing custom personas in %+v", got)
	}
	if got := capitalizePersonaID("analyst"); got != "Analyst" {
		t.Fatalf("capitalizePersonaID(analyst) = %q, want Analyst", got)
	}
}

type e2eCanvasTurnSubmitter struct {
	submitted chan canvas.PromptTurnRequest
}

func (s *e2eCanvasTurnSubmitter) SubmitPrompt(_ context.Context, req *canvas.PromptTurnRequest) (string, error) {
	s.submitted <- *req
	if req.SessionID != "" {
		return req.SessionID, nil
	}
	return "app/main/canvas_e2e", nil
}

// readHubFrame reads one frame and fails instead of waiting for ever.
func readHubFrame(t *testing.T, conn *websocket.Conn) turn.HubFrame {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	_, raw, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("ws read frame: %v", err)
	}
	var frame turn.HubFrame
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("unmarshal frame: %v", err)
	}
	return frame
}

func TestAppAPIE2ECanvasFlow(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	clock := durabletest.NewManualClock(time.Date(2026, 12, 17, 19, 0, 0, 0, time.UTC))
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	cards := durablesqlite.NewApprovalCardStore(db)
	hub := turn.NewSessionHub(turn.SessionHubOptions{Clock: clock.Now})
	appStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: cards,
		Clock:         clock.Now,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clock,
		UnlockVerifier: appStore,
		SettlementHook: appStore,
	})
	canvasSubmitter := &e2eCanvasTurnSubmitter{submitted: make(chan canvas.PromptTurnRequest, 4)}
	canvasMod, err := canvas.New(&canvas.ModuleDeps{
		DB:          db,
		Broadcaster: hub,
		Turns:       canvasSubmitter,
		Now:         clock.Now,
		Logger:      slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("canvas.New: %v", err)
	}
	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = "https://aura.example.com"
	handler, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:           &cfg,
		Identity:         identity,
		Store:            appStore,
		Sessions:         &appSessionStoreAdapter{db: db, ss: turnstore.NewSessionService(db), ts: turnstore.NewTurnStore(db)},
		Turns:            &e2eTurnSubmitter{},
		Personas:         e2ePersonaLookup{},
		Hub:              hub,
		ApprovalCards:    cards,
		ApprovalResolver: resolver,
		Canvas:           newAppCanvasServiceAdapter(canvasMod.Service()),
		CanvasHandler:    newAppCanvasFrameHandler(canvasMod.Service()),
		Clock:            clock.Now,
		Logger:           slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	setupCode, _, err := appStore.CreatePairingCode(ctx, principal.OwnerID, "cli:owner")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	redeemResp := doE2EJSON(t, ts.Client(), http.MethodPost, ts.URL+"/v1/app/pair/redeem", "", map[string]any{
		"setup_code":             setupCode,
		"device_name":            "Canvas Phone",
		"platform":               "android",
		"public_key_alg":         "ed25519",
		"public_key_b64":         base64.StdEncoding.EncodeToString(pub),
		"requested_capabilities": []string{appdevice.CapabilityChat, appdevice.CapabilityCanvas},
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
		t.Fatalf("ListOpenCards pairing: len=%d err=%v", len(openCards), err)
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
	wsConn, wsResp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + statusBody.Credential}},
	})
	if wsResp != nil && wsResp.Body != nil {
		_ = wsResp.Body.Close()
	}
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	t.Cleanup(func() { _ = wsConn.Close(websocket.StatusNormalClosure, "done") })
	// The dial returns before the server has subscribed the socket, and a
	// frame published in between does not reach it.
	for readHubFrame(t, wsConn).Type != turn.HubTypeResumed {
	}

	sessionID := "app/main/canvas_session_1"
	presented, err := canvasMod.Service().Present(ctx, &canvas.PresentInput{
		PanelID:   "pnl_e2e_1",
		OwnerID:   principal.OwnerID,
		SessionID: sessionID,
		AgentID:   "main",
		Kind:      canvas.PanelKindPlan,
		Title:     "Release Plan",
		Status:    canvas.PanelStatusRunning,
		Pinned:    true,
		Components: []canvas.Component{
			{
				Type:        canvas.ComponentChecklist,
				ID:          "steps",
				Interactive: true,
				ChecklistItems: []canvas.ChecklistItem{
					{ID: "s1", Label: "Run tests", Checked: false, Status: canvas.ChecklistItemStatusTodo},
				},
			},
			{
				Type: canvas.ComponentActions,
				Buttons: []canvas.ActionButton{
					{ID: "go", Label: "Ship", Style: canvas.ButtonStylePrimary, ActionType: canvas.ButtonActionPrompt, Prompt: "Ship the release now."},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("canvas.Present: %v", err)
	}

	readCanvasFrame := func() turn.HubFrame {
		t.Helper()
		for {
			fr := readHubFrame(t, wsConn)
			if fr.Stream == turn.HubStreamSystem {
				continue
			}
			return fr
		}
	}

	upsertFrame := readCanvasFrame()
	if upsertFrame.Stream != turn.HubStreamCanvas || upsertFrame.Type != canvas.FrameTypePanelUpserted {
		t.Fatalf("unexpected first WS frame: %+v", upsertFrame)
	}

	listResp := doE2EJSON(t, ts.Client(), http.MethodGet, ts.URL+"/v1/app/canvas/panels?session_id="+sessionID, statusBody.Credential, nil)
	if listResp.Status != http.StatusOK {
		t.Fatalf("GET panels status=%d body=%s", listResp.Status, string(listResp.Body))
	}
	var listBody struct {
		Panels []canvas.Panel `json:"panels"`
	}
	if err := json.Unmarshal(listResp.Body, &listBody); err != nil {
		t.Fatalf("unmarshal listBody: %v", err)
	}
	if len(listBody.Panels) != 1 || listBody.Panels[0].ID != presented.ID {
		t.Fatalf("GET panels = %+v", listBody.Panels)
	}

	toggleResp := doE2EJSON(t, ts.Client(), http.MethodPost, ts.URL+"/v1/app/canvas/panels/"+presented.ID+"/action", statusBody.Credential, map[string]any{
		"action_type":  "toggle_checklist",
		"checklist_id": "steps",
		"item_id":      "s1",
		"checked":      true,
	})
	if toggleResp.Status != http.StatusOK {
		t.Fatalf("POST toggle status=%d body=%s", toggleResp.Status, string(toggleResp.Body))
	}
	var toggleBody canvas.ActionResult
	if err := json.Unmarshal(toggleResp.Body, &toggleBody); err != nil {
		t.Fatalf("unmarshal toggleBody: %v", err)
	}
	if toggleBody.Panel.Version != 2 || !toggleBody.Panel.Components[0].ChecklistItems[0].Checked {
		t.Fatalf("toggleBody = %+v", toggleBody)
	}
	toggleFrame := readCanvasFrame()
	if toggleFrame.Type != canvas.FrameTypePanelUpserted {
		t.Fatalf("unexpected toggle frame: %+v", toggleFrame)
	}

	wsActionBytes, err := json.Marshal(turn.HubFrame{
		Stream:    turn.HubStreamCanvas,
		Type:      canvas.FrameTypeCanvasAction,
		SessionID: sessionID,
		Payload:   json.RawMessage(`{"panel_id":"pnl_e2e_1","action_type":"prompt","button_id":"go"}`),
	})
	if err != nil {
		t.Fatalf("marshal canvas.action frame: %v", err)
	}
	if err := wsConn.Write(ctx, websocket.MessageText, wsActionBytes); err != nil {
		t.Fatalf("ws write prompt action: %v", err)
	}
	var submittedReq canvas.PromptTurnRequest
	select {
	case submittedReq = <-canvasSubmitter.submitted:
	case <-time.After(30 * time.Second):
		t.Fatal("the prompt action was not submitted")
	}
	if submittedReq.Prompt != "Ship the release now." || submittedReq.SessionID != sessionID {
		t.Fatalf("submittedReq = %+v", submittedReq)
	}

	dismissResp := doE2EJSON(t, ts.Client(), http.MethodDelete, ts.URL+"/v1/app/canvas/panels/"+presented.ID, statusBody.Credential, nil)
	if dismissResp.Status != http.StatusOK {
		t.Fatalf("DELETE panel status=%d body=%s", dismissResp.Status, string(dismissResp.Body))
	}
	dismissFrame := readCanvasFrame()
	if dismissFrame.Type != canvas.FrameTypePanelDismissed {
		t.Fatalf("unexpected dismiss frame: %+v", dismissFrame)
	}
}

func (s *e2eTurnSubmitter) ActiveSessionIDs(context.Context) ([]string, error) { return nil, nil }
