package appchannel_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/coder/websocket"
)

func registerTestEd25519Device(t *testing.T, devStore *appdevice.Store, platform string, caps []string) (*appdevice.Device, string, ed25519.PrivateKey) {
	t.Helper()
	ctx := t.Context()
	setupCode, _, err := devStore.CreatePairingCode(ctx, principal.OwnerID, "cli:owner")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	res, err := devStore.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
		SetupCode:             setupCode,
		DeviceName:            "Owner Phone",
		Platform:              platform,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
		RequestedCapabilities: caps,
	})
	if err != nil {
		t.Fatalf("RedeemPairingCode: %v", err)
	}
	if err := devStore.OnResolved(ctx, res.ApprovalCard, durable.ApprovalDecisionApproved); err != nil {
		t.Fatalf("OnResolved: %v", err)
	}
	status, err := devStore.ClaimPairingStatus(ctx, res.Request.ID, res.PollToken)
	if err != nil || status.Credential == "" {
		t.Fatalf("ClaimPairingStatus: err=%v status=%+v", err, status)
	}
	dev, err := devStore.AuthenticateDevice(ctx, status.Credential)
	if err != nil {
		t.Fatalf("AuthenticateDevice: %v", err)
	}
	return dev, status.Credential, priv
}

type liveWebLoginServer struct {
	db       *sql.DB
	store    *appdevice.Store
	ccStore  *configcontrol.Store
	identity *appdevice.ServerIdentity
	handler  *appchannel.Handler
	server   *httptest.Server
}

func startLiveWebLoginServer(t *testing.T, dbPath, dataDir string, clock func() time.Time) *liveWebLoginServer {
	t.Helper()
	db, err := dbsqlite.Open(t.Context(), dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	identity, err := appdevice.LoadOrCreateIdentity(dataDir)
	if err != nil {
		_ = db.Close()
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	var h *appchannel.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r)
	}))
	u, err := url.Parse(srv.URL)
	if err != nil {
		srv.Close()
		_ = db.Close()
		t.Fatalf("parse srv url: %v", err)
	}
	ccStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{
		Clock: clock,
		WebAuthn: &configcontrol.WebAuthnOptions{
			RPID:    u.Hostname(),
			Origins: []string{srv.URL},
		},
	})
	if err != nil {
		srv.Close()
		_ = db.Close()
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	devStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:               db,
		Identity:         identity,
		ApprovalCards:    durablesqlite.NewApprovalCardStore(db),
		Clock:            clock,
		WebAuthnVerifier: ccStore,
		HasPasskeyEnrolled: func(pCtx context.Context, deviceID string) (bool, error) {
			creds, cErr := ccStore.ListWebAuthnCredentials(pCtx, deviceID)
			if cErr != nil {
				return false, cErr
			}
			return len(creds) > 0, nil
		},
		OnDeviceRevoked: func(deviceID string) {
			if h != nil {
				h.CloseDeviceConnections(deviceID)
			}
		},
	})
	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = srv.URL
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	h, err = appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:   &cfg,
		Identity: identity,
		Store:    devStore,
		Hub:      hub,
		WebAuthn: ccStore,
		Clock:    clock,
	})
	if err != nil {
		srv.Close()
		_ = db.Close()
		t.Fatalf("NewHandler: %v", err)
	}
	return &liveWebLoginServer{
		db:       db,
		store:    devStore,
		ccStore:  ccStore,
		identity: identity,
		handler:  h,
		server:   srv,
	}
}

func (s *liveWebLoginServer) close() {
	s.server.Close()
	_ = s.db.Close()
}

type httpJSONResult struct {
	StatusCode int
	Header     http.Header
	cookies    []*http.Cookie
	raw        []byte
}

func (r httpJSONResult) Cookies() []*http.Cookie {
	return r.cookies
}

