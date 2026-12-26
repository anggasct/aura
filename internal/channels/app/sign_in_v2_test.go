package appchannel_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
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
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/coder/websocket"
)

type stepAtomicClock struct {
	unixNano atomic.Int64
}

func newStepAtomicClock(t time.Time) *stepAtomicClock {
	c := &stepAtomicClock{}
	c.unixNano.Store(t.UTC().UnixNano())
	return c
}

func (c *stepAtomicClock) Now() time.Time {
	return time.Unix(0, c.unixNano.Load()).UTC()
}

func (c *stepAtomicClock) Advance(d time.Duration) {
	c.unixNano.Add(int64(d))
}

type spyInboxNotifier struct {
	mu     sync.Mutex
	alerts []appchannel.SecurityAlert
}

func (s *spyInboxNotifier) NotifySecurityAlert(_ context.Context, alert *appchannel.SecurityAlert) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if alert != nil {
		s.alerts = append(s.alerts, *alert)
	}
	return nil
}

func (s *spyInboxNotifier) snapshot() []appchannel.SecurityAlert {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.alerts)
}

type richWebLoginServer struct {
	db          *sql.DB
	store       *appdevice.Store
	ccStore     *configcontrol.Store
	secretStore *configcontrol.SecretStore
	identity    *appdevice.ServerIdentity
	handler     *appchannel.Handler
	server      *httptest.Server
	spyInbox    *spyInboxNotifier
}

func startRichWebLoginServer(
	t *testing.T,
	dbPath, dataDir string,
	clock func() time.Time,
	mutateCfg func(*appchannel.Config),
) *richWebLoginServer {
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
	kek := make([]byte, secret.VaultKeySize)
	for i := range kek {
		kek[i] = byte(i + 1)
	}
	secretStore, err := configcontrol.NewSecretStore(db, configcontrol.SecretStoreOptions{
		KEK:   kek,
		Clock: clock,
	})
	if err != nil {
		srv.Close()
		_ = db.Close()
		t.Fatalf("configcontrol.NewSecretStore: %v", err)
	}
	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = srv.URL
	if mutateCfg != nil {
		mutateCfg(&cfg)
	}
	devStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:               db,
		Identity:         identity,
		ApprovalCards:    durablesqlite.NewApprovalCardStore(db),
		Clock:            clock,
		DeviceIdleExpiry: time.Duration(cfg.DeviceIdleExpiry),
		WebSessionPolicy: func() (int, int) {
			return cfg.Web.StayDays, cfg.Web.MaxDays
		},
		WebAuthnVerifier: ccStore,
		HasPasskeyEnrolled: func(pCtx context.Context, deviceID string) (bool, error) {
			creds, cErr := ccStore.ListWebAuthnCredentials(pCtx, deviceID)
			if cErr != nil {
				return false, cErr
			}
			return len(creds) > 0, nil
		},
		OnDeviceRevokedNotice: func(deviceID, byLabel string, revokedAt time.Time) {
			if h != nil {
				h.CloseDeviceConnectionsWithNotice(t.Context(), deviceID, byLabel, revokedAt)
			}
		},
	})
	spy := &spyInboxNotifier{}
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	h, err = appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:        &cfg,
		Identity:      identity,
		Store:         devStore,
		Hub:           hub,
		WebAuthn:      ccStore,
		DraftKeys:     secretStore,
		InboxNotifier: spy,
		Clock:         clock,
	})
	if err != nil {
		srv.Close()
		_ = db.Close()
		t.Fatalf("NewHandler: %v", err)
	}
	return &richWebLoginServer{
		db:          db,
		store:       devStore,
		ccStore:     ccStore,
		secretStore: secretStore,
		identity:    identity,
		handler:     h,
		server:      srv,
		spyInbox:    spy,
	}
}

func (s *richWebLoginServer) close() {
	s.server.Close()
	_ = s.db.Close()
}

func TestResolveClientNetworkProxyMatrix(t *testing.T) {
	t.Parallel()
	trusted, err := appchannel.ParseTrustedProxies([]string{"127.0.0.1/32", "10.0.0.0/8"})
	if err != nil {
		t.Fatalf("ParseTrustedProxies: %v", err)
	}

	makeReq := func(remoteAddr string, headers map[string]string) *http.Request {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/app/web/qr-login/start", http.NoBody)
		req.RemoteAddr = remoteAddr
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		return req
	}

	tests := []struct {
		name       string
		proxies    string
		hdrName    string
		remoteAddr string
		headers    map[string]string
		wantWhere  string
		wantBucket string
		wantPrefix string
	}{
		{
			name:       "untrusted_peer_ignores_spoofed_xff_and_fails_closed_unknown",
			remoteAddr: "192.168.1.50:1234",
			headers:    map[string]string{"X-Forwarded-For": "10.0.0.1"},
			wantWhere:  appdevice.WebWhereKindUnknown,
			wantBucket: "192.168.1.50/32",
			wantPrefix: "192.168.1.0/24",
		},
		{
			name:       "direct_private_home",
			remoteAddr: "192.168.1.50:1234",
			wantWhere:  appdevice.WebWhereKindHome,
			wantBucket: "192.168.1.50/32",
			wantPrefix: "192.168.1.0/24",
		},
		{
			name:       "direct_loopback_home",
			remoteAddr: "127.0.0.1:4321",
			wantWhere:  appdevice.WebWhereKindHome,
			wantBucket: "127.0.0.1/32",
			wantPrefix: "loopback",
		},
		{
			name:       "direct_public_outside",
			remoteAddr: "203.0.113.42:9999",
			wantWhere:  appdevice.WebWhereKindOutside,
			wantBucket: "203.0.113.42/32",
			wantPrefix: "203.0.113.0/24",
		},
		{
			name:       "trusted_proxy_right_to_left_stops_at_first_untrusted_ip",
			hdrName:    "X-Forwarded-For",
			remoteAddr: "127.0.0.1:8080",
			headers:    map[string]string{"X-Forwarded-For": "198.51.100.1, 203.0.113.9, 10.2.3.4"},
			wantWhere:  appdevice.WebWhereKindOutside,
			wantBucket: "203.0.113.9/32",
			wantPrefix: "203.0.113.0/24",
		},
		{
			name:       "trusted_proxy_missing_header_fails_closed_unknown",
			hdrName:    "X-Forwarded-For",
			remoteAddr: "127.0.0.1:8080",
			wantWhere:  appdevice.WebWhereKindUnknown,
			wantBucket: "127.0.0.1/32",
			wantPrefix: "loopback",
		},
		{
			name:       "trusted_proxy_malformed_header_fails_closed_unknown",
			hdrName:    "X-Forwarded-For",
			remoteAddr: "127.0.0.1:8080",
			headers:    map[string]string{"X-Forwarded-For": "not-an-ip, 203.0.113.9"},
			wantWhere:  appdevice.WebWhereKindUnknown,
			wantBucket: "127.0.0.1/32",
			wantPrefix: "loopback",
		},
		{
			name:       "trusted_proxy_rfc7239_forwarded_ipv6",
			hdrName:    "Forwarded",
			remoteAddr: "127.0.0.1:8080",
			headers:    map[string]string{"Forwarded": `for="[2001:db8:1234:5678::1]:443";proto=https`},
			wantWhere:  appdevice.WebWhereKindOutside,
			wantBucket: "2001:db8:1234:5678::/64",
			wantPrefix: "2001:db8:1234::/48",
		},
		{
			name:       "trusted_proxy_x_real_ip_private_home",
			hdrName:    "X-Real-IP",
			remoteAddr: "127.0.0.1:8080",
			headers:    map[string]string{"X-Real-IP": "192.168.50.11"},
			wantWhere:  appdevice.WebWhereKindHome,
			wantBucket: "192.168.50.11/32",
			wantPrefix: "192.168.50.0/24",
		},
		{
			name:       "relay_session_outside",
			remoteAddr: "relay-session:abcd1234",
			wantWhere:  appdevice.WebWhereKindOutside,
			wantBucket: "relay",
			wantPrefix: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			prefixes := trusted
			if tc.hdrName == "" && tc.remoteAddr == "127.0.0.1:4321" {
				prefixes = nil
			}
			got := appchannel.ResolveClientNetwork(makeReq(tc.remoteAddr, tc.headers), prefixes, tc.hdrName)
			if got.WhereKind != tc.wantWhere || got.NetworkBucket != tc.wantBucket || got.ClientIPPrefix != tc.wantPrefix {
				t.Fatalf("ResolveClientNetwork = %+v, want where=%q bucket=%q prefix=%q", got, tc.wantWhere, tc.wantBucket, tc.wantPrefix)
			}
		})
	}
}

