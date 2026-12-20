package appchannel_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/coder/websocket"
)

type stubRuntimeMeta struct {
	meta appchannel.ServerRuntimeMeta
}

func (s *stubRuntimeMeta) RuntimeMeta(_ context.Context) appchannel.ServerRuntimeMeta {
	return s.meta
}

func enrollTestES256Passkey(t *testing.T, ccStore *configcontrol.Store, dev *appdevice.Device, rpID, origin string) (credIDB64 string, priv *ecdsa.PrivateKey) {
	t.Helper()
	var err error
	priv, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	opts, err := ccStore.BeginWebAuthnRegistration(t.Context(), dev)
	if err != nil {
		t.Fatalf("BeginWebAuthnRegistration: %v", err)
	}
	credID := []byte("web-passkey-cred-es256")
	credIDB64 = base64.RawURLEncoding.EncodeToString(credID)
	cd := mustJSON(t, map[string]any{
		"type":      "webauthn.create",
		"challenge": opts.Challenge,
		"origin":    origin,
	})
	attObj := buildTestAttestationObject(rpID, 0x01|0x04|0x40, 0, credID, buildTestES256COSEKey(t, &priv.PublicKey))
	if _, err := ccStore.FinishWebAuthnRegistration(t.Context(), dev, &configcontrol.WebAuthnRegistrationFinishRequest{
		ID:   credIDB64,
		Type: "public-key",
		Response: configcontrol.WebAuthnRegistrationResponse{
			ClientDataJSON:    base64.RawURLEncoding.EncodeToString(cd),
			AttestationObject: base64.RawURLEncoding.EncodeToString(attObj),
		},
	}); err != nil {
		t.Fatalf("FinishWebAuthnRegistration: %v", err)
	}
	return credIDB64, priv
}

func signTestWebAuthnES256(t *testing.T, priv *ecdsa.PrivateKey, credIDB64, challengeB64, origin, rpID string, flags byte, signCount uint32) configcontrol.WebAuthnAssertion {
	t.Helper()
	cd := mustJSON(t, map[string]any{
		"type":      "webauthn.get",
		"challenge": challengeB64,
		"origin":    origin,
	})
	ad := buildTestAuthData(rpID, flags, signCount)
	cdHash := sha256.Sum256(cd)
	signed := append(append([]byte(nil), ad...), cdHash[:]...)
	digest := sha256.Sum256(signed)
	sigDER, err := ecdsa.SignASN1(rand.Reader, priv, digest[:])
	if err != nil {
		t.Fatalf("SignASN1: %v", err)
	}
	return configcontrol.WebAuthnAssertion{
		CredentialID:      credIDB64,
		ClientDataJSON:    base64.RawURLEncoding.EncodeToString(cd),
		AuthenticatorData: base64.RawURLEncoding.EncodeToString(ad),
		Signature:         base64.RawURLEncoding.EncodeToString(sigDER),
	}
}