func doHTTPJSON(
	t *testing.T,
	method, rawURL string,
	headers map[string]string,
	cookies []*http.Cookie,
	body any,
) (res httpJSONResult, raw []byte) {
	t.Helper()
	var reader io.Reader = http.NoBody
	if body != nil {
		enc, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(enc)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, rawURL, reader)
	if err != nil {
		t.Fatalf("NewRequestWithContext %s %s: %v", method, rawURL, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do %s %s: %v", method, rawURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err = io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return httpJSONResult{
		StatusCode: resp.StatusCode,
		Header:     resp.Header.Clone(),
		cookies:    resp.Cookies(),
		raw:        raw,
	}, raw
}

func TestWebQRLoginStatusAllowsSameOriginGETWithoutOriginHeader(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aura.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema(), configcontrol.Schema())

	now := time.Date(2026, 12, 22, 6, 40, 0, 0, time.UTC)
	srv := startLiveWebLoginServer(t, dbPath, dir, func() time.Time { return now })
	defer srv.close()

	startResp, startRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/qr-login/start", map[string]string{
		"Origin": srv.server.URL,
	}, nil, nil)
	if startResp.StatusCode != http.StatusOK {
		t.Fatalf("start status = %d body=%s", startResp.StatusCode, string(startRaw))
	}
	var started struct {
		LoginID   string `json:"login_id"`
		PollToken string `json:"poll_token"`
	}
	if err := json.Unmarshal(startRaw, &started); err != nil {
		t.Fatalf("unmarshal start: %v", err)
	}

	okResp, okRaw := doHTTPJSON(t, http.MethodGet, srv.server.URL+"/v1/app/web/qr-login/"+started.LoginID+"/status", map[string]string{
		"Authorization":  "Bearer " + started.PollToken,
		"Sec-Fetch-Site": "same-origin",
	}, nil, nil)
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("same-origin GET without Origin = %d body=%s, want 200", okResp.StatusCode, string(okRaw))
	}

	crossResp, _ := doHTTPJSON(t, http.MethodGet, srv.server.URL+"/v1/app/web/qr-login/"+started.LoginID+"/status", map[string]string{
		"Authorization":  "Bearer " + started.PollToken,
		"Sec-Fetch-Site": "cross-site",
	}, nil, nil)
	if crossResp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site GET = %d, want 403", crossResp.StatusCode)
	}

	noHeaderResp, _ := doHTTPJSON(t, http.MethodGet, srv.server.URL+"/v1/app/web/qr-login/"+started.LoginID+"/status", map[string]string{
		"Authorization": "Bearer " + started.PollToken,
	}, nil, nil)
	if noHeaderResp.StatusCode != http.StatusForbidden {
		t.Fatalf("GET without Origin or Sec-Fetch-Site = %d, want 403", noHeaderResp.StatusCode)
	}

	cancelNoOriginResp, _ := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/qr-login/"+started.LoginID+"/cancel", map[string]string{
		"Authorization":  "Bearer " + started.PollToken,
		"Sec-Fetch-Site": "same-origin",
	}, nil, nil)
	if cancelNoOriginResp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST cancel without Origin = %d, want 403", cancelNoOriginResp.StatusCode)
	}
}

