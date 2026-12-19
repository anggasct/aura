package appchannel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/coder/websocket"
)

type canvasErrCode string

type fakeCanvasService struct {
	mu           sync.Mutex
	listPanels   []json.RawMessage
	listErr      error
	lastOwner    string
	lastSession  string
	lastInclude  bool
	actionResp   appchannel.CanvasActionResponse
	actionErr    error
	interactResp appchannel.CanvasInteractResponse
	interactErr  error
	lastPanelID  string
	lastAction   *appchannel.CanvasActionInput
	lastInteract *appchannel.CanvasInteractInput
	dismissResp  json.RawMessage
	dismissErr   error
}

func (f *fakeCanvasService) ListPanels(_ context.Context, ownerID, sessionID string, includeDismissed bool) ([]json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastOwner = ownerID
	f.lastSession = sessionID
	f.lastInclude = includeDismissed
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.listPanels, nil
}

func (f *fakeCanvasService) HandleAction(_ context.Context, ownerID, panelID string, req *appchannel.CanvasActionInput) (appchannel.CanvasActionResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastOwner = ownerID
	f.lastPanelID = panelID
	if req != nil {
		cp := *req
		f.lastAction = &cp
	}
	if f.actionErr != nil {
		return appchannel.CanvasActionResponse{}, f.actionErr
	}
	return f.actionResp, nil
}

func (f *fakeCanvasService) InteractPanel(_ context.Context, ownerID, panelID string, req *appchannel.CanvasInteractInput) (appchannel.CanvasInteractResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastOwner = ownerID
	f.lastPanelID = panelID
	if req != nil {
		cp := *req
		f.lastInteract = &cp
	}
	if f.interactErr != nil {
		return appchannel.CanvasInteractResponse{}, f.interactErr
	}
	return f.interactResp, nil
}

func (f *fakeCanvasService) DismissPanel(_ context.Context, ownerID, panelID string) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastOwner = ownerID
	f.lastPanelID = panelID
	if f.dismissErr != nil {
		return nil, f.dismissErr
	}
	return f.dismissResp, nil
}

func newCanvasTestRig(t *testing.T, svc appchannel.CanvasService, wsHandler appchannel.StreamFrameHandler) *testRig {
	t.Helper()
	ctx := t.Context()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "app.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), durablesqlite.Schema(), storage.Schema(), appdevice.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	identity, err := appdevice.LoadOrCreateIdentity(tmpDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	approvalStore := durablesqlite.NewApprovalCardStore(db)
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: approvalStore,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		UnlockVerifier: store,
		SettlementHook: store,
	})
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = "https://aura.example.com"
	cfg.MaxWSPerDevice = 2

	handler, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:           &cfg,
		Identity:         identity,
		Store:            store,
		Sessions:         &testSessionStore{db: db, ss: turnstore.NewSessionService(db), ts: turnstore.NewTurnStore(db)},
		Turns:            &recordingTurns{},
		Hub:              hub,
		ApprovalCards:    approvalStore,
		ApprovalResolver: resolver,
		Canvas:           svc,
		CanvasHandler:    wsHandler,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &testRig{
		db:       db,
		identity: identity,
		store:    store,
		resolver: resolver,
		hub:      hub,
		handler:  handler,
		server:   srv,
	}
}

func grantCanvasCapability(t *testing.T, rig *testRig, devID string) {
	t.Helper()
	ctx := t.Context()
	_, card, err := rig.store.CreateGrantRequest(ctx, devID, []string{appdevice.CapabilityCanvas}, "cli:owner")
	if err != nil {
		t.Fatalf("CreateGrantRequest: %v", err)
	}
	if _, err := rig.resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:         card.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         durable.ApprovalChannelDiscord,
		Actor:           principal.OwnerID,
		ArgumentsDigest: card.ArgumentsDigest,
		CheckDigest:     true,
	}); err != nil {
		t.Fatalf("Resolve grant: %v", err)
	}
}

func doCanvasRequest(t *testing.T, method, url, token string, body []byte) *http.Response {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	} else {
		reader = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, url, reader)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	return resp
}