func TestWebAuthPasskeyLoginAndCredentialExchange(t *testing.T) {
	db, devStore, identity := openWebAdminTestDB(t)
	webDev, webBearer := registerTestWebDevice(t, devStore, appdevice.PlatformWeb, []string{
		appdevice.CapabilityChat,
		appdevice.CapabilityApprovals,
		appdevice.CapabilityConfigAdmin,
	})
	mobileDev, mobileBearer := registerTestWebDevice(t, devStore, appdevice.PlatformIOS, []string{
		appdevice.CapabilityChat,
	})
	_ = mobileDev

	const (
		httpsOrigin = "https://aura.kirana.dev"
		httpsRPID   = "aura.kirana.dev"
	)
	ccStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{
		WebAuthn: &configcontrol.WebAuthnOptions{
			RPID:    httpsRPID,
			Origins: []string{httpsOrigin},
		},
	})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	credIDB64, passkeyPriv := enrollTestES256Passkey(t, ccStore, webDev, httpsRPID, httpsOrigin)

	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = httpsOrigin
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:   &cfg,
		Identity: identity,
		Store:    devStore,
		WebAuthn: ccStore,
		RuntimeMeta: &stubRuntimeMeta{
			meta: appchannel.ServerRuntimeMeta{
				Profile:  "exec-linux",
				SafeMode: false,
				MeshStatus: appchannel.MeshStatusSummary{
					Enabled:      true,
					Role:         "primary",
					NodeName:     "vps-primary",
					IsLeader:     true,
					FencingEpoch: 3,
					PeerCount:    2,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	nonWebReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/web/session", http.NoBody)
	nonWebReq.Header.Set("Authorization", "Bearer "+mobileBearer)
	nonWebReq.Header.Set("Origin", httpsOrigin)
	nonWebRec := httptest.NewRecorder()
	h.ServeHTTP(nonWebRec, nonWebReq)
	if nonWebRec.Code != http.StatusForbidden {
		t.Fatalf("non-web /v1/app/web/session status = %d, want 403", nonWebRec.Code)
	}

	exchReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/web/session", http.NoBody)
	exchReq.Header.Set("Authorization", "Bearer "+webBearer)
	exchReq.Header.Set("Origin", httpsOrigin)
	exchRec := httptest.NewRecorder()
	h.ServeHTTP(exchRec, exchReq)
	if exchRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/app/web/session status = %d body=%s", exchRec.Code, exchRec.Body.String())
	}
	cookies := exchRec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected 1 Set-Cookie, got %d", len(cookies))
	}
	sessionCookie := cookies[0]
	if sessionCookie.Name != "__Host-aura_session" || !sessionCookie.HttpOnly || !sessionCookie.Secure || sessionCookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("unexpected HTTPS cookie attributes: %+v", sessionCookie)
	}
	var exchResp struct {
		DeviceID        string   `json:"device_id"`
		CSRFToken       string   `json:"csrf_token"`
		PasskeyEnrolled bool     `json:"passkey_enrolled"`
		Capabilities    []string `json:"capabilities"`
	}
	if err := json.Unmarshal(exchRec.Body.Bytes(), &exchResp); err != nil {
		t.Fatalf("decode exchange resp: %v", err)
	}
	if exchResp.DeviceID != webDev.ID || exchResp.CSRFToken == "" || !exchResp.PasskeyEnrolled {
		t.Fatalf("unexpected exchange payload: %+v", exchResp)
	}

	meReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/web/me", http.NoBody)
	meReq.AddCookie(sessionCookie)
	meRec := httptest.NewRecorder()
	h.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/web/me status = %d body=%s", meRec.Code, meRec.Body.String())
	}
	var meResp struct {
		DeviceID        string                       `json:"device_id"`
		CSRFToken       string                       `json:"csrf_token"`
		Profile         string                       `json:"profile"`
		PasskeyEnrolled bool                         `json:"passkey_enrolled"`
		MeshStatus      appchannel.MeshStatusSummary `json:"mesh_status"`
	}
	if err := json.Unmarshal(meRec.Body.Bytes(), &meResp); err != nil {
		t.Fatalf("decode /web/me: %v", err)
	}
	if meResp.DeviceID != webDev.ID || meResp.CSRFToken != exchResp.CSRFToken || meResp.Profile != "exec-linux" || !meResp.MeshStatus.IsLeader {
		t.Fatalf("unexpected /web/me payload: %+v", meResp)
	}

	logoutReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/web/logout", http.NoBody)
	logoutReq.AddCookie(sessionCookie)
	logoutReq.Header.Set("Origin", httpsOrigin)
	logoutReq.Header.Set("X-Aura-CSRF", exchResp.CSRFToken)
	logoutRec := httptest.NewRecorder()
	h.ServeHTTP(logoutRec, logoutReq)
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/app/web/logout status = %d body=%s", logoutRec.Code, logoutRec.Body.String())
	}
	if len(logoutRec.Result().Cookies()) == 0 || logoutRec.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatalf("expected logout to clear cookie")
	}

	afterLogoutReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/web/me", http.NoBody)
	afterLogoutReq.AddCookie(sessionCookie)
	afterLogoutRec := httptest.NewRecorder()
	h.ServeHTTP(afterLogoutRec, afterLogoutReq)
	if afterLogoutRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", afterLogoutRec.Code)
	}

	beginReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/web/auth/login/begin", bytes.NewReader(mustJSON(t, map[string]any{
		"device_id": webDev.ID,
	})))
	beginReq.Header.Set("Origin", httpsOrigin)
	beginRec := httptest.NewRecorder()
	h.ServeHTTP(beginRec, beginReq)
	if beginRec.Code != http.StatusOK {
		t.Fatalf("login/begin status = %d body=%s", beginRec.Code, beginRec.Body.String())
	}
	var beginResp struct {
		Challenge        string `json:"challenge"`
		RPID             string `json:"rpId"`
		UserVerification string `json:"userVerification"`
	}
	if err := json.Unmarshal(beginRec.Body.Bytes(), &beginResp); err != nil {
		t.Fatalf("decode login/begin: %v", err)
	}
	if beginResp.Challenge == "" || beginResp.RPID != httpsRPID || beginResp.UserVerification != "required" {
		t.Fatalf("unexpected login/begin payload: %+v", beginResp)
	}

	badUV := signTestWebAuthnES256(t, passkeyPriv, credIDB64, beginResp.Challenge, httpsOrigin, httpsRPID, 0x01, 1)
	badUVReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/web/auth/login/finish", bytes.NewReader(mustJSON(t, badUV)))
	badUVReq.Header.Set("Origin", httpsOrigin)
	badUVRec := httptest.NewRecorder()
	h.ServeHTTP(badUVRec, badUVReq)
	if badUVRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on missing UV flag, got %d", badUVRec.Code)
	}

	beginReq2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/web/auth/login/begin", http.NoBody)
	beginReq2.Header.Set("Origin", httpsOrigin)
	beginRec2 := httptest.NewRecorder()
	h.ServeHTTP(beginRec2, beginReq2)
	var beginResp2 struct {
		Challenge string `json:"challenge"`
	}
	_ = json.Unmarshal(beginRec2.Body.Bytes(), &beginResp2)

	validAssertion := signTestWebAuthnES256(t, passkeyPriv, credIDB64, beginResp2.Challenge, httpsOrigin, httpsRPID, 0x01|0x04, 1)
	finishReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/web/auth/login/finish", bytes.NewReader(mustJSON(t, validAssertion)))
	finishReq.Header.Set("Origin", httpsOrigin)
	finishRec := httptest.NewRecorder()
	h.ServeHTTP(finishRec, finishReq)
	if finishRec.Code != http.StatusOK {
		t.Fatalf("login/finish status = %d body=%s", finishRec.Code, finishRec.Body.String())
	}
	if len(finishRec.Result().Cookies()) != 1 || finishRec.Result().Cookies()[0].Name != "__Host-aura_session" {
		t.Fatalf("expected __Host-aura_session cookie from login/finish")
	}

	replayReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/web/auth/login/finish", bytes.NewReader(mustJSON(t, validAssertion)))
	replayReq.Header.Set("Origin", httpsOrigin)
	replayRec := httptest.NewRecorder()
	h.ServeHTTP(replayRec, replayReq)
	if replayRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on replayed login/finish challenge, got %d", replayRec.Code)
	}

	loopCfg := appchannel.Default()
	loopCfg.Enabled = true
	loopCfg.PublicBaseURL = "http://127.0.0.1:8285"
	loopHandler, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config: &loopCfg,
		Store:  devStore,
	})
	if err != nil {
		t.Fatalf("NewHandler loopback: %v", err)
	}
	loopReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/web/session", http.NoBody)
	loopReq.Header.Set("Authorization", "Bearer "+webBearer)
	loopReq.Header.Set("Origin", "http://127.0.0.1:8285")
	loopRec := httptest.NewRecorder()
	loopHandler.ServeHTTP(loopRec, loopReq)
	if loopRec.Code != http.StatusOK {
		t.Fatalf("loopback session exchange status = %d body=%s", loopRec.Code, loopRec.Body.String())
	}
	loopCookie := loopRec.Result().Cookies()[0]
	if loopCookie.Name != "aura_session" || !loopCookie.HttpOnly || loopCookie.Secure || loopCookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("unexpected loopback cookie attributes: %+v", loopCookie)
	}
}