func TestWebQRLoginRestartLifecycleAndSessionWSRevocation(t *testing.T) {
	t.Parallel()
	manifest := loadGoldenContractManifest(t)
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aura.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema(), configcontrol.Schema())

	var nowUnix atomic.Int64
	nowUnix.Store(time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC).UnixNano())
	clock := func() time.Time { return time.Unix(0, nowUnix.Load()).UTC() }

	srv1 := startLiveWebLoginServer(t, dbPath, dir, clock)
	mobileDev, mobileBearer, mobilePriv := registerTestEd25519Device(t, srv1.store, appdevice.PlatformIOS, []string{
		appdevice.CapabilityChat,
		appdevice.CapabilityApprovals,
	})
	chromeUA := "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36"

	startResp, startRaw := doHTTPJSON(t, http.MethodPost, srv1.server.URL+"/v1/app/web/qr-login/start", map[string]string{
		"Origin":     srv1.server.URL,
		"User-Agent": chromeUA,
	}, nil, nil)
	if startResp.StatusCode != http.StatusOK {
		srv1.close()
		t.Fatalf("start status = %d body=%s", startResp.StatusCode, string(startRaw))
	}
	if startResp.Header.Get("Cache-Control") != "no-store" {
		srv1.close()
		t.Fatalf("expected Cache-Control: no-store on start")
	}
	assertResponseFieldsMatchManifest(t, &manifest, http.MethodPost, "/v1/app/web/qr-login/start", startRaw)
	var started struct {
		LoginID          string `json:"login_id"`
		PollToken        string `json:"poll_token"`
		QRURI            string `json:"qr_uri"`
		VerificationCode string `json:"verification_code"`
		ExpiresAt        string `json:"expires_at"`
	}
	if err := json.Unmarshal(startRaw, &started); err != nil {
		srv1.close()
		t.Fatalf("unmarshal start: %v", err)
	}
	if strings.Contains(started.QRURI, started.PollToken) || parsedQRHasSecretCode(t, started.QRURI) {
		srv1.close()
		t.Fatalf("qr_uri leaked secret: %q", started.QRURI)
	}
	parsedQR, err := url.Parse(started.QRURI)
	if err != nil || parsedQR.Scheme != "aura" || parsedQR.Host != "web-login" || parsedQR.Query().Get("fp") != srv1.identity.Fingerprint() || parsedQR.Query().Get("id") != started.LoginID {
		srv1.close()
		t.Fatalf("qr_uri missing id or fp: %q (err=%v)", started.QRURI, err)
	}

	inspectResp, inspectRaw := doHTTPJSON(t, http.MethodGet, srv1.server.URL+"/v1/app/web/qr-login/"+started.LoginID+"/inspect", map[string]string{
		"Authorization": "Bearer " + mobileBearer,
	}, nil, nil)
	if inspectResp.StatusCode != http.StatusOK {
		srv1.close()
		t.Fatalf("inspect status = %d body=%s", inspectResp.StatusCode, string(inspectRaw))
	}
	assertResponseFieldsMatchManifest(t, &manifest, http.MethodGet, "/v1/app/web/qr-login/:login_id/inspect", inspectRaw)
	var inspected struct {
		LoginID        string `json:"login_id"`
		State          string `json:"state"`
		BrowserLabel   string `json:"browser_label"`
		ClientIPPrefix string `json:"client_ip_prefix"`
	}
	_ = json.Unmarshal(inspectRaw, &inspected)
	if inspected.BrowserLabel != "Chrome on macOS" || inspected.ClientIPPrefix != "loopback" || inspected.State != "pending" {
		srv1.close()
		t.Fatalf("unexpected inspect payload: %+v", inspected)
	}

	badProofResp, badProofRaw := doHTTPJSON(t, http.MethodPost, srv1.server.URL+"/v1/app/web/qr-login/"+started.LoginID+"/approve", map[string]string{
		"Authorization": "Bearer " + mobileBearer,
	}, nil, map[string]any{
		"verification_code": started.VerificationCode,
		"unlock_proof": map[string]any{
			"nonce":         started.LoginID,
			"sig_format":    appdevice.SigFormatEd25519,
			"signature_b64": base64.StdEncoding.EncodeToString(make([]byte, 64)),
		},
	})
	assertStructuredError(t, &manifest, badProofResp.StatusCode, badProofResp.Header, badProofRaw, http.StatusForbidden)

	approveMsg := []byte("aura-web-qr-approve-v2\x00" + started.LoginID + "\x00" + mobileDev.ID + "\x00" + started.VerificationCode + "\x000")
	approveSig := ed25519.Sign(mobilePriv, approveMsg)
	approveResp, approveRaw := doHTTPJSON(t, http.MethodPost, srv1.server.URL+"/v1/app/web/qr-login/"+started.LoginID+"/approve", map[string]string{
		"Authorization": "Bearer " + mobileBearer,
	}, nil, map[string]any{
		"choice": started.VerificationCode,
		"unlock_proof": map[string]any{
			"nonce":         started.LoginID,
			"sig_format":    appdevice.SigFormatEd25519,
			"signature_b64": base64.StdEncoding.EncodeToString(approveSig),
		},
	})
	if approveResp.StatusCode != http.StatusOK {
		srv1.close()
		t.Fatalf("approve status = %d body=%s", approveResp.StatusCode, string(approveRaw))
	}
	assertResponseFieldsMatchManifest(t, &manifest, http.MethodPost, "/v1/app/web/qr-login/:login_id/approve", approveRaw)

	srv1.close()

	nowUnix.Add(int64(20 * time.Second))
	srv2 := startLiveWebLoginServer(t, dbPath, dir, clock)
	claimResp, claimRaw := doHTTPJSON(t, http.MethodGet, srv2.server.URL+"/v1/app/web/qr-login/"+started.LoginID+"/status", map[string]string{
		"Authorization": "Bearer " + started.PollToken,
		"Origin":        srv2.server.URL,
		"User-Agent":    chromeUA,
	}, nil, nil)
	if claimResp.StatusCode != http.StatusOK {
		srv2.close()
		t.Fatalf("claim status = %d body=%s", claimResp.StatusCode, string(claimRaw))
	}
	assertResponseFieldsMatchManifest(t, &manifest, http.MethodGet, "/v1/app/web/qr-login/:login_id/status", claimRaw)
	if len(claimResp.Cookies()) != 1 {
		srv2.close()
		t.Fatalf("expected 1 Set-Cookie on claim, got %d", len(claimResp.Cookies()))
	}
	cookieA := claimResp.Cookies()[0]
	if !cookieA.HttpOnly || cookieA.SameSite != http.SameSiteStrictMode {
		srv2.close()
		t.Fatalf("cookie attributes not hardened: %+v", cookieA)
	}
	var claimBody struct {
		State   string `json:"state"`
		Session struct {
			SessionID       string   `json:"session_id"`
			DeviceID        string   `json:"device_id"`
			Capabilities    []string `json:"capabilities"`
			CSRFToken       string   `json:"csrf_token"`
			PasskeyEnrolled bool     `json:"passkey_enrolled"`
		} `json:"session"`
	}
	_ = json.Unmarshal(claimRaw, &claimBody)
	if claimBody.State != "claimed" || claimBody.Session.SessionID == "" || claimBody.Session.CSRFToken == "" || claimBody.Session.PasskeyEnrolled {
		srv2.close()
		t.Fatalf("unexpected claim body: %+v", claimBody)
	}
	if slices.Contains(claimBody.Session.Capabilities, appdevice.CapabilityNodes) {
		srv2.close()
		t.Fatalf("claimed web session must never include nodes capability")
	}

	meResp1, meRaw1 := doHTTPJSON(t, http.MethodGet, srv2.server.URL+"/v1/app/web/me", nil, []*http.Cookie{cookieA}, nil)
	if meResp1.StatusCode != http.StatusOK {
		srv2.close()
		t.Fatalf("GET /v1/app/web/me status = %d body=%s", meResp1.StatusCode, string(meRaw1))
	}
	assertResponseFieldsMatchManifest(t, &manifest, http.MethodGet, "/v1/app/web/me", meRaw1)
	srv2.close()

	nowUnix.Add(int64(30 * time.Second))
	srv3 := startLiveWebLoginServer(t, dbPath, dir, clock)
	defer srv3.close()

	meResp2, meRaw2 := doHTTPJSON(t, http.MethodGet, srv3.server.URL+"/v1/app/web/me", nil, []*http.Cookie{cookieA}, nil)
	if meResp2.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/app/web/me after server restart status = %d body=%s", meResp2.StatusCode, string(meRaw2))
	}

	cliCode, _, err := srv3.store.CreateWebCLILoginCode(t.Context(), principal.OwnerID)
	if err != nil {
		t.Fatalf("CreateWebCLILoginCode: %v", err)
	}
	cliResp, cliRaw := doHTTPJSON(t, http.MethodPost, srv3.server.URL+"/v1/app/web/cli-login/redeem", map[string]string{
		"Origin":     srv3.server.URL,
		"User-Agent": "Mozilla/5.0 (X11; Linux x86_64; rv:128.0) Firefox/128.0",
	}, nil, map[string]any{"code": cliCode})
	if cliResp.StatusCode != http.StatusOK || len(cliResp.Cookies()) != 1 {
		t.Fatalf("cli-login/redeem status=%d cookies=%d body=%s", cliResp.StatusCode, len(cliResp.Cookies()), string(cliRaw))
	}
	assertResponseFieldsMatchManifest(t, &manifest, http.MethodPost, "/v1/app/web/cli-login/redeem", cliRaw)
	cookieB := cliResp.Cookies()[0]
	var cliBody struct {
		Kind    string `json:"kind"`
		Session struct {
			SessionID string `json:"session_id"`
			CSRFToken string `json:"csrf_token"`
		} `json:"session"`
	}
	_ = json.Unmarshal(cliRaw, &cliBody)

	wsURL := "ws" + strings.TrimPrefix(srv3.server.URL, "http") + "/v1/app/realtime"
	dialWS := func(c *http.Cookie) *websocket.Conn {
		t.Helper()
		hdr := http.Header{}
		hdr.Set("Cookie", c.String())
		hdr.Set("Origin", srv3.server.URL)
		hdr.Set("Sec-Fetch-Site", "same-origin")
		conn, resp, dErr := websocket.Dial(t.Context(), wsURL, &websocket.DialOptions{HTTPHeader: hdr})
		if dErr != nil {
			t.Fatalf("websocket.Dial: %v", dErr)
		}
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return conn
	}
	wsA := dialWS(cookieA)
	wsB := dialWS(cookieB)
	defer func() { _ = wsB.CloseNow() }()

	listResp, listRaw := doHTTPJSON(t, http.MethodGet, srv3.server.URL+"/v1/app/web/sessions", nil, []*http.Cookie{cookieA}, nil)
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/app/web/sessions status = %d body=%s", listResp.StatusCode, string(listRaw))
	}
	assertResponseFieldsMatchManifest(t, &manifest, http.MethodGet, "/v1/app/web/sessions", listRaw)
	if strings.Contains(string(listRaw), "session_sha256") || strings.Contains(string(listRaw), "csrf_sha256") {
		t.Fatalf("GET /v1/app/web/sessions leaked secret hash fields: %s", string(listRaw))
	}
	var listBody struct {
		Sessions []struct {
			SessionID       string `json:"session_id"`
			BrowserLabel    string `json:"browser_label"`
			ClientIPPrefix  string `json:"client_ip_prefix"`
			LoginMethod     string `json:"login_method"`
			PasskeyEnrolled bool   `json:"passkey_enrolled"`
			IsCurrent       bool   `json:"is_current"`
		} `json:"sessions"`
	}
	_ = json.Unmarshal(listRaw, &listBody)
	if len(listBody.Sessions) != 2 {
		t.Fatalf("expected 2 active sessions, got %d: %s", len(listBody.Sessions), string(listRaw))
	}
	currentCount := 0
	for _, item := range listBody.Sessions {
		if item.IsCurrent {
			currentCount++
			if item.SessionID != claimBody.Session.SessionID {
				t.Fatalf("wrong is_current session_id=%q want=%q", item.SessionID, claimBody.Session.SessionID)
			}
		}
	}
	if currentCount != 1 {
		t.Fatalf("currentCount = %d, want 1", currentCount)
	}

	noCSRFResp, noCSRFRaw := doHTTPJSON(t, http.MethodDelete, srv3.server.URL+"/v1/app/web/sessions/"+claimBody.Session.SessionID, map[string]string{
		"Origin": srv3.server.URL,
	}, []*http.Cookie{cookieA}, nil)
	assertStructuredError(t, &manifest, noCSRFResp.StatusCode, noCSRFResp.Header, noCSRFRaw, http.StatusForbidden)

	revResp, revRaw := doHTTPJSON(t, http.MethodDelete, srv3.server.URL+"/v1/app/web/sessions/"+claimBody.Session.SessionID, map[string]string{
		"Authorization": "Bearer " + mobileBearer,
	}, nil, nil)
	if revResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /v1/app/web/sessions/{id} status = %d body=%s", revResp.StatusCode, string(revRaw))
	}
	assertResponseFieldsMatchManifest(t, &manifest, http.MethodDelete, "/v1/app/web/sessions/:session_id", revRaw)

	readCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	var wsAErr error
	for wsAErr == nil {
		_, _, wsAErr = wsA.Read(readCtx)
	}
	if websocket.CloseStatus(wsAErr) != appchannel.WSCloseDeviceRevoked {
		t.Fatalf("wsA close status = %v, want %d (err=%v)", websocket.CloseStatus(wsAErr), appchannel.WSCloseDeviceRevoked, wsAErr)
	}

	pingRaw := mustJSON(t, map[string]any{"stream": "system", "type": "ping", "payload": map[string]any{"n": 1}})
	pingCtx, pingCancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer pingCancel()
	if err := wsB.Write(pingCtx, websocket.MessageText, pingRaw); err != nil {
		t.Fatalf("wsB should stay open after revoking session A: %v", err)
	}
	gotPong := false
	for range 3 {
		_, msgRaw, readErr := wsB.Read(pingCtx)
		if readErr != nil {
			t.Fatalf("wsB read failed while waiting for pong: %v", readErr)
		}
		if strings.Contains(string(msgRaw), `"pong"`) {
			gotPong = true
			break
		}
	}
	if !gotPong {
		t.Fatalf("expected pong on wsB")
	}

	meAfterResp, _ := doHTTPJSON(t, http.MethodGet, srv3.server.URL+"/v1/app/web/me", nil, []*http.Cookie{cookieA}, nil)
	if meAfterResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /v1/app/web/me after revoke status = %d, want 401", meAfterResp.StatusCode)
	}
	devA, found, err := srv3.store.GetDevice(t.Context(), claimBody.Session.DeviceID)
	if err != nil || !found || devA.Active() {
		t.Fatalf("expected passkey-less ephemeral web device A to be revoked: found=%v err=%v", found, err)
	}

	cliCode3, _, err := srv3.store.CreateWebCLILoginCode(t.Context(), principal.OwnerID)
	if err != nil {
		t.Fatalf("CreateWebCLILoginCode 3: %v", err)
	}
	cliResp3, _ := doHTTPJSON(t, http.MethodPost, srv3.server.URL+"/v1/app/web/cli-login/redeem", map[string]string{
		"Origin": srv3.server.URL,
	}, nil, map[string]any{"code": cliCode3})
	if cliResp3.StatusCode != http.StatusOK || len(cliResp3.Cookies()) != 1 {
		t.Fatalf("redeem 3 status = %d", cliResp3.StatusCode)
	}
	cookieC := cliResp3.Cookies()[0]

	revOthersResp, revOthersRaw := doHTTPJSON(t, http.MethodDelete, srv3.server.URL+"/v1/app/web/sessions", map[string]string{
		"Origin":      srv3.server.URL,
		"X-Aura-CSRF": cliBody.Session.CSRFToken,
	}, []*http.Cookie{cookieB}, nil)
	if revOthersResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /v1/app/web/sessions status = %d body=%s", revOthersResp.StatusCode, string(revOthersRaw))
	}
	assertResponseFieldsMatchManifest(t, &manifest, http.MethodDelete, "/v1/app/web/sessions", revOthersRaw)
	meBResp, _ := doHTTPJSON(t, http.MethodGet, srv3.server.URL+"/v1/app/web/me", nil, []*http.Cookie{cookieB}, nil)
	if meBResp.StatusCode != http.StatusOK {
		t.Fatalf("session B should stay active after revoking other sessions, got %d", meBResp.StatusCode)
	}
	meCResp, _ := doHTTPJSON(t, http.MethodGet, srv3.server.URL+"/v1/app/web/me", nil, []*http.Cookie{cookieC}, nil)
	if meCResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("session C should be revoked after DELETE /v1/app/web/sessions, got %d", meCResp.StatusCode)
	}
}