func TestWebLoginOptions426ExemptAndZeroOracle(t *testing.T) {
	t.Parallel()
	manifest := loadGoldenContractManifest(t)
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aura.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema(), configcontrol.Schema())

	now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	srv := startRichWebLoginServer(t, dbPath, dir, func() time.Time { return now }, func(c *appchannel.Config) {
		c.Web.StayDays = 21
		c.Web.MaxDays = 90
	})
	defer srv.close()

	resp1, raw1 := doHTTPJSON(t, http.MethodGet, srv.server.URL+"/v1/app/web/login-options", map[string]string{
		"X-Aura-Client-Platform": "android",
		"X-Aura-Client-Version":  "0.0.1",
	}, nil, nil)
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("login-options must be 426-exempt, got %d body=%s", resp1.StatusCode, string(raw1))
	}
	assertResponseFieldsMatchManifest(t, &manifest, http.MethodGet, "/v1/app/web/login-options", raw1)
	var opt1 struct {
		Initialized         bool `json:"initialized"`
		FingerprintPossible bool `json:"fingerprint_possible"`
		StayDays            int  `json:"stay_days"`
		MaxDays             int  `json:"max_days"`
	}
	_ = json.Unmarshal(raw1, &opt1)
	if opt1.Initialized || !opt1.FingerprintPossible || opt1.StayDays != 21 || opt1.MaxDays != 90 {
		t.Fatalf("unexpected pre-owner login-options: %+v", opt1)
	}
	if strings.Contains(string(raw1), "hostname") {
		t.Fatalf("login-options must omit server hostname: %s", string(raw1))
	}

	_, _, _ = registerTestEd25519Device(t, srv.store, appdevice.PlatformIOS, []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals})
	resp2, raw2 := doHTTPJSON(t, http.MethodGet, srv.server.URL+"/v1/app/web/login-options", nil, nil, nil)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("login-options after owner status = %d", resp2.StatusCode)
	}
	var opt2 struct {
		Initialized         bool `json:"initialized"`
		FingerprintPossible bool `json:"fingerprint_possible"`
	}
	_ = json.Unmarshal(raw2, &opt2)
	if !opt2.Initialized || !opt2.FingerprintPossible {
		t.Fatalf("expected initialized=true and fingerprint_possible=true on loopback even without enrolled passkeys: %+v", opt2)
	}

	lanResp, lanRaw := doHTTPJSON(t, http.MethodGet, srv.server.URL+"/v1/app/web/login-options", map[string]string{
		"Origin": "http://192.168.1.50:8285",
	}, nil, nil)
	if lanResp.StatusCode != http.StatusOK {
		t.Fatalf("login-options non-secure origin status = %d", lanResp.StatusCode)
	}
	var optLAN struct {
		FingerprintPossible bool `json:"fingerprint_possible"`
	}
	_ = json.Unmarshal(lanRaw, &optLAN)
	if optLAN.FingerprintPossible {
		t.Fatalf("expected fingerprint_possible=false on non-loopback http origin")
	}

	v6Req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/web/login-options", http.NoBody)
	v6Req.Host = "[::1]"
	v6Rec := httptest.NewRecorder()
	srv.handler.ServeHTTP(v6Rec, v6Req)
	if v6Rec.Code != http.StatusOK {
		t.Fatalf("login-options [::1] status = %d", v6Rec.Code)
	}
	var optV6 struct {
		FingerprintPossible bool `json:"fingerprint_possible"`
	}
	_ = json.Unmarshal(v6Rec.Body.Bytes(), &optV6)
	if !optV6.FingerprintPossible {
		t.Fatalf("expected fingerprint_possible=true on bare [::1] host")
	}
}