func TestCookieAuthEnforcesOriginSecFetchSiteAndCSRF(t *testing.T) {
	_, devStore, _ := openWebAdminTestDB(t)
	_, webBearer := registerTestWebDevice(t, devStore, appdevice.PlatformWeb, []string{
		appdevice.CapabilityChat,
		appdevice.CapabilityNotifications,
	})
	_, mobileBearer := registerTestWebDevice(t, devStore, appdevice.PlatformAndroid, []string{
		appdevice.CapabilityChat,
		appdevice.CapabilityNotifications,
	})

	origin := "http://127.0.0.1:8285"
	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = origin
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config: &cfg,
		Store:  devStore,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	exchReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/web/session", http.NoBody)
	exchReq.Header.Set("Authorization", "Bearer "+webBearer)
	exchReq.Header.Set("Origin", origin)
	exchRec := httptest.NewRecorder()
	h.ServeHTTP(exchRec, exchReq)
	if exchRec.Code != http.StatusOK {
		t.Fatalf("exchange status = %d", exchRec.Code)
	}
	cookie := exchRec.Result().Cookies()[0]
	var exch struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(exchRec.Body.Bytes(), &exch)

	qReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/web/me?token="+webBearer, http.NoBody)
	qRec := httptest.NewRecorder()
	h.ServeHTTP(qRec, qReq)
	if qRec.Code != http.StatusUnauthorized {
		t.Fatalf("query ?token= status = %d, want 401", qRec.Code)
	}

	cases := []struct {
		name         string
		method       string
		path         string
		origin       string
		secFetchSite string
		csrf         string
		wantStatus   int
	}{
		{name: "missing origin", method: http.MethodDelete, path: "/v1/app/device/push", csrf: exch.CSRFToken, wantStatus: http.StatusForbidden},
		{name: "evil origin", method: http.MethodDelete, path: "/v1/app/device/push", origin: "https://evil.example", csrf: exch.CSRFToken, wantStatus: http.StatusForbidden},
		{name: "cross-site fetch-site", method: http.MethodDelete, path: "/v1/app/device/push", origin: origin, secFetchSite: "cross-site", csrf: exch.CSRFToken, wantStatus: http.StatusForbidden},
		{name: "missing csrf", method: http.MethodDelete, path: "/v1/app/device/push", origin: origin, secFetchSite: "same-origin", wantStatus: http.StatusForbidden},
		{name: "wrong csrf", method: http.MethodDelete, path: "/v1/app/device/push", origin: origin, secFetchSite: "same-origin", csrf: "wrong-token", wantStatus: http.StatusForbidden},
		{name: "valid cookie mutation", method: http.MethodDelete, path: "/v1/app/device/push", origin: origin, secFetchSite: "same-origin", csrf: exch.CSRFToken, wantStatus: http.StatusNoContent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, http.NoBody)
			req.AddCookie(cookie)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.secFetchSite != "" {
				req.Header.Set("Sec-Fetch-Site", tc.secFetchSite)
			}
			if tc.csrf != "" {
				req.Header.Set("X-Aura-CSRF", tc.csrf)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantStatus == http.StatusForbidden && !strings.Contains(rec.Body.String(), string(appchannel.ErrorCodeCSRFOrOriginRejected)) {
				t.Fatalf("expected csrf_or_origin_rejected, got %s", rec.Body.String())
			}
		})
	}

	bearerReq := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/v1/app/device/push", http.NoBody)
	bearerReq.Header.Set("Authorization", "Bearer "+mobileBearer)
	bearerRec := httptest.NewRecorder()
	h.ServeHTTP(bearerRec, bearerReq)
	if bearerRec.Code != http.StatusNoContent {
		t.Fatalf("Bearer native mutation status = %d, want 204", bearerRec.Code)
	}

	rotateCookieReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/auth/rotate", http.NoBody)
	rotateCookieReq.AddCookie(cookie)
	rotateCookieReq.Header.Set("Origin", origin)
	rotateCookieReq.Header.Set("Sec-Fetch-Site", "same-origin")
	rotateCookieReq.Header.Set("X-Aura-CSRF", exch.CSRFToken)
	rotateCookieRec := httptest.NewRecorder()
	h.ServeHTTP(rotateCookieRec, rotateCookieReq)
	if rotateCookieRec.Code != http.StatusForbidden {
		t.Fatalf("cookie POST /v1/app/auth/rotate status = %d, want 403; body=%s", rotateCookieRec.Code, rotateCookieRec.Body.String())
	}
}