func TestWebQRLoginZeroGhostCancelRejectExpiryAndSecurityHTTP(t *testing.T) {
	t.Parallel()
	manifest := loadGoldenContractManifest(t)
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aura.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema(), configcontrol.Schema())

	var nowUnix atomic.Int64
	nowUnix.Store(time.Date(2026, 12, 21, 19, 0, 0, 0, time.UTC).UnixNano())
	srv := startLiveWebLoginServer(t, dbPath, dir, func() time.Time { return time.Unix(0, nowUnix.Load()).UTC() })
	defer srv.close()

	mobileDev, mobileBearer, mobilePriv := registerTestEd25519Device(t, srv.store, appdevice.PlatformAndroid, []string{
		appdevice.CapabilityChat,
		appdevice.CapabilityApprovals,
	})
	signQRApprove := func(loginID, choice string) map[string]any {
		msg := []byte("aura-web-qr-approve-v2\x00" + loginID + "\x00" + mobileDev.ID + "\x00" + choice + "\x000")
		return map[string]any{
			"choice": choice,
			"unlock_proof": map[string]any{
				"nonce":         loginID,
				"sig_format":    appdevice.SigFormatEd25519,
				"signature_b64": base64.StdEncoding.EncodeToString(ed25519.Sign(mobilePriv, msg)),
			},
		}
	}

	startQR := func() (loginID, pollToken, code string) {
		t.Helper()
		resp, raw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/qr-login/start", map[string]string{
			"Origin": srv.server.URL,
		}, nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("start status=%d body=%s", resp.StatusCode, string(raw))
		}
		var out struct {
			LoginID          string `json:"login_id"`
			PollToken        string `json:"poll_token"`
			VerificationCode string `json:"verification_code"`
		}
		_ = json.Unmarshal(raw, &out)
		return out.LoginID, out.PollToken, out.VerificationCode
	}

	countDevicesAndSessions := func() (int, int) {
		t.Helper()
		var webDevs, sessions int
		_ = srv.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM app_device WHERE platform = 'web'`).Scan(&webDevs)
		_ = srv.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM app_web_session`).Scan(&sessions)
		return webDevs, sessions
	}

	t.Run("cross-origin and missing origin rejected", func(t *testing.T) {
		for _, badOrigin := range []string{"", "https://evil.example"} {
			hdr := map[string]string{}
			if badOrigin != "" {
				hdr["Origin"] = badOrigin
			}
			resp, raw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/qr-login/start", hdr, nil, nil)
			assertStructuredError(t, &manifest, resp.StatusCode, resp.Header, raw, http.StatusForbidden)
			resp2, raw2 := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/cli-login/redeem", hdr, nil, map[string]any{"code": "aaaaaaaa-bbbbbbbb"})
			assertStructuredError(t, &manifest, resp2.StatusCode, resp2.Header, raw2, http.StatusForbidden)
		}
	})

	t.Run("cancel prevents late approve with zero ghost rows", func(t *testing.T) {
		id, poll, code := startQR()
		cancelResp, cancelRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/qr-login/"+id+"/cancel", map[string]string{
			"Origin":        srv.server.URL,
			"Authorization": "Bearer " + poll,
		}, nil, nil)
		if cancelResp.StatusCode != http.StatusOK {
			t.Fatalf("cancel status=%d body=%s", cancelResp.StatusCode, string(cancelRaw))
		}
		assertResponseFieldsMatchManifest(t, &manifest, http.MethodPost, "/v1/app/web/qr-login/:login_id/cancel", cancelRaw)

		lateResp, lateRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/qr-login/"+id+"/approve", map[string]string{
			"Authorization": "Bearer " + mobileBearer,
		}, nil, signQRApprove(id, code))
		assertStructuredError(t, &manifest, lateResp.StatusCode, lateResp.Header, lateRaw, http.StatusConflict)
		webDevs, sessions := countDevicesAndSessions()
		if webDevs != 0 || sessions != 0 {
			t.Fatalf("expected 0 ghost web devices/sessions, got devices=%d sessions=%d", webDevs, sessions)
		}
	})

	t.Run("reject leaves zero ghost rows", func(t *testing.T) {
		id, poll, _ := startQR()
		rejResp, rejRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/qr-login/"+id+"/reject", map[string]string{
			"Authorization": "Bearer " + mobileBearer,
		}, nil, nil)
		if rejResp.StatusCode != http.StatusOK {
			t.Fatalf("reject status=%d body=%s", rejResp.StatusCode, string(rejRaw))
		}
		assertResponseFieldsMatchManifest(t, &manifest, http.MethodPost, "/v1/app/web/qr-login/:login_id/reject", rejRaw)

		stResp, stRaw := doHTTPJSON(t, http.MethodGet, srv.server.URL+"/v1/app/web/qr-login/"+id+"/status", map[string]string{
			"Origin":        srv.server.URL,
			"Authorization": "Bearer " + poll,
		}, nil, nil)
		if stResp.StatusCode != http.StatusOK || !strings.Contains(string(stRaw), `"rejected"`) {
			t.Fatalf("status after reject = (%d, %s)", stResp.StatusCode, string(stRaw))
		}
		webDevs, sessions := countDevicesAndSessions()
		if webDevs != 0 || sessions != 0 {
			t.Fatalf("expected 0 ghost web devices/sessions after reject")
		}
	})

	t.Run("1st wrong verification choice cancels immediately", func(t *testing.T) {
		id, _, code := startQR()
		wrong := "11"
		if code == "11" {
			wrong = "22"
		}
		resp, raw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/qr-login/"+id+"/approve", map[string]string{
			"Authorization": "Bearer " + mobileBearer,
		}, nil, signQRApprove(id, wrong))
		assertStructuredError(t, &manifest, resp.StatusCode, resp.Header, raw, http.StatusConflict)
		resp2, raw2 := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/qr-login/"+id+"/approve", map[string]string{
			"Authorization": "Bearer " + mobileBearer,
		}, nil, signQRApprove(id, code))
		assertStructuredError(t, &manifest, resp2.StatusCode, resp2.Header, raw2, http.StatusConflict)
		nowUnix.Add(int64(65 * time.Minute))
	})

	t.Run("concurrent status claims mint exactly once and replay conflicts", func(t *testing.T) {
		id, poll, code := startQR()
		approveResp, _ := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/qr-login/"+id+"/approve", map[string]string{
			"Authorization": "Bearer " + mobileBearer,
		}, nil, signQRApprove(id, code))
		if approveResp.StatusCode != http.StatusOK {
			t.Fatalf("approve status = %d", approveResp.StatusCode)
		}

		const workers = 5
		statuses := make([]int, workers)
		var wg sync.WaitGroup
		startCh := make(chan struct{})
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-startCh
				req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.server.URL+"/v1/app/web/qr-login/"+id+"/status", http.NoBody)
				if err != nil {
					statuses[idx] = -1
					return
				}
				req.Header.Set("Origin", srv.server.URL)
				req.Header.Set("Authorization", "Bearer "+poll)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					statuses[idx] = -2
					return
				}
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
				_ = resp.Body.Close()
				statuses[idx] = resp.StatusCode
			}(i)
		}
		close(startCh)
		wg.Wait()

		okCount := 0
		conflictCount := 0
		for _, st := range statuses {
			switch st {
			case http.StatusOK:
				okCount++
			case http.StatusConflict:
				conflictCount++
			default:
				t.Fatalf("unexpected concurrent HTTP claim status: %d (all=%v)", st, statuses)
			}
		}
		if okCount != 1 || conflictCount != workers-1 {
			t.Fatalf("okCount=%d conflictCount=%d, want 1 and %d", okCount, conflictCount, workers-1)
		}

		replayResp, replayRaw := doHTTPJSON(t, http.MethodGet, srv.server.URL+"/v1/app/web/qr-login/"+id+"/status", map[string]string{
			"Origin":        srv.server.URL,
			"Authorization": "Bearer " + poll,
		}, nil, nil)
		assertStructuredError(t, &manifest, replayResp.StatusCode, replayResp.Header, replayRaw, http.StatusConflict)
	})

	t.Run("cli recovery 5-fail lockout returns 429", func(t *testing.T) {
		for i := range 4 {
			resp, raw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/cli-login/redeem", map[string]string{
				"Origin": srv.server.URL,
			}, nil, map[string]any{"code": "aaaaaaaa-bbbbbbbb"})
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("bad attempt %d status = %d body=%s", i+1, resp.StatusCode, string(raw))
			}
		}
		resp5, raw5 := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/cli-login/redeem", map[string]string{
			"Origin": srv.server.URL,
		}, nil, map[string]any{"code": "aaaaaaaa-bbbbbbbb"})
		assertStructuredError(t, &manifest, resp5.StatusCode, resp5.Header, raw5, http.StatusTooManyRequests)
	})

	t.Run("qr start rate limit returns 429", func(t *testing.T) {
		hit429 := false
		for range 40 {
			resp, raw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/qr-login/start", map[string]string{
				"Origin": srv.server.URL,
			}, nil, nil)
			if resp.StatusCode == http.StatusTooManyRequests {
				assertStructuredError(t, &manifest, resp.StatusCode, resp.Header, raw, http.StatusTooManyRequests)
				hit429 = true
				break
			}
		}
		if !hit429 {
			t.Fatalf("expected 429 rate limit on /v1/app/web/qr-login/start burst")
		}
	})
}