func TestWebDraftKeyCookieOnlyHKDFAndRotation(t *testing.T) {
	t.Parallel()
	manifest := loadGoldenContractManifest(t)
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aura.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema(), configcontrol.Schema())

	now := time.Date(2026, 12, 26, 9, 30, 0, 0, time.UTC)
	srv := startRichWebLoginServer(t, dbPath, dir, func() time.Time { return now }, nil)
	defer srv.close()

	_, mobileBearer, _ := registerTestEd25519Device(t, srv.store, appdevice.PlatformIOS, []string{appdevice.CapabilityChat})
	unauthResp, _ := doHTTPJSON(t, http.MethodGet, srv.server.URL+"/v1/app/web/draft-key", nil, nil, nil)
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth /draft-key status = %d, want 401", unauthResp.StatusCode)
	}
	bearerResp, _ := doHTTPJSON(t, http.MethodGet, srv.server.URL+"/v1/app/web/draft-key", map[string]string{
		"Authorization": "Bearer " + mobileBearer,
	}, nil, nil)
	if bearerResp.StatusCode != http.StatusForbidden {
		t.Fatalf("bearer /draft-key status = %d, want 403", bearerResp.StatusCode)
	}

	cliCode, _, err := srv.store.CreateWebCLILoginCode(t.Context(), principal.OwnerID)
	if err != nil {
		t.Fatalf("CreateWebCLILoginCode: %v", err)
	}
	cliResp, _ := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/cli-login/redeem", map[string]string{
		"Origin": srv.server.URL,
	}, nil, map[string]any{"code": cliCode})
	if cliResp.StatusCode != http.StatusOK || len(cliResp.Cookies()) != 1 {
		t.Fatalf("cli-login/redeem status=%d", cliResp.StatusCode)
	}
	cookie := cliResp.Cookies()[0]

	dkResp1, dkRaw1 := doHTTPJSON(t, http.MethodGet, srv.server.URL+"/v1/app/web/draft-key", nil, []*http.Cookie{cookie}, nil)
	if dkResp1.StatusCode != http.StatusOK {
		t.Fatalf("GET /draft-key status=%d body=%s", dkResp1.StatusCode, string(dkRaw1))
	}
	assertResponseFieldsMatchManifest(t, &manifest, http.MethodGet, "/v1/app/web/draft-key", dkRaw1)
	var dk1 struct {
		KeyB64     string `json:"key_b64"`
		KeyVersion int    `json:"key_version"`
	}
	_ = json.Unmarshal(dkRaw1, &dk1)
	rawBytes, decErr := base64.StdEncoding.DecodeString(dk1.KeyB64)
	if decErr != nil || len(rawBytes) != 32 || dk1.KeyVersion != 1 {
		t.Fatalf("unexpected draft key response: %+v (len=%d err=%v)", dk1, len(rawBytes), decErr)
	}

	if _, _, rotErr := srv.secretStore.RotateDraftMasterKey(t.Context(), "owner"); rotErr != nil {
		t.Fatalf("RotateDraftMasterKey: %v", rotErr)
	}
	dkResp2, dkRaw2 := doHTTPJSON(t, http.MethodGet, srv.server.URL+"/v1/app/web/draft-key", nil, []*http.Cookie{cookie}, nil)
	if dkResp2.StatusCode != http.StatusOK {
		t.Fatalf("GET /draft-key after rotate status=%d", dkResp2.StatusCode)
	}
	var dk2 struct {
		KeyB64     string `json:"key_b64"`
		KeyVersion int    `json:"key_version"`
	}
	_ = json.Unmarshal(dkRaw2, &dk2)
	if dk2.KeyVersion != 2 || dk2.KeyB64 == dk1.KeyB64 {
		t.Fatalf("expected rotated draft key version 2 and new key: dk1=%+v dk2=%+v", dk1, dk2)
	}
}

