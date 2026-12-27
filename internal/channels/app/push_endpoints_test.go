package appchannel_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/relayproto"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
	"github.com/coder/websocket"
)

func mustMarshalJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return b
}

func generateTestEd25519PubB64(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	return base64.StdEncoding.EncodeToString(pub)
}

func openPushTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "push.db")
	sqlitetest.Seed(t, dbPath, workspace.Schema(), turnstore.Schema(), durablesqlite.Schema(), storage.Schema(), appdevice.Schema())
	db, err := dbsqlite.Open(t.Context(), dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func genPushClientKeys(t *testing.T) (pubB64, authB64 string) {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate p256 key: %v", err)
	}
	auth := make([]byte, relayproto.PushAuthSecretBytes)
	if _, err := rand.Read(auth); err != nil {
		t.Fatalf("generate auth secret: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()), base64.RawURLEncoding.EncodeToString(auth)
}

func TestPushOptionsRegistrationAckTestAndRateLimit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openPushTestDB(t)
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	vapidKey, err := appdevice.GenerateEphemeralVAPIDKey()
	if err != nil {
		t.Fatalf("GenerateEphemeralVAPIDKey: %v", err)
	}
	clk := durabletest.NewManualClock(time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC))
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: durablesqlite.NewApprovalCardStore(db),
		Clock:         clk.Now,
	})
	hub := turn.NewSessionHub(turn.SessionHubOptions{})

	var livePush atomic.Pointer[appchannel.PushConfig]
	initPush := appchannel.PushConfig{
		GatewayAllowed: true,
		FCM: appchannel.FCMPushConfig{
			Enabled:   true,
			ProjectID: "my-own-firebase",
		},
	}
	livePush.Store(&initPush)

	var handlerRef atomic.Pointer[appchannel.Handler]
	obs := &testPushObserver{handlerRef: &handlerRef}
	disp := appdevice.NewPushDispatcher(&appdevice.PushDispatcherOptions{
		DB:       db,
		Store:    store,
		Observer: obs,
		Clock:    clk.Now,
	})

	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = "https://aura.example.com"
	cfg.Relay.URL = "wss://relay.example.com"
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:         &cfg,
		Identity:       identity,
		VAPIDKey:       vapidKey,
		Store:          store,
		Hub:            hub,
		PushDispatcher: disp,
		LivePushConfig: func() appchannel.PushConfig { return *livePush.Load() },
		EgressResolver: testPublicIPResolver{ip: net.ParseIP("93.184.216.34")},
		Clock:          clk.Now,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	handlerRef.Store(h)

	phoneNoAdmin, phoneToken := seedDeviceWithCaps(t, db, store, "Pixel 9", appdevice.PlatformAndroid, []string{appdevice.CapabilityChat, appdevice.CapabilityNotifications})
	_, otherToken := seedDeviceWithCaps(t, db, store, "Pixel 8", appdevice.PlatformAndroid, []string{appdevice.CapabilityChat, appdevice.CapabilityNotifications})
	_, adminToken := seedDeviceWithCaps(t, db, store, "Laptop", appdevice.PlatformWeb, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})

	sub := hub.Subscribe(ctx, principal.OwnerID, "", 0)
	defer sub.Close()

	optReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/device/push/options", http.NoBody)
	optReq.Header.Set("Authorization", "Bearer "+phoneToken)
	optRec := httptest.NewRecorder()
	h.ServeHTTP(optRec, optReq)
	if optRec.Code != http.StatusOK {
		t.Fatalf("GET push/options status=%d body=%s", optRec.Code, optRec.Body.String())
	}
	var optsResp struct {
		Providers      []string `json:"providers"`
		GatewayURL     string   `json:"gateway_url"`
		FCMProjectID   string   `json:"fcm_project_id"`
		VAPIDPublicKey string   `json:"vapid_public_key"`
	}
	if err := json.Unmarshal(optRec.Body.Bytes(), &optsResp); err != nil {
		t.Fatalf("decode options: %v", err)
	}
	if optsResp.GatewayURL != "https://relay.example.com" || optsResp.FCMProjectID != "my-own-firebase" || optsResp.VAPIDPublicKey != vapidKey.PublicKeyBase64URL() {
		t.Fatalf("unexpected options: %+v", optsResp)
	}

	pubB64, authB64 := genPushClientKeys(t)
	foreignBody := mustMarshalJSON(t, map[string]any{
		"push_provider": "fcm",
		"push_target":   "tok-foreign",
		"p256dh":        pubB64,
		"auth":          authB64,
		"project_id":    "foreign-project",
	})
	foreignReq := httptest.NewRequestWithContext(ctx, http.MethodPut, "/v1/app/device/push", bytes.NewReader(foreignBody))
	foreignReq.Header.Set("Authorization", "Bearer "+phoneToken)
	foreignRec := httptest.NewRecorder()
	h.ServeHTTP(foreignRec, foreignReq)
	if foreignRec.Code != http.StatusConflict || !strings.Contains(foreignRec.Body.String(), "push_not_available") {
		t.Fatalf("expected 409 push_not_available for foreign fcm project, got %d %s", foreignRec.Code, foreignRec.Body.String())
	}

	apnsBody := mustMarshalJSON(t, map[string]any{
		"push_provider": "apns",
		"push_target":   "apns-tok-1",
	})
	apnsReq := httptest.NewRequestWithContext(ctx, http.MethodPut, "/v1/app/device/push", bytes.NewReader(apnsBody))
	apnsReq.Header.Set("Authorization", "Bearer "+phoneToken)
	apnsRec := httptest.NewRecorder()
	h.ServeHTTP(apnsRec, apnsReq)
	if apnsRec.Code != http.StatusConflict || !strings.Contains(apnsRec.Body.String(), "push_not_available") {
		t.Fatalf("expected 409 push_not_available for unconfigured apns, got %d %s", apnsRec.Code, apnsRec.Body.String())
	}

	disallowedPush := appchannel.PushConfig{GatewayAllowed: false}
	livePush.Store(&disallowedPush)
	gwDeniedBody := mustMarshalJSON(t, map[string]any{
		"push_provider": "gateway",
		"push_target":   "gw-handle-1",
		"p256dh":        pubB64,
		"auth":          authB64,
	})
	gwDeniedReq := httptest.NewRequestWithContext(ctx, http.MethodPut, "/v1/app/device/push", bytes.NewReader(gwDeniedBody))
	gwDeniedReq.Header.Set("Authorization", "Bearer "+phoneToken)
	gwDeniedRec := httptest.NewRecorder()
	h.ServeHTTP(gwDeniedRec, gwDeniedReq)
	if gwDeniedRec.Code != http.StatusConflict || !strings.Contains(gwDeniedRec.Body.String(), "push_not_available") {
		t.Fatalf("expected 409 push_not_available when gateway_allowed=false, got %d %s", gwDeniedRec.Code, gwDeniedRec.Body.String())
	}

	allowedPush := appchannel.PushConfig{GatewayAllowed: true}
	livePush.Store(&allowedPush)
	gwReq := httptest.NewRequestWithContext(ctx, http.MethodPut, "/v1/app/device/push", bytes.NewReader(gwDeniedBody))
	gwReq.Header.Set("Authorization", "Bearer "+phoneToken)
	gwRec := httptest.NewRecorder()
	h.ServeHTTP(gwRec, gwReq)
	if gwRec.Code != http.StatusOK {
		t.Fatalf("expected phone without config_admin to register gateway push, got %d %s", gwRec.Code, gwRec.Body.String())
	}
	expectSystemFrame(t, sub, "device.push.changed")

	unauthTestReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/devices/"+phoneNoAdmin.ID+"/push/test", http.NoBody)
	unauthTestReq.Header.Set("Authorization", "Bearer "+otherToken)
	unauthTestRec := httptest.NewRecorder()
	h.ServeHTTP(unauthTestRec, unauthTestReq)
	if unauthTestRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when non-admin tests another device, got %d", unauthTestRec.Code)
	}

	var deliveryID string
	for i := range 5 {
		testReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/devices/"+phoneNoAdmin.ID+"/push/test", http.NoBody)
		testReq.Header.Set("Authorization", "Bearer "+adminToken)
		testRec := httptest.NewRecorder()
		h.ServeHTTP(testRec, testReq)
		if testRec.Code != http.StatusAccepted {
			t.Fatalf("test push %d status=%d body=%s", i, testRec.Code, testRec.Body.String())
		}
		var tr struct {
			DeliveryID string `json:"delivery_id"`
		}
		if err := json.Unmarshal(testRec.Body.Bytes(), &tr); err != nil || tr.DeliveryID == "" {
			t.Fatalf("bad test response: %s", testRec.Body.String())
		}
		deliveryID = tr.DeliveryID
	}
	rateLimitedReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/devices/"+phoneNoAdmin.ID+"/push/test", http.NoBody)
	rateLimitedReq.Header.Set("Authorization", "Bearer "+adminToken)
	rateLimitedRec := httptest.NewRecorder()
	h.ServeHTTP(rateLimitedRec, rateLimitedReq)
	if rateLimitedRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 6th push test within 1m, got %d", rateLimitedRec.Code)
	}

	wrongAckBody := mustMarshalJSON(t, map[string]any{"delivery_id": deliveryID, "shown": true})
	wrongAckReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/device/push/ack", bytes.NewReader(wrongAckBody))
	wrongAckReq.Header.Set("Authorization", "Bearer "+otherToken)
	wrongAckRec := httptest.NewRecorder()
	h.ServeHTTP(wrongAckRec, wrongAckReq)
	if wrongAckRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when another device acks delivery, got %d %s", wrongAckRec.Code, wrongAckRec.Body.String())
	}

	clk.Advance(1500 * time.Millisecond)
	ackReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/device/push/ack", bytes.NewReader(wrongAckBody))
	ackReq.Header.Set("Authorization", "Bearer "+phoneToken)
	ackRec := httptest.NewRecorder()
	h.ServeHTTP(ackRec, ackReq)
	if ackRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 for valid ack, got %d %s", ackRec.Code, ackRec.Body.String())
	}
	resFrame := expectSystemFrame(t, sub, "push.result")
	if !strings.Contains(string(resFrame.Payload), `"result":"arrived"`) {
		t.Fatalf("unexpected push.result payload: %s", string(resFrame.Payload))
	}

	delReq := httptest.NewRequestWithContext(ctx, http.MethodDelete, "/v1/app/device/push", http.NoBody)
	delReq.Header.Set("Authorization", "Bearer "+phoneToken)
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE push status=%d", delRec.Code)
	}
	expectSystemFrame(t, sub, "device.push.changed")

	reRegReq := httptest.NewRequestWithContext(ctx, http.MethodPut, "/v1/app/device/push", bytes.NewReader(gwDeniedBody))
	reRegReq.Header.Set("Authorization", "Bearer "+phoneToken)
	reRegRec := httptest.NewRecorder()
	h.ServeHTTP(reRegRec, reRegReq)
	if reRegRec.Code != http.StatusOK {
		t.Fatalf("re-register push status=%d", reRegRec.Code)
	}
	expectSystemFrame(t, sub, "device.push.changed")

	unauthClearReq := httptest.NewRequestWithContext(ctx, http.MethodDelete, "/v1/app/devices/"+phoneNoAdmin.ID+"/push", http.NoBody)
	unauthClearReq.Header.Set("Authorization", "Bearer "+otherToken)
	unauthClearRec := httptest.NewRecorder()
	h.ServeHTTP(unauthClearRec, unauthClearReq)
	if unauthClearRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when non-admin clears another device push, got %d", unauthClearRec.Code)
	}

	otherOwnerAdmin, otherOwnerAdminToken, err := store.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      "other-owner",
		DeviceName:   "Other Owner Admin",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: generateTestEd25519PubB64(t),
		Capabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin},
	})
	if err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice other-owner admin: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE app_device SET capabilities_json = ? WHERE id = ?`, string(mustMarshalJSON(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})), otherOwnerAdmin.ID); err != nil {
		t.Fatalf("update other-owner admin caps: %v", err)
	}
	crossOwnerClearReq := httptest.NewRequestWithContext(ctx, http.MethodDelete, "/v1/app/devices/"+phoneNoAdmin.ID+"/push", http.NoBody)
	crossOwnerClearReq.Header.Set("Authorization", "Bearer "+otherOwnerAdminToken)
	crossOwnerClearRec := httptest.NewRecorder()
	h.ServeHTTP(crossOwnerClearRec, crossOwnerClearReq)
	if crossOwnerClearRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when cross-owner admin clears another owner's device push, got %d %s", crossOwnerClearRec.Code, crossOwnerClearRec.Body.String())
	}

	selfClearReq := httptest.NewRequestWithContext(ctx, http.MethodDelete, "/v1/app/devices/"+phoneNoAdmin.ID+"/push", http.NoBody)
	selfClearReq.Header.Set("Authorization", "Bearer "+phoneToken)
	selfClearRec := httptest.NewRecorder()
	h.ServeHTTP(selfClearRec, selfClearReq)
	if selfClearRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 when phone clears its own push via device route, got %d %s", selfClearRec.Code, selfClearRec.Body.String())
	}
	expectSystemFrame(t, sub, "device.push.changed")

	reRegForAdminReq := httptest.NewRequestWithContext(ctx, http.MethodPut, "/v1/app/device/push", bytes.NewReader(gwDeniedBody))
	reRegForAdminReq.Header.Set("Authorization", "Bearer "+phoneToken)
	reRegForAdminRec := httptest.NewRecorder()
	h.ServeHTTP(reRegForAdminRec, reRegForAdminReq)
	if reRegForAdminRec.Code != http.StatusOK {
		t.Fatalf("re-register push for admin clear status=%d", reRegForAdminRec.Code)
	}
	expectSystemFrame(t, sub, "device.push.changed")

	adminClearReq := httptest.NewRequestWithContext(ctx, http.MethodDelete, "/v1/app/devices/"+phoneNoAdmin.ID+"/push", http.NoBody)
	adminClearReq.Header.Set("Authorization", "Bearer "+adminToken)
	adminClearRec := httptest.NewRecorder()
	h.ServeHTTP(adminClearRec, adminClearReq)
	if adminClearRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 when admin clears phone push, got %d %s", adminClearRec.Code, adminClearRec.Body.String())
	}
	expectSystemFrame(t, sub, "device.push.changed")
	stillActive, found, gErr := store.GetDevice(ctx, phoneNoAdmin.ID)
	if gErr != nil || !found || !stillActive.Active() || stillActive.PushProvider != "" {
		t.Fatalf("expected phone still connected with cleared push, got found=%v dev=%+v err=%v", found, stillActive, gErr)
	}
}

func TestWSForegroundTracksMobileOnlyAndTriggersBackgroundCallback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openPushTestDB(t)
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	clk := durabletest.NewManualClock(time.Date(2026, 12, 25, 16, 0, 0, 0, time.UTC))
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: durablesqlite.NewApprovalCardStore(db),
		Clock:         clk.Now,
	})
	hub := turn.NewSessionHub(turn.SessionHubOptions{})

	var bgMu sync.Mutex
	bgEvents := make(chan string, 4)

	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = "http://127.0.0.1:8285"
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:   &cfg,
		Identity: identity,
		Store:    store,
		Hub:      hub,
		OnPhoneBackgrounded: func(_ context.Context, _ string, deviceID string) {
			bgMu.Lock()
			bgEvents <- deviceID
			bgMu.Unlock()
		},
		Clock: clk.Now,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	phone, phoneTok := seedDeviceWithCaps(t, db, store, "Pixel 9", appdevice.PlatformAndroid, []string{appdevice.CapabilityChat, appdevice.CapabilityNotifications})
	webDev, webTok := seedDeviceWithCaps(t, db, store, "Browser", appdevice.PlatformWeb, []string{appdevice.CapabilityChat})
	deskDev, deskTok := seedDeviceWithCaps(t, db, store, "MacBook", appdevice.PlatformMacOS, []string{appdevice.CapabilityChat})

	dialWS := func(token string) *websocket.Conn {
		t.Helper()
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/app/realtime"
		conn, resp, dErr := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
		})
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if dErr != nil {
			t.Fatalf("ws dial: %v", dErr)
		}
		return conn
	}

	sendFG := func(conn *websocket.Conn, active bool) {
		t.Helper()
		raw := mustMarshalJSON(t, turn.HubFrame{
			Stream:  turn.HubStreamSystem,
			Type:    "app.foreground",
			Payload: json.RawMessage(`{"active":` + map[bool]string{true: "true", false: "false"}[active] + `}`),
		})
		if wErr := conn.Write(ctx, websocket.MessageText, raw); wErr != nil {
			t.Fatalf("ws write app.foreground: %v", wErr)
		}
	}

	webConn := dialWS(webTok)
	defer func() { _ = webConn.Close(websocket.StatusNormalClosure, "done") }()
	deskConn := dialWS(deskTok)
	defer func() { _ = deskConn.Close(websocket.StatusNormalClosure, "done") }()
	phoneConn := dialWS(phoneTok)

	sendFG(webConn, true)
	sendFG(deskConn, true)
	sendFG(phoneConn, true)

	deadline := time.Now().Add(2 * time.Second)
	for !h.IsDeviceForeground(phone.ID) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !h.IsDeviceForeground(phone.ID) {
		t.Fatal("expected Android phone to be marked foreground")
	}
	if h.IsDeviceForeground(webDev.ID) {
		t.Fatal("browser socket must never count as foreground phone")
	}
	if h.IsDeviceForeground(deskDev.ID) {
		t.Fatal("desktop socket must never count as foreground phone")
	}

	_ = phoneConn.Close(websocket.StatusNormalClosure, "disconnect")
	select {
	case gotDevID := <-bgEvents:
		if gotDevID != phone.ID {
			t.Fatalf("background callback device=%q want %q", gotDevID, phone.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for background callback on phone disconnect")
	}
	if h.IsDeviceForeground(phone.ID) {
		t.Fatal("phone foreground state must clear immediately on disconnect")
	}
}

type testPushObserver struct {
	handlerRef *atomic.Pointer[appchannel.Handler]
}

func (o *testPushObserver) OnPushStateChanged(ownerID, deviceID, state, provider string) {
	if h := o.handlerRef.Load(); h != nil {
		h.PublishDevicePushChanged(ownerID, deviceID, state, provider)
	}
}

func (o *testPushObserver) OnPushTestResult(ownerID, deviceID, deliveryID, result string, afterMS int64) {
	if h := o.handlerRef.Load(); h != nil {
		h.PublishPushTestResult(ownerID, deviceID, deliveryID, result, afterMS)
	}
}

type testPublicIPResolver struct {
	ip net.IP
}

func (r testPublicIPResolver) LookupIP(_ context.Context, _ string) ([]net.IP, error) {
	return []net.IP{r.ip}, nil
}

func seedDeviceWithCaps(t *testing.T, db *sql.DB, store *appdevice.Store, name, platform string, caps []string) (dev *appdevice.Device, cred string) {
	t.Helper()
	var err error
	dev, cred, err = store.CreateBootstrapOwnerDevice(t.Context(), &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   name,
		Platform:     platform,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: generateTestEd25519PubB64(t),
		Capabilities: caps,
	})
	if err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice(%s): %v", name, err)
	}
	capsJSON := mustMarshalJSON(t, caps)
	if _, err := db.ExecContext(t.Context(), `UPDATE app_device SET capabilities_json = ? WHERE id = ?`, string(capsJSON), dev.ID); err != nil {
		t.Fatalf("update test device caps: %v", err)
	}
	dev.Capabilities = caps
	return dev, cred
}

func expectSystemFrame(t *testing.T, sub *turn.HubSubscription, wantType string) turn.HubFrame {
	t.Helper()
	timeout := time.After(2 * time.Second)
	for {
		select {
		case frame := <-sub.Frames():
			if frame.Stream == turn.HubStreamSystem && frame.Type == wantType {
				return frame
			}
		case <-timeout:
			t.Fatalf("timed out waiting for system frame %q", wantType)
		}
	}
}