func TestRealtimeWSRejectsCrossOriginCookieUpgrade(t *testing.T) {
	db, _, identity := openWebAdminTestDB(t)
	var h *appchannel.Handler
	devStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:       db,
		Identity: identity,
		OnDeviceRevoked: func(deviceID string) {
			if h != nil {
				h.CloseDeviceConnections(deviceID)
			}
		},
	})
	webDev, webBearer := registerTestWebDevice(t, devStore, appdevice.PlatformWeb, []string{
		appdevice.CapabilityChat,
	})
	_, mobileBearer := registerTestWebDevice(t, devStore, appdevice.PlatformIOS, []string{
		appdevice.CapabilityChat,
	})

	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	cfg := appchannel.Default()
	cfg.Enabled = true

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()

	cfg.PublicBaseURL = srv.URL
	var err error
	h, err = appchannel.NewHandler(&appchannel.HandlerOptions{
		Config: &cfg,
		Store:  devStore,
		Hub:    hub,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	exchangeSession := func() (*http.Cookie, string) {
		t.Helper()
		exchReq, reqErr := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/web/session", http.NoBody)
		if reqErr != nil {
			t.Fatalf("NewRequestWithContext: %v", reqErr)
		}
		exchReq.Header.Set("Authorization", "Bearer "+webBearer)
		exchReq.Header.Set("Origin", srv.URL)
		exchResp, doErr := http.DefaultClient.Do(exchReq)
		if doErr != nil {
			t.Fatalf("exchange request: %v", doErr)
		}
		defer func() { _ = exchResp.Body.Close() }()
		if exchResp.StatusCode != http.StatusOK || len(exchResp.Cookies()) != 1 {
			t.Fatalf("exchange status=%d cookies=%d", exchResp.StatusCode, len(exchResp.Cookies()))
		}
		var payload struct {
			CSRFToken string `json:"csrf_token"`
		}
		if decErr := json.NewDecoder(exchResp.Body).Decode(&payload); decErr != nil {
			t.Fatalf("decode exchange: %v", decErr)
		}
		return exchResp.Cookies()[0], payload.CSRFToken
	}

	sessionCookie, csrfToken := exchangeSession()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/app/realtime"

	for _, badOrigin := range []string{"", "https://attacker.example"} {
		hdr := http.Header{}
		hdr.Set("Cookie", sessionCookie.String())
		if badOrigin != "" {
			hdr.Set("Origin", badOrigin)
		}
		conn, resp, dialErr := websocket.Dial(t.Context(), wsURL, &websocket.DialOptions{HTTPHeader: hdr})
		if dialErr == nil {
			_ = conn.CloseNow()
			t.Fatalf("expected cookie WS with origin=%q to fail", badOrigin)
		}
		if resp != nil {
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("origin=%q status = %d, want 403", badOrigin, resp.StatusCode)
			}
		}
	}

	sameOriginHdr := http.Header{}
	sameOriginHdr.Set("Cookie", sessionCookie.String())
	sameOriginHdr.Set("Origin", srv.URL)
	sameOriginHdr.Set("Sec-Fetch-Site", "same-origin")
	logoutConn, logoutResp, err := websocket.Dial(t.Context(), wsURL, &websocket.DialOptions{HTTPHeader: sameOriginHdr})
	if err != nil {
		t.Fatalf("same-origin cookie WS dial failed: %v", err)
	}
	if logoutResp != nil && logoutResp.Body != nil {
		_ = logoutResp.Body.Close()
	}

	logoutReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/app/web/logout", http.NoBody)
	if err != nil {
		t.Fatalf("logout request: %v", err)
	}
	logoutReq.AddCookie(sessionCookie)
	logoutReq.Header.Set("Origin", srv.URL)
	logoutReq.Header.Set("Sec-Fetch-Site", "same-origin")
	logoutReq.Header.Set("X-Aura-CSRF", csrfToken)
	logoutHTTPResp, err := http.DefaultClient.Do(logoutReq)
	if err != nil {
		t.Fatalf("logout do: %v", err)
	}
	_ = logoutHTTPResp.Body.Close()
	if logoutHTTPResp.StatusCode != http.StatusOK {
		t.Fatalf("logout status = %d, want 200", logoutHTTPResp.StatusCode)
	}
	logoutReadCtx, logoutCancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer logoutCancel()
	var logoutReadErr error
	for logoutReadErr == nil {
		_, _, logoutReadErr = logoutConn.Read(logoutReadCtx)
	}
	if websocket.CloseStatus(logoutReadErr) != appchannel.WSCloseDeviceRevoked {
		t.Fatalf("expected close status %d on web logout, got %v (err=%v)", appchannel.WSCloseDeviceRevoked, websocket.CloseStatus(logoutReadErr), logoutReadErr)
	}

	sessionCookie2, _ := exchangeSession()
	sameOriginHdr2 := http.Header{}
	sameOriginHdr2.Set("Cookie", sessionCookie2.String())
	sameOriginHdr2.Set("Origin", srv.URL)
	sameOriginHdr2.Set("Sec-Fetch-Site", "same-origin")
	webConn, webResp, err := websocket.Dial(t.Context(), wsURL, &websocket.DialOptions{HTTPHeader: sameOriginHdr2})
	if err != nil {
		t.Fatalf("second same-origin cookie WS dial failed: %v", err)
	}
	if webResp != nil && webResp.Body != nil {
		_ = webResp.Body.Close()
	}

	bearerHdr := http.Header{}
	bearerHdr.Set("Authorization", "Bearer "+mobileBearer)
	mobileConn, mobileResp, err := websocket.Dial(t.Context(), wsURL, &websocket.DialOptions{HTTPHeader: bearerHdr})
	if err != nil {
		t.Fatalf("Bearer native WS dial failed: %v", err)
	}
	if mobileResp != nil && mobileResp.Body != nil {
		_ = mobileResp.Body.Close()
	}
	_ = mobileConn.Close(websocket.StatusNormalClosure, "done")

	if _, err := devStore.RevokeDevice(t.Context(), webDev.ID); err != nil {
		t.Fatalf("RevokeDevice: %v", err)
	}
	readCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	var readErr error
	for readErr == nil {
		_, _, readErr = webConn.Read(readCtx)
	}
	if websocket.CloseStatus(readErr) != appchannel.WSCloseDeviceRevoked {
		t.Fatalf("expected close status %d on device revocation, got %v (err=%v)", appchannel.WSCloseDeviceRevoked, websocket.CloseStatus(readErr), readErr)
	}
}