func TestQRLoginMandatoryV2ProofV1CompatLockoutAndInboxSpy(t *testing.T) {
	t.Parallel()
	manifest := loadGoldenContractManifest(t)
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aura.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema(), configcontrol.Schema())

	clk := newStepAtomicClock(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
	srv1 := startRichWebLoginServer(t, dbPath, dir, clk.Now, func(c *appchannel.Config) {
		c.TrustedProxies = []string{"127.0.0.1/32"}
		c.ClientIPHeader = "X-Forwarded-For"
	})

	mobileDev, mobileBearer, mobilePriv := registerTestEd25519Device(t, srv1.store, appdevice.PlatformAndroid, []string{
		appdevice.CapabilityChat,
		appdevice.CapabilityApprovals,
	})

	capResp, capRaw := doHTTPJSON(t, http.MethodGet, srv1.server.URL+"/v1/app/system/capabilities", map[string]string{
		"Authorization": "Bearer " + mobileBearer,
	}, nil, nil)
	if capResp.StatusCode != http.StatusOK {
		srv1.close()
		t.Fatalf("capabilities status=%d body=%s", capResp.StatusCode, string(capRaw))
	}
	var caps struct {
		APILevel int      `json:"api_level"`
		Features []string `json:"features"`
	}
	_ = json.Unmarshal(capRaw, &caps)
	if caps.APILevel != 3 || !slices.Contains(caps.Features, "web_signin.v2") {
		srv1.close()
		t.Fatalf("expected api_level=3 and web_signin.v2, got %+v", caps)
	}

	startResp, startRaw := doHTTPJSON(t, http.MethodPost, srv1.server.URL+"/v1/app/web/qr-login/start", map[string]string{
		"Origin":          srv1.server.URL,
		"X-Forwarded-For": "203.0.113.88",
	}, nil, map[string]any{"stay": true})
	if startResp.StatusCode != http.StatusOK {
		srv1.close()
		t.Fatalf("start status=%d body=%s", startResp.StatusCode, string(startRaw))
	}
	var started struct {
		LoginID          string `json:"login_id"`
		VerificationCode string `json:"verification_code"`
		Stay             bool   `json:"stay"`
	}
	_ = json.Unmarshal(startRaw, &started)
	if !started.Stay {
		srv1.close()
		t.Fatalf("expected stay=true on started qr")
	}

	inspectResp, inspectRaw := doHTTPJSON(t, http.MethodGet, srv1.server.URL+"/v1/app/web/qr-login/"+started.LoginID+"/inspect", map[string]string{
		"Authorization": "Bearer " + mobileBearer,
	}, nil, nil)
	if inspectResp.StatusCode != http.StatusOK {
		srv1.close()
		t.Fatalf("inspect status=%d", inspectResp.StatusCode)
	}
	var inspected struct {
		WhereKind string   `json:"where_kind"`
		Choices   []string `json:"choices"`
		Stay      bool     `json:"stay"`
	}
	_ = json.Unmarshal(inspectRaw, &inspected)
	if inspected.WhereKind != appdevice.WebWhereKindOutside || len(inspected.Choices) != 3 || !inspected.Stay {
		srv1.close()
		t.Fatalf("unexpected inspect payload: %+v", inspected)
	}

	noProofResp, noProofRaw := doHTTPJSON(t, http.MethodPost, srv1.server.URL+"/v1/app/web/qr-login/"+started.LoginID+"/approve", map[string]string{
		"Authorization": "Bearer " + mobileBearer,
	}, nil, map[string]any{"choice": started.VerificationCode})
	assertStructuredError(t, &manifest, noProofResp.StatusCode, noProofResp.Header, noProofRaw, http.StatusForbidden)

	v1Msg := []byte("aura-web-qr-approve-v1\x00" + started.LoginID + "\x00" + mobileDev.ID + "\x00" + started.VerificationCode)
	v1Proof := map[string]any{
		"nonce":         started.LoginID,
		"sig_format":    appdevice.SigFormatEd25519,
		"signature_b64": base64.StdEncoding.EncodeToString(ed25519.Sign(mobilePriv, v1Msg)),
	}
	v1BlockedResp, v1BlockedRaw := doHTTPJSON(t, http.MethodPost, srv1.server.URL+"/v1/app/web/qr-login/"+started.LoginID+"/approve", map[string]string{
		"Authorization": "Bearer " + mobileBearer,
	}, nil, map[string]any{
		"choice":       started.VerificationCode,
		"unlock_proof": v1Proof,
	})
	assertStructuredError(t, &manifest, v1BlockedResp.StatusCode, v1BlockedResp.Header, v1BlockedRaw, http.StatusForbidden)

	v1LegacyHeaderResp, v1LegacyHeaderRaw := doHTTPJSON(t, http.MethodPost, srv1.server.URL+"/v1/app/web/qr-login/"+started.LoginID+"/approve", map[string]string{
		"Authorization":         "Bearer " + mobileBearer,
		"X-Aura-Client-Version": "0.1.0",
	}, nil, map[string]any{
		"choice":       started.VerificationCode,
		"unlock_proof": v1Proof,
	})
	assertStructuredError(t, &manifest, v1LegacyHeaderResp.StatusCode, v1LegacyHeaderResp.Header, v1LegacyHeaderRaw, http.StatusForbidden)

	oldMobileUpgradeResp, oldMobileUpgradeRaw := doHTTPJSON(t, http.MethodPost, srv1.server.URL+"/v1/app/web/qr-login/"+started.LoginID+"/approve", map[string]string{
		"Authorization":          "Bearer " + mobileBearer,
		"X-Aura-Client-Platform": "android",
		"X-Aura-Client-Version":  "0.1.0",
	}, nil, map[string]any{
		"choice":       started.VerificationCode,
		"unlock_proof": v1Proof,
	})
	assertStructuredError(t, &manifest, oldMobileUpgradeResp.StatusCode, oldMobileUpgradeResp.Header, oldMobileUpgradeRaw, http.StatusUpgradeRequired)

	wrongStayV2Msg := []byte("aura-web-qr-approve-v2\x00" + started.LoginID + "\x00" + mobileDev.ID + "\x00" + started.VerificationCode + "\x000")
	wrongStayResp, wrongStayRaw := doHTTPJSON(t, http.MethodPost, srv1.server.URL+"/v1/app/web/qr-login/"+started.LoginID+"/approve", map[string]string{
		"Authorization":          "Bearer " + mobileBearer,
		"X-Aura-Client-Platform": "android",
		"X-Aura-Client-Version":  "0.2.0",
	}, nil, map[string]any{
		"choice": started.VerificationCode,
		"unlock_proof": map[string]any{
			"nonce":         started.LoginID,
			"sig_format":    appdevice.SigFormatEd25519,
			"signature_b64": base64.StdEncoding.EncodeToString(ed25519.Sign(mobilePriv, wrongStayV2Msg)),
		},
	})
	assertStructuredError(t, &manifest, wrongStayResp.StatusCode, wrongStayResp.Header, wrongStayRaw, http.StatusForbidden)

	v2Msg := []byte("aura-web-qr-approve-v2\x00" + started.LoginID + "\x00" + mobileDev.ID + "\x00" + started.VerificationCode + "\x001")
	legacyAliasResp, legacyAliasRaw := doHTTPJSON(t, http.MethodPost, srv1.server.URL+"/v1/app/web/qr-login/"+started.LoginID+"/approve", map[string]string{
		"Authorization":          "Bearer " + mobileBearer,
		"X-Aura-Client-Platform": "android",
		"X-Aura-Client-Version":  "0.2.0",
	}, nil, map[string]any{
		"verification_code": started.VerificationCode,
		"unlock_proof": map[string]any{
			"nonce":         started.LoginID,
			"sig_format":    appdevice.SigFormatEd25519,
			"signature_b64": base64.StdEncoding.EncodeToString(ed25519.Sign(mobilePriv, v2Msg)),
		},
	})
	assertStructuredError(t, &manifest, legacyAliasResp.StatusCode, legacyAliasResp.Header, legacyAliasRaw, http.StatusBadRequest)

	v2Resp, v2Raw := doHTTPJSON(t, http.MethodPost, srv1.server.URL+"/v1/app/web/qr-login/"+started.LoginID+"/approve", map[string]string{
		"Authorization":          "Bearer " + mobileBearer,
		"X-Aura-Client-Platform": "android",
		"X-Aura-Client-Version":  "0.2.0",
	}, nil, map[string]any{
		"choice": started.VerificationCode,
		"unlock_proof": map[string]any{
			"nonce":         started.LoginID,
			"sig_format":    appdevice.SigFormatEd25519,
			"signature_b64": base64.StdEncoding.EncodeToString(ed25519.Sign(mobilePriv, v2Msg)),
		},
	})
	if v2Resp.StatusCode != http.StatusOK {
		srv1.close()
		t.Fatalf("v2 mobile approve status=%d body=%s", v2Resp.StatusCode, string(v2Raw))
	}

	s2Resp, s2Raw := doHTTPJSON(t, http.MethodPost, srv1.server.URL+"/v1/app/web/qr-login/start", map[string]string{
		"Origin":          srv1.server.URL,
		"X-Forwarded-For": "203.0.113.88",
	}, nil, map[string]any{"stay": true})
	var s2 struct {
		LoginID          string `json:"login_id"`
		VerificationCode string `json:"verification_code"`
	}
	_ = json.Unmarshal(s2Raw, &s2)
	if s2Resp.StatusCode != http.StatusOK {
		srv1.close()
		t.Fatalf("start 2 status=%d", s2Resp.StatusCode)
	}
	_, i2Raw := doHTTPJSON(t, http.MethodGet, srv1.server.URL+"/v1/app/web/qr-login/"+s2.LoginID+"/inspect", map[string]string{
		"Authorization": "Bearer " + mobileBearer,
	}, nil, nil)
	var i2 struct {
		Choices []string `json:"choices"`
	}
	_ = json.Unmarshal(i2Raw, &i2)
	wrongChoice := ""
	for _, c := range i2.Choices {
		if c != s2.VerificationCode {
			wrongChoice = c
			break
		}
	}
	wrongV2Msg := []byte("aura-web-qr-approve-v2\x00" + s2.LoginID + "\x00" + mobileDev.ID + "\x00" + wrongChoice + "\x001")
	wrongResp, wrongRaw := doHTTPJSON(t, http.MethodPost, srv1.server.URL+"/v1/app/web/qr-login/"+s2.LoginID+"/approve", map[string]string{
		"Authorization": "Bearer " + mobileBearer,
	}, nil, map[string]any{
		"choice": wrongChoice,
		"unlock_proof": map[string]any{
			"nonce":         s2.LoginID,
			"sig_format":    appdevice.SigFormatEd25519,
			"signature_b64": base64.StdEncoding.EncodeToString(ed25519.Sign(mobilePriv, wrongV2Msg)),
		},
	})
	assertStructuredError(t, &manifest, wrongResp.StatusCode, wrongResp.Header, wrongRaw, http.StatusConflict)
	if len(srv1.spyInbox.snapshot()) != 0 {
		srv1.close()
		t.Fatalf("1st strike must not send lockout alert yet")
	}

	s3Resp, s3Raw := doHTTPJSON(t, http.MethodPost, srv1.server.URL+"/v1/app/web/qr-login/start", map[string]string{
		"Origin":          srv1.server.URL,
		"X-Forwarded-For": "203.0.113.88",
	}, nil, nil)
	if s3Resp.StatusCode != http.StatusOK {
		srv1.close()
		t.Fatalf("start 3 status=%d", s3Resp.StatusCode)
	}
	var s3 struct {
		LoginID string `json:"login_id"`
	}
	_ = json.Unmarshal(s3Raw, &s3)
	rejResp, _ := doHTTPJSON(t, http.MethodPost, srv1.server.URL+"/v1/app/web/qr-login/"+s3.LoginID+"/reject", map[string]string{
		"Authorization": "Bearer " + mobileBearer,
	}, nil, nil)
	if rejResp.StatusCode != http.StatusOK {
		srv1.close()
		t.Fatalf("reject 3 status=%d", rejResp.StatusCode)
	}
	alerts := srv1.spyInbox.snapshot()
	if len(alerts) != 1 || alerts[0].Kind != "web_login_lockout" || alerts[0].WhereKind != appdevice.WebWhereKindOutside {
		srv1.close()
		t.Fatalf("expected web_login_lockout inbox alert on 2nd strike, got %+v", alerts)
	}
	srv1.close()

	clk.Advance(2 * time.Minute)
	srv2 := startRichWebLoginServer(t, dbPath, dir, clk.Now, func(c *appchannel.Config) {
		c.TrustedProxies = []string{"127.0.0.1/32"}
		c.ClientIPHeader = "X-Forwarded-For"
	})
	defer srv2.close()
	lockedResp, lockedRaw := doHTTPJSON(t, http.MethodPost, srv2.server.URL+"/v1/app/web/qr-login/start", map[string]string{
		"Origin":          srv2.server.URL,
		"X-Forwarded-For": "203.0.113.88",
	}, nil, nil)
	if lockedResp.StatusCode != http.StatusTooManyRequests || lockedResp.Header.Get("Retry-After") == "" {
		t.Fatalf("expected persisted 429 qr_login_locked with Retry-After, got status=%d hdr=%q body=%s", lockedResp.StatusCode, lockedResp.Header.Get("Retry-After"), string(lockedRaw))
	}
}