func TestCanvasRESTAuthCapabilityAndEndpoints(t *testing.T) {
	t.Parallel()
	canvasSvc := &fakeCanvasService{
		listPanels: []json.RawMessage{json.RawMessage(`{"id":"pnl_1","title":"Build"}`)},
		actionResp: appchannel.CanvasActionResponse{
			Panel:         json.RawMessage(`{"id":"pnl_1","version":2}`),
			SubmittedTurn: true,
			SessionID:     "app/main/s1",
		},
		dismissResp: json.RawMessage(`{"id":"pnl_1","status":"dismissed","version":3}`),
	}
	rig := newCanvasTestRig(t, canvasSvc, nil)
	devID, token, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})

	resp := doCanvasRequest(t, http.MethodGet, rig.server.URL+"/v1/app/canvas/panels", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET status = %d, want 401", resp.StatusCode)
	}

	resp = doCanvasRequest(t, http.MethodGet, rig.server.URL+"/v1/app/canvas/panels", token, nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("missing capability GET status = %d, want 403", resp.StatusCode)
	}

	resp = doCanvasRequest(t, http.MethodPost, rig.server.URL+"/v1/app/canvas/panels/pnl_1/action", token, []byte(`{"action_type":"dismiss"}`))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("missing capability POST action status = %d, want 403", resp.StatusCode)
	}

	resp = doCanvasRequest(t, http.MethodDelete, rig.server.URL+"/v1/app/canvas/panels/pnl_1", token, nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("missing capability DELETE status = %d, want 403", resp.StatusCode)
	}

	grantCanvasCapability(t, rig, devID)

	resp = doCanvasRequest(t, http.MethodGet, rig.server.URL+"/v1/app/canvas/panels?session_id=app/main/s1&include_dismissed=true", token, nil)
	var listBody struct {
		Panels []map[string]any `json:"panels"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&listBody); err != nil {
		t.Fatalf("decode listBody: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(listBody.Panels) != 1 || listBody.Panels[0]["id"] != "pnl_1" {
		t.Fatalf("GET panels status=%d body=%+v", resp.StatusCode, listBody)
	}
	if canvasSvc.lastOwner != principal.OwnerID || canvasSvc.lastSession != "app/main/s1" || !canvasSvc.lastInclude {
		t.Fatalf("forwarded params owner=%q session=%q include=%t", canvasSvc.lastOwner, canvasSvc.lastSession, canvasSvc.lastInclude)
	}

	canvasSvc.listPanels = nil
	resp = doCanvasRequest(t, http.MethodGet, rig.server.URL+"/v1/app/canvas/panels", token, nil)
	var rawList bytes.Buffer
	_, _ = rawList.ReadFrom(resp.Body)
	_ = resp.Body.Close()
	if strings.TrimSpace(rawList.String()) != `{"panels":[]}` {
		t.Fatalf("empty panels JSON = %q, want {\"panels\":[]}", rawList.String())
	}

	resp = doCanvasRequest(t, http.MethodPost, rig.server.URL+"/v1/app/canvas/panels/pnl_1/action", token, []byte(`{"action_type":"prompt","button_id":"deploy","session_id":"app/main/s1"}`))
	var actionBody struct {
		Panel         map[string]any `json:"panel"`
		SubmittedTurn bool           `json:"submitted_turn"`
		SessionID     string         `json:"session_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&actionBody); err != nil {
		t.Fatalf("decode actionBody: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !actionBody.SubmittedTurn || actionBody.SessionID != "app/main/s1" {
		t.Fatalf("POST action status=%d body=%+v", resp.StatusCode, actionBody)
	}
	if canvasSvc.lastPanelID != "pnl_1" || canvasSvc.lastAction == nil || canvasSvc.lastAction.ButtonID != "deploy" {
		t.Fatalf("forwarded action = %+v", canvasSvc.lastAction)
	}

	resp = doCanvasRequest(t, http.MethodDelete, rig.server.URL+"/v1/app/canvas/panels/pnl_1", token, nil)
	var dismissBody struct {
		Panel map[string]any `json:"panel"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&dismissBody); err != nil {
		t.Fatalf("decode dismissBody: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || dismissBody.Panel["status"] != "dismissed" {
		t.Fatalf("DELETE panel status=%d body=%+v", resp.StatusCode, dismissBody)
	}

	canvasSvc.actionErr = fault.New(canvasErrCode("canvas_not_found"), "panel not found")
	resp = doCanvasRequest(t, http.MethodPost, rig.server.URL+"/v1/app/canvas/panels/missing/action", token, []byte(`{"action_type":"dismiss"}`))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("canvas_not_found status = %d, want 404", resp.StatusCode)
	}

	canvasSvc.actionErr = fault.New(canvasErrCode("canvas_invalid_spec"), "bad action")
	resp = doCanvasRequest(t, http.MethodPost, rig.server.URL+"/v1/app/canvas/panels/pnl_1/action", token, []byte(`{"action_type":"bad"}`))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("canvas_invalid_spec status = %d, want 400", resp.StatusCode)
	}
}

func TestCanvasWSInboundCapabilityAndActionDispatch(t *testing.T) {
	t.Parallel()
	canvasSvc := &fakeCanvasService{
		actionResp: appchannel.CanvasActionResponse{
			Panel:     json.RawMessage(`{"id":"pnl_ws","version":2}`),
			SessionID: "app/main/s1",
		},
	}
	gotFrames := make(chan turn.HubFrame, 4)
	wsHandler := func(_ context.Context, _ *appdevice.Device, frame *turn.HubFrame) error {
		gotFrames <- *frame
		return nil
	}
	rig := newCanvasTestRig(t, canvasSvc, wsHandler)
	devID, token, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})

	wsURL := "ws" + strings.TrimPrefix(rig.server.URL, "http") + "/v1/app/realtime"
	headers := http.Header{"Authorization": []string{"Bearer " + token}}
	conn, resp, err := websocket.Dial(t.Context(), wsURL, &websocket.DialOptions{HTTPHeader: headers})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "done") })

	frameBytes, err := json.Marshal(turn.HubFrame{
		Stream:  turn.HubStreamCanvas,
		Type:    "canvas.action",
		Payload: json.RawMessage(`{"panel_id":"pnl_ws","action_type":"toggle_checklist","checklist_id":"c1","item_id":"i1","checked":true}`),
	})
	if err != nil {
		t.Fatalf("marshal canvas.action frame: %v", err)
	}
	if err := conn.Write(t.Context(), websocket.MessageText, frameBytes); err != nil {
		t.Fatalf("ws write without cap: %v", err)
	}
	var errFrame turn.HubFrame
	for {
		_, errFrameRaw, readErr := conn.Read(t.Context())
		if readErr != nil {
			t.Fatalf("ws read error frame: %v", readErr)
		}
		if err := json.Unmarshal(errFrameRaw, &errFrame); err != nil {
			t.Fatalf("unmarshal errFrame: %v", err)
		}
		if errFrame.Stream == turn.HubStreamSystem {
			continue
		}
		break
	}
	if errFrame.Stream != turn.HubStreamCanvas || errFrame.Type != "error" || !strings.Contains(string(errFrame.Payload), "capability_denied") {
		t.Fatalf("unexpected WS error frame without capability: %+v payload=%s", errFrame, string(errFrame.Payload))
	}
	_ = conn.Close(websocket.StatusNormalClosure, "reconnect")

	grantCanvasCapability(t, rig, devID)

	conn2, resp2, err := websocket.Dial(t.Context(), wsURL, &websocket.DialOptions{HTTPHeader: headers})
	if resp2 != nil && resp2.Body != nil {
		_ = resp2.Body.Close()
	}
	if err != nil {
		t.Fatalf("websocket.Dial after grant: %v", err)
	}
	t.Cleanup(func() { _ = conn2.Close(websocket.StatusNormalClosure, "done") })

	if err := conn2.Write(t.Context(), websocket.MessageText, frameBytes); err != nil {
		t.Fatalf("ws write with cap: %v", err)
	}
	received := <-gotFrames
	if received.Stream != turn.HubStreamCanvas || received.Type != "canvas.action" {
		t.Fatalf("received canvas frame = %+v", received)
	}
}