func TestWebLogoutEphemeralCleanupAndPasskeyPreservationHTTP(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aura.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema(), configcontrol.Schema())

	now := time.Date(2026, 12, 21, 21, 0, 0, 0, time.UTC)
	srv := startLiveWebLoginServer(t, dbPath, dir, func() time.Time { return now })
	defer srv.close()

	mobileDev, mobileBearer, mobilePriv := registerTestEd25519Device(t, srv.store, appdevice.PlatformIOS, []string{
		appdevice.CapabilityChat,
		appdevice.CapabilityApprovals,
	})

	claimQRSession := func() (cookie *http.Cookie, csrfToken, deviceID string) {
		t.Helper()
		startResp, startRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/qr-login/start", map[string]string{
			"Origin":     srv.server.URL,
			"User-Agent": "Mozilla/5.0 (X11; Linux x86_64) Chrome/125.0.0.0 Safari/537.36",
		}, nil, nil)
		if startResp.StatusCode != http.StatusOK {
			t.Fatalf("start status=%d body=%s", startResp.StatusCode, string(startRaw))
		}
		var started struct {
			LoginID          string `json:"login_id"`
			PollToken        string `json:"poll_token"`
			VerificationCode string `json:"verification_code"`
		}
		_ = json.Unmarshal(startRaw, &started)

		msg := []byte("aura-web-qr-approve-v2\x00" + started.LoginID + "\x00" + mobileDev.ID + "\x00" + started.VerificationCode + "\x000")
		appResp, appRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/qr-login/"+started.LoginID+"/approve", map[string]string{
			"Authorization": "Bearer " + mobileBearer,
		}, nil, map[string]any{
			"choice": started.VerificationCode,
			"unlock_proof": map[string]any{
				"nonce":         started.LoginID,
				"sig_format":    appdevice.SigFormatEd25519,
				"signature_b64": base64.StdEncoding.EncodeToString(ed25519.Sign(mobilePriv, msg)),
			},
		})
		if appResp.StatusCode != http.StatusOK {
			t.Fatalf("approve status=%d body=%s", appResp.StatusCode, string(appRaw))
		}

		claimResp, claimRaw := doHTTPJSON(t, http.MethodGet, srv.server.URL+"/v1/app/web/qr-login/"+started.LoginID+"/status", map[string]string{
			"Authorization": "Bearer " + started.PollToken,
			"Origin":        srv.server.URL,
		}, nil, nil)
		if claimResp.StatusCode != http.StatusOK || len(claimResp.Cookies()) != 1 {
			t.Fatalf("claim status=%d cookies=%d body=%s", claimResp.StatusCode, len(claimResp.Cookies()), string(claimRaw))
		}
		var claimed struct {
			Session struct {
				DeviceID  string `json:"device_id"`
				CSRFToken string `json:"csrf_token"`
			} `json:"session"`
		}
		_ = json.Unmarshal(claimRaw, &claimed)
		return claimResp.Cookies()[0], claimed.Session.CSRFToken, claimed.Session.DeviceID
	}

	countActiveWebDevices := func() int {
		t.Helper()
		var n int
		if err := srv.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM app_device WHERE platform = 'web' AND revoked_at = ''`).Scan(&n); err != nil {
			t.Fatalf("count active web devices: %v", err)
		}
		return n
	}

	cookie1, csrf1, _ := claimQRSession()
	if countActiveWebDevices() != 1 {
		t.Fatalf("active web devices before logout = %d, want 1", countActiveWebDevices())
	}
	logoutResp1, logoutRaw1 := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/logout", map[string]string{
		"Origin":      srv.server.URL,
		"X-Aura-CSRF": csrf1,
	}, []*http.Cookie{cookie1}, nil)
	if logoutResp1.StatusCode != http.StatusOK {
		t.Fatalf("logout ephemeral status=%d body=%s", logoutResp1.StatusCode, string(logoutRaw1))
	}
	if countActiveWebDevices() != 0 {
		t.Fatalf("active web devices after ephemeral logout = %d, want 0", countActiveWebDevices())
	}
	meAfter1, _ := doHTTPJSON(t, http.MethodGet, srv.server.URL+"/v1/app/web/me", nil, []*http.Cookie{cookie1}, nil)
	if meAfter1.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /v1/app/web/me after ephemeral logout = %d, want 401", meAfter1.StatusCode)
	}

	cookie2, csrf2, devID2 := claimQRSession()
	dev2, found, err := srv.store.GetDevice(t.Context(), devID2)
	if err != nil || !found {
		t.Fatalf("GetDevice(%s): found=%v err=%v", devID2, found, err)
	}
	u, err := url.Parse(srv.server.URL)
	if err != nil {
		t.Fatalf("parse srv URL: %v", err)
	}
	credIDB64, passkeyPriv := enrollTestES256Passkey(t, srv.ccStore, dev2, u.Hostname(), srv.server.URL)

	logoutResp2, logoutRaw2 := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/logout", map[string]string{
		"Origin":      srv.server.URL,
		"X-Aura-CSRF": csrf2,
	}, []*http.Cookie{cookie2}, nil)
	if logoutResp2.StatusCode != http.StatusOK {
		t.Fatalf("logout passkey status=%d body=%s", logoutResp2.StatusCode, string(logoutRaw2))
	}
	if countActiveWebDevices() != 1 {
		t.Fatalf("active web devices after passkey logout = %d, want 1 (preserved for passkey login)", countActiveWebDevices())
	}
	meAfter2, _ := doHTTPJSON(t, http.MethodGet, srv.server.URL+"/v1/app/web/me", nil, []*http.Cookie{cookie2}, nil)
	if meAfter2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /v1/app/web/me after passkey logout = %d, want 401", meAfter2.StatusCode)
	}

	beginResp, beginRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/auth/login/begin", map[string]string{
		"Origin": srv.server.URL,
	}, nil, map[string]any{"device_id": devID2})
	if beginResp.StatusCode != http.StatusOK {
		t.Fatalf("passkey login/begin after logout status=%d body=%s", beginResp.StatusCode, string(beginRaw))
	}
	var beginBody struct {
		Challenge string `json:"challenge"`
	}
	_ = json.Unmarshal(beginRaw, &beginBody)
	assertion := signTestWebAuthnES256(t, passkeyPriv, credIDB64, beginBody.Challenge, srv.server.URL, u.Hostname(), 0x01|0x04, 1)
	finishResp, finishRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/auth/login/finish", map[string]string{
		"Origin": srv.server.URL,
	}, nil, assertion)
	if finishResp.StatusCode != http.StatusOK || len(finishResp.Cookies()) != 1 {
		t.Fatalf("passkey login/finish after logout status=%d cookies=%d body=%s", finishResp.StatusCode, len(finishResp.Cookies()), string(finishRaw))
	}
}

func parsedQRHasSecretCode(t *testing.T, rawURI string) bool {
	t.Helper()
	u, err := url.Parse(rawURI)
	if err != nil {
		return true
	}
	for _, key := range []string{"code", "verification_code", "choice", "choices", "poll_token"} {
		if u.Query().Get(key) != "" {
			return true
		}
	}
	if u.Fragment != "" {
		if frag, fragErr := url.ParseQuery(u.Fragment); fragErr == nil {
			for _, key := range []string{"code", "verification_code", "choice", "choices", "poll_token"} {
				if frag.Get(key) != "" {
					return true
				}
			}
		}
	}
	return false
}