func TestStayCookiesWSKeepaliveZeroWritePasskeySurvivalAndSessionRevoked(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aura.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema(), configcontrol.Schema())

	clk := newStepAtomicClock(time.Date(2026, 12, 26, 11, 0, 0, 0, time.UTC))
	srv := startRichWebLoginServer(t, dbPath, dir, clk.Now, nil)
	defer srv.close()

	shortCode, _, _ := srv.store.CreateWebCLILoginCode(t.Context(), principal.OwnerID)
	shortResp, _ := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/cli-login/redeem", map[string]string{
		"Origin": srv.server.URL,
	}, nil, map[string]any{"code": shortCode, "stay": false})
	if shortResp.StatusCode != http.StatusOK || len(shortResp.Cookies()) != 1 {
		t.Fatalf("redeem stay=false status=%d", shortResp.StatusCode)
	}
	shortCookie := shortResp.Cookies()[0]
	if shortCookie.MaxAge != 0 || !shortCookie.Expires.IsZero() {
		t.Fatalf("stay=false cookie must omit Max-Age/Expires, got MaxAge=%d Expires=%v", shortCookie.MaxAge, shortCookie.Expires)
	}

	stayCode, _, _ := srv.store.CreateWebCLILoginCode(t.Context(), principal.OwnerID)
	stayResp, stayRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/cli-login/redeem", map[string]string{
		"Origin": srv.server.URL,
	}, nil, map[string]any{"code": stayCode, "stay": true})
	if stayResp.StatusCode != http.StatusOK || len(stayResp.Cookies()) != 1 {
		t.Fatalf("redeem stay=true status=%d", stayResp.StatusCode)
	}
	stayCookie := stayResp.Cookies()[0]
	if stayCookie.MaxAge <= 86400*100 {
		t.Fatalf("stay=true cookie expected persistent Max-Age, got %d", stayCookie.MaxAge)
	}
	var stayBody struct {
		Session struct {
			SessionID string `json:"session_id"`
			DeviceID  string `json:"device_id"`
			CSRFToken string `json:"csrf_token"`
		} `json:"session"`
	}
	_ = json.Unmarshal(stayRaw, &stayBody)

	readTimestamps := func(sessionID string) (string, string) {
		t.Helper()
		var lastSeen, idleExp string
		if err := srv.db.QueryRowContext(t.Context(), `SELECT last_seen_at, idle_expires_at FROM app_web_session WHERE session_id = ?`, sessionID).Scan(&lastSeen, &idleExp); err != nil {
			t.Fatalf("query session timestamps: %v", err)
		}
		return lastSeen, idleExp
	}
	lsBefore, ieBefore := readTimestamps(stayBody.Session.SessionID)

	wsURL := "ws" + strings.TrimPrefix(srv.server.URL, "http") + "/v1/app/realtime"
	hdr := http.Header{}
	hdr.Set("Cookie", stayCookie.String())
	hdr.Set("Origin", srv.server.URL)
	hdr.Set("Sec-Fetch-Site", "same-origin")
	wsConn, wsHTTPResp, err := websocket.Dial(t.Context(), wsURL, &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	if wsHTTPResp != nil && wsHTTPResp.Body != nil {
		_ = wsHTTPResp.Body.Close()
	}

	clk.Advance(30 * time.Minute)
	pingRaw := mustJSON(t, map[string]any{"stream": "system", "type": "ping", "payload": map[string]any{"n": 1}})
	pingCtx, pingCancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer pingCancel()
	if err := wsConn.Write(pingCtx, websocket.MessageText, pingRaw); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	for range 3 {
		_, msgRaw, rErr := wsConn.Read(pingCtx)
		if rErr != nil {
			t.Fatalf("read pong: %v", rErr)
		}
		if strings.Contains(string(msgRaw), `"pong"`) {
			break
		}
	}
	lsAfterPing, ieAfterPing := readTimestamps(stayBody.Session.SessionID)
	if lsAfterPing != lsBefore || ieAfterPing != ieBefore {
		t.Fatalf("WS keepalive must perform zero DB writes: before=(%s,%s) after=(%s,%s)", lsBefore, ieBefore, lsAfterPing, ieAfterPing)
	}

	chatRaw := mustJSON(t, map[string]any{"stream": "chat", "type": "message.send", "payload": map[string]any{}})
	if wErr := wsConn.Write(pingCtx, websocket.MessageText, chatRaw); wErr != nil {
		t.Fatalf("write chat: %v", wErr)
	}
	for range 4 {
		_, msgRaw, rErr := wsConn.Read(pingCtx)
		if rErr != nil {
			t.Fatalf("read chat response: %v", rErr)
		}
		if strings.Contains(string(msgRaw), `"error"`) {
			break
		}
	}
	lsAfterChat, ieAfterChat := readTimestamps(stayBody.Session.SessionID)
	if lsAfterChat == lsBefore || ieAfterChat == ieBefore {
		t.Fatalf("active WS chat frame must slide stay=true timestamps: before=(%s,%s) after=(%s,%s)", lsBefore, ieBefore, lsAfterChat, ieAfterChat)
	}

	revokerCode, _, _ := srv.store.CreateWebCLILoginCode(t.Context(), principal.OwnerID)
	revokerResp, revokerRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/cli-login/redeem", map[string]string{
		"Origin":     srv.server.URL,
		"User-Agent": "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Safari/605.1.15",
	}, nil, map[string]any{"code": revokerCode})
	revokerCookie := revokerResp.Cookies()[0]
	var revokerBody struct {
		Session struct {
			DeviceID  string `json:"device_id"`
			CSRFToken string `json:"csrf_token"`
		} `json:"session"`
	}
	_ = json.Unmarshal(revokerRaw, &revokerBody)

	delResp, _ := doHTTPJSON(t, http.MethodDelete, srv.server.URL+"/v1/app/web/sessions", map[string]string{
		"Origin":      srv.server.URL,
		"X-Aura-CSRF": revokerBody.Session.CSRFToken,
	}, []*http.Cookie{revokerCookie}, nil)
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /v1/app/web/sessions without step-up proof status=%d", delResp.StatusCode)
	}

	var gotSessionRevokedFrame bool
	var closeStatus websocket.StatusCode
	revCtx, revCancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer revCancel()
	for {
		_, msgRaw, rErr := wsConn.Read(revCtx)
		if rErr != nil {
			closeStatus = websocket.CloseStatus(rErr)
			break
		}
		if strings.Contains(string(msgRaw), `"session.revoked"`) && strings.Contains(string(msgRaw), `"by_device_label"`) {
			gotSessionRevokedFrame = true
		}
	}
	if !gotSessionRevokedFrame || closeStatus != appchannel.WSCloseDeviceRevoked {
		t.Fatalf("expected session.revoked frame before 4001 close: frame=%v close=%v", gotSessionRevokedFrame, closeStatus)
	}

	deadResp, deadRaw := doHTTPJSON(t, http.MethodGet, srv.server.URL+"/v1/app/web/me", nil, []*http.Cookie{stayCookie}, nil)
	if deadResp.StatusCode != http.StatusUnauthorized || strings.Contains(string(deadRaw), "by_device_label") || strings.Contains(string(deadRaw), "Safari") {
		t.Fatalf("401 device_revoked must leak zero actor metadata: status=%d body=%s", deadResp.StatusCode, string(deadRaw))
	}

	revDev, found, err := srv.store.GetDevice(t.Context(), revokerBody.Session.DeviceID)
	if err != nil || !found {
		t.Fatalf("GetDevice: found=%v err=%v", found, err)
	}
	u, _ := url.Parse(srv.server.URL)
	credIDB64, passkeyPriv := enrollTestES256Passkey(t, srv.ccStore, revDev, u.Hostname(), srv.server.URL)

	clk.Advance(45 * 24 * time.Hour)
	beginResp, beginRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/auth/login/begin", map[string]string{
		"Origin": srv.server.URL,
	}, nil, map[string]any{"device_id": revDev.ID})
	if beginResp.StatusCode != http.StatusOK {
		t.Fatalf("login/begin after 45d status=%d", beginResp.StatusCode)
	}
	var beginBody struct {
		Challenge string `json:"challenge"`
	}
	_ = json.Unmarshal(beginRaw, &beginBody)
	assertion := signTestWebAuthnES256(t, passkeyPriv, credIDB64, beginBody.Challenge, srv.server.URL, u.Hostname(), 0x01|0x04, 1)
	finishResp, _ := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/auth/login/finish", map[string]string{
		"Origin": srv.server.URL,
	}, nil, map[string]any{
		"challenge":          beginBody.Challenge,
		"credential_id":      assertion.CredentialID,
		"client_data_json":   assertion.ClientDataJSON,
		"authenticator_data": assertion.AuthenticatorData,
		"signature":          assertion.Signature,
		"stay":               true,
	})
	if finishResp.StatusCode != http.StatusOK {
		t.Fatalf("passkey login/finish after 45d idle status=%d", finishResp.StatusCode)
	}

	if _, revErr := srv.store.RevokeDevice(t.Context(), revDev.ID); revErr != nil {
		t.Fatalf("RevokeDevice: %v", revErr)
	}
	beginRevResp, beginRevRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/auth/login/begin", map[string]string{
		"Origin": srv.server.URL,
	}, nil, map[string]any{"device_id": revDev.ID})
	if beginRevResp.StatusCode != http.StatusOK {
		t.Fatalf("login/begin for revoked device status=%d", beginRevResp.StatusCode)
	}
	var beginRevBody struct {
		Challenge string `json:"challenge"`
	}
	_ = json.Unmarshal(beginRevRaw, &beginRevBody)
	revAssertion := signTestWebAuthnES256(t, passkeyPriv, credIDB64, beginRevBody.Challenge, srv.server.URL, u.Hostname(), 0x01|0x04, 2)
	revFinishResp, revFinishRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/auth/login/finish", map[string]string{
		"Origin": srv.server.URL,
	}, nil, map[string]any{
		"challenge":          beginRevBody.Challenge,
		"credential_id":      revAssertion.CredentialID,
		"client_data_json":   revAssertion.ClientDataJSON,
		"authenticator_data": revAssertion.AuthenticatorData,
		"signature":          revAssertion.Signature,
	})
	if revFinishResp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(revFinishRaw), string(appdevice.ErrorCodeDeviceRevoked)) {
		t.Fatalf("revoked passkey login/finish = (%d, %s), want 401 device_revoked", revFinishResp.StatusCode, string(revFinishRaw))
	}
}

func TestBrowserLogin2StepHTTPAndWSDelivery(t *testing.T) {
	t.Parallel()
	manifest := loadGoldenContractManifest(t)
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aura.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema(), configcontrol.Schema())

	clk := newStepAtomicClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	srv := startRichWebLoginServer(t, dbPath, dir, clk.Now, nil)
	defer srv.close()

	codeA, _, _ := srv.store.CreateWebCLILoginCode(t.Context(), principal.OwnerID)
	respA, rawA := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/cli-login/redeem", map[string]string{
		"Origin": srv.server.URL,
	}, nil, map[string]any{"code": codeA, "stay": true})
	cookieA := respA.Cookies()[0]
	var bodyA struct {
		Session struct {
			SessionID string `json:"session_id"`
			DeviceID  string `json:"device_id"`
			CSRFToken string `json:"csrf_token"`
		} `json:"session"`
	}
	_ = json.Unmarshal(rawA, &bodyA)

	noPasskeyResp, noPasskeyRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/browser-login/challenge", map[string]string{
		"Origin":      srv.server.URL,
		"X-Aura-CSRF": bodyA.Session.CSRFToken,
	}, []*http.Cookie{cookieA}, nil)
	assertStructuredError(t, &manifest, noPasskeyResp.StatusCode, noPasskeyResp.Header, noPasskeyRaw, http.StatusForbidden)

	devA, found, err := srv.store.GetDevice(t.Context(), bodyA.Session.DeviceID)
	if err != nil || !found {
		t.Fatalf("GetDevice(A): found=%v err=%v", found, err)
	}
	u, _ := url.Parse(srv.server.URL)
	credIDB64, passkeyPriv := enrollTestES256Passkey(t, srv.ccStore, devA, u.Hostname(), srv.server.URL)

	codeB, _, _ := srv.store.CreateWebCLILoginCode(t.Context(), principal.OwnerID)
	respB, rawB := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/cli-login/redeem", map[string]string{
		"Origin": srv.server.URL,
	}, nil, map[string]any{"code": codeB, "stay": true})
	cookieB := respB.Cookies()[0]
	var bodyB struct {
		Session struct {
			SessionID string `json:"session_id"`
			CSRFToken string `json:"csrf_token"`
		} `json:"session"`
	}
	_ = json.Unmarshal(rawB, &bodyB)

	wsURL := "ws" + strings.TrimPrefix(srv.server.URL, "http") + "/v1/app/realtime"
	dialWS := func(c *http.Cookie) *websocket.Conn {
		hdr := http.Header{}
		hdr.Set("Cookie", c.String())
		hdr.Set("Origin", srv.server.URL)
		hdr.Set("Sec-Fetch-Site", "same-origin")
		conn, httpResp, dErr := websocket.Dial(t.Context(), wsURL, &websocket.DialOptions{HTTPHeader: hdr})
		if dErr != nil {
			t.Fatalf("websocket.Dial: %v", dErr)
		}
		if httpResp != nil && httpResp.Body != nil {
			_ = httpResp.Body.Close()
		}
		return conn
	}
	wsA := dialWS(cookieA)
	defer func() { _ = wsA.CloseNow() }()
	wsB := dialWS(cookieB)
	defer func() { _ = wsB.CloseNow() }()

	chResp, chRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/browser-login/challenge", map[string]string{
		"Origin":      srv.server.URL,
		"X-Aura-CSRF": bodyA.Session.CSRFToken,
	}, []*http.Cookie{cookieA}, nil)
	if chResp.StatusCode != http.StatusOK {
		t.Fatalf("browser-login/challenge status=%d body=%s", chResp.StatusCode, string(chRaw))
	}
	assertResponseFieldsMatchManifest(t, &manifest, http.MethodPost, "/v1/app/web/browser-login/challenge", chRaw)
	var chBody struct {
		Challenge string `json:"challenge"`
	}
	_ = json.Unmarshal(chRaw, &chBody)

	signMsg := []byte("aura-web-browser-login-v1\x00" + chBody.Challenge + "\x00" + devA.ID + "\x00" + bodyA.Session.SessionID)
	digest := sha256.Sum256(signMsg)
	digestB64 := base64.RawURLEncoding.EncodeToString(digest[:])
	assertion := signTestWebAuthnES256(t, passkeyPriv, credIDB64, digestB64, srv.server.URL, u.Hostname(), 0x01|0x04, 1)

	startResp, startRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/browser-login/start", map[string]string{
		"Origin":      srv.server.URL,
		"X-Aura-CSRF": bodyA.Session.CSRFToken,
	}, []*http.Cookie{cookieA}, map[string]any{
		"challenge": chBody.Challenge,
		"unlock_proof": map[string]any{
			"nonce": chBody.Challenge,
			"webauthn": map[string]any{
				"credential_id":      assertion.CredentialID,
				"client_data_json":   assertion.ClientDataJSON,
				"authenticator_data": assertion.AuthenticatorData,
				"signature":          assertion.Signature,
			},
		},
	})
	if startResp.StatusCode != http.StatusOK {
		t.Fatalf("browser-login/start status=%d body=%s", startResp.StatusCode, string(startRaw))
	}
	assertResponseFieldsMatchManifest(t, &manifest, http.MethodPost, "/v1/app/web/browser-login/start", startRaw)
	var startBody struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(startRaw, &startBody)
	if len(startBody.Code) != 9 || startBody.Code[4] != '-' {
		t.Fatalf("unexpected 8-char browser code: %q", startBody.Code)
	}

	redeemResp, redeemRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/cli-login/redeem", map[string]string{
		"Origin":     srv.server.URL,
		"User-Agent": "Mozilla/5.0 (X11; Linux x86_64) Chrome/126.0.0.0 Safari/537.36",
	}, nil, map[string]any{"code": startBody.Code, "stay": true})
	if redeemResp.StatusCode != http.StatusAccepted {
		t.Fatalf("browser code redeem status=%d body=%s", redeemResp.StatusCode, string(redeemRaw))
	}
	var pending struct {
		Kind             string `json:"kind"`
		LoginID          string `json:"login_id"`
		PollToken        string `json:"poll_token"`
		VerificationCode string `json:"verification_code"`
		Stay             bool   `json:"stay"`
	}
	_ = json.Unmarshal(redeemRaw, &pending)
	if pending.Kind != "browser_pending" || !pending.Stay {
		t.Fatalf("unexpected redeem 202 payload: %+v", pending)
	}

	readACtx, cancelA := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancelA()
	var frameRaw []byte
	for range 4 {
		_, msgRaw, rErr := wsA.Read(readACtx)
		if rErr != nil {
			t.Fatalf("wsA read pending frame: %v", rErr)
		}
		if strings.Contains(string(msgRaw), `"web.browser_login.pending"`) {
			frameRaw = msgRaw
			break
		}
	}
	if len(frameRaw) == 0 || strings.Contains(string(frameRaw), `"verification_code"`) {
		t.Fatalf("unexpected wsA frame: %s", string(frameRaw))
	}

	readBCtx, cancelB := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancelB()
	for {
		_, bFrame, bErr := wsB.Read(readBCtx)
		if bErr != nil {
			break
		}
		if strings.Contains(string(bFrame), `"web.browser_login.pending"`) {
			t.Fatalf("other session wsB must NOT receive web.browser_login.pending, got %s", string(bFrame))
		}
	}

	crossResp, crossRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/browser-login/"+pending.LoginID+"/approve", map[string]string{
		"Origin":      srv.server.URL,
		"X-Aura-CSRF": bodyB.Session.CSRFToken,
	}, []*http.Cookie{cookieB}, map[string]any{"choice": pending.VerificationCode})
	assertStructuredError(t, &manifest, crossResp.StatusCode, crossResp.Header, crossRaw, http.StatusForbidden)

	okResp, okRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/browser-login/"+pending.LoginID+"/approve", map[string]string{
		"Origin":      srv.server.URL,
		"X-Aura-CSRF": bodyA.Session.CSRFToken,
	}, []*http.Cookie{cookieA}, map[string]any{"choice": pending.VerificationCode})
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("browser-login/approve status=%d body=%s", okResp.StatusCode, string(okRaw))
	}
	assertResponseFieldsMatchManifest(t, &manifest, http.MethodPost, "/v1/app/web/browser-login/:login_id/approve", okRaw)

	claimResp, claimRaw := doHTTPJSON(t, http.MethodGet, srv.server.URL+"/v1/app/web/qr-login/"+pending.LoginID+"/status", map[string]string{
		"Origin":        srv.server.URL,
		"Authorization": "Bearer " + pending.PollToken,
	}, nil, nil)
	if claimResp.StatusCode != http.StatusOK || len(claimResp.Cookies()) != 1 {
		t.Fatalf("status claim status=%d body=%s", claimResp.StatusCode, string(claimRaw))
	}
	if claimResp.Cookies()[0].MaxAge <= 0 {
		t.Fatalf("expected Max-Age set on stay=true claimed cookie")
	}

	for range 4 {
		badResp, _ := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/cli-login/redeem", map[string]string{
			"Origin": srv.server.URL,
		}, nil, map[string]any{"code": "zzzz-zzzz"})
		if badResp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 before lockout, got %d", badResp.StatusCode)
		}
	}
	lockedResp, lockedRaw := doHTTPJSON(t, http.MethodPost, srv.server.URL+"/v1/app/web/cli-login/redeem", map[string]string{
		"Origin": srv.server.URL,
	}, nil, map[string]any{"code": "zzzz-zzzz"})
	if lockedResp.StatusCode != http.StatusTooManyRequests || lockedResp.Header.Get("Retry-After") == "" {
		t.Fatalf("expected 429 cli_login_locked with Retry-After, got status=%d hdr=%q body=%s", lockedResp.StatusCode, lockedResp.Header.Get("Retry-After"), string(lockedRaw))
	}
}
