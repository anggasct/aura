package config_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/relayproto"
	"github.com/anggasct/aura/internal/platform/relayserver"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/coder/websocket"
)

type relayEnableTestHook struct {
	handlerRef *atomic.Pointer[appchannel.Handler]
}

func (h relayEnableTestHook) Name() string              { return "channels" }
func (h relayEnableTestHook) WatchedSections() []string { return []string{"channels"} }
func (h relayEnableTestHook) ApplyConfig(_ context.Context, cfg *appconfig.Config) error {
	handler := h.handlerRef.Load()
	if handler == nil {
		return nil
	}
	if err := handler.ApplyPhoneAddress(cfg.Channels.App.PhoneAddress); err != nil {
		return err
	}
	return handler.ApplyRelayConfig(cfg.Channels.App.Relay)
}

func buildCBORBytes(b []byte) []byte {
	var out []byte
	n := len(b)
	switch {
	case n < 24:
		out = append(out, 0x40|byte(n))
	case n < 256:
		out = append(out, 0x58, byte(n))
	default:
		out = append(out, 0x59, byte(n>>8), byte(n))
	}
	return append(out, b...)
}

func buildCOSEES256Key(t *testing.T, pub *ecdsa.PublicKey) []byte {
	t.Helper()
	rawPub, err := pub.Bytes()
	if err != nil || len(rawPub) != 65 || rawPub[0] != 0x04 {
		t.Fatalf("unexpected P256 public key bytes: len=%d err=%v", len(rawPub), err)
	}
	x := rawPub[1:33]
	y := rawPub[33:65]
	out := []byte{0xa5, 0x01, 0x02, 0x03, 0x26, 0x20, 0x01, 0x21}
	out = append(out, buildCBORBytes(x)...)
	out = append(out, 0x22)
	out = append(out, buildCBORBytes(y)...)
	return out
}

func signCountingWebAuthnAssertion(
	t *testing.T,
	priv *ecdsa.PrivateKey,
	credID, rpID, origin string,
	challengeB64 string,
	signCount uint32,
) *configcontrol.WebAuthnAssertion {
	t.Helper()
	clientData, err := json.Marshal(map[string]any{
		"type":        "webauthn.get",
		"challenge":   challengeB64,
		"origin":      origin,
		"crossOrigin": false,
	})
	if err != nil {
		t.Fatalf("marshal clientData: %v", err)
	}
	rpHash := sha256.Sum256([]byte(rpID))
	authData := make([]byte, 37)
	copy(authData[:32], rpHash[:])
	authData[32] = 0x01 | 0x04
	binary.BigEndian.PutUint32(authData[33:37], signCount)

	cdHash := sha256.Sum256(clientData)
	signed := append(append([]byte(nil), authData...), cdHash[:]...)
	digest := sha256.Sum256(signed)
	sig, err := ecdsa.SignASN1(rand.Reader, priv, digest[:])
	if err != nil {
		t.Fatalf("SignASN1: %v", err)
	}
	return &configcontrol.WebAuthnAssertion{
		CredentialID:      credID,
		ClientDataJSON:    base64.RawURLEncoding.EncodeToString(clientData),
		AuthenticatorData: base64.RawURLEncoding.EncodeToString(authData),
		Signature:         base64.RawURLEncoding.EncodeToString(sig),
	}
}

func TestDeprecatedAllowedPublicRelayStrippedAcrossFileOverlayAndPatch(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	yamlPath := filepath.Join(tmpDir, "aura.yaml")
	rawYAML := []byte("version: 1\nchannels:\n  app:\n    enabled: true\n    public_base_url: http://127.0.0.1:8285\n    relay:\n      enabled: false\n      allowed_public_relay: false\n")
	if err := os.WriteFile(yamlPath, rawYAML, 0o600); err != nil {
		t.Fatalf("write aura.yaml: %v", err)
	}

	loaded, err := appconfig.Load(yamlPath)
	if err != nil {
		t.Fatalf("Load with deprecated allowed_public_relay must succeed: %v", err)
	}
	if loaded.Config.Channels.App.Relay.Enabled {
		t.Fatal("expected relay disabled")
	}

	eff, err := appconfig.LoadEffective(&appconfig.EffectiveOptions{
		BaseYAMLPath:  yamlPath,
		BaseYAMLBytes: rawYAML,
		OverlayMap: map[string]any{
			"channels": map[string]any{
				"app": map[string]any{
					"relay": map[string]any{
						"allowed_public_relay": true,
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("LoadEffective with deprecated allowed_public_relay in overlay must succeed: %v", err)
	}

	legacyPatch := map[string]any{
		"channels": map[string]any{
			"app": map[string]any{
				"relay": map[string]any{
					"enabled":              true,
					"url":                  "wss://custom.relay.example",
					"allowed_public_relay": false,
				},
			},
		},
	}
	plan, err := appconfig.ValidateAndClassifyPatch(eff, legacyPatch, nil)
	if err != nil {
		t.Fatalf("ValidateAndClassifyPatch legacy patch: %v", err)
	}
	if !plan.Valid {
		t.Fatalf("expected legacy patch containing allowed_public_relay to validate cleanly, errors=%+v", plan.Errors)
	}
	wantRawSHA, err := configcontrol.CanonicalSHA256(legacyPatch)
	if err != nil {
		t.Fatalf("CanonicalSHA256: %v", err)
	}
	if plan.CanonicalPatchSHA256 != wantRawSHA {
		t.Fatalf("CanonicalPatchSHA256 mismatch: got %q want %q", plan.CanonicalPatchSHA256, wantRawSHA)
	}
}

func TestRelayEnableCountingPasskeyRetryLockedConflictSameHostAndAddressMode(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	tmpDir := t.TempDir()
	db, err := dbsqlite.Open(ctx, filepath.Join(tmpDir, "aura.db"), dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	migrations, err := dbsqlite.History(durablesqlite.Schema(), appdevice.Schema(), configcontrol.Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if err := dbsqlite.Migrate(ctx, db, migrations); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	identity, err := appdevice.LoadOrCreateIdentity(tmpDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	devStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: durablesqlite.NewApprovalCardStore(db),
	})

	rpID := "127.0.0.1"
	webOrigin := "http://127.0.0.1:8285"
	ccStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{
		WebAuthn: &configcontrol.WebAuthnOptions{
			RPID:    rpID,
			Origins: []string{webOrigin},
		},
	})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}

	webPub, _, _ := ed25519.GenerateKey(rand.Reader)
	webDev, webToken, err := devStore.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Owner Browser",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(webPub),
		Capabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin},
	})
	if err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice: %v", err)
	}

	passkeyPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey P256: %v", err)
	}
	credID := "counting-passkey-1"
	coseBytes := buildCOSEES256Key(t, &passkeyPriv.PublicKey)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO app_webauthn_credential (credential_id_b64, device_id, owner_id, public_key_cose, aaguid, sign_count, transports_json, created_at, last_used_at)
		VALUES (?, ?, ?, ?, '00000000-0000-0000-0000-000000000000', 10, '["internal"]', '2026-12-25T00:00:00.000000000Z', '')`,
		credID, webDev.ID, principal.OwnerID, coseBytes,
	); err != nil {
		t.Fatalf("insert webauthn credential: %v", err)
	}

	baseYAMLPath := filepath.Join(tmpDir, "aura.yaml")
	baseYAML := []byte("version: 1\nchannels:\n  app:\n    enabled: true\n    public_base_url: http://127.0.0.1:8285\n")
	if err := os.WriteFile(baseYAMLPath, baseYAML, 0o600); err != nil {
		t.Fatalf("write base yaml: %v", err)
	}

	var handlerRef atomic.Pointer[appchannel.Handler]
	reloadCoord := appconfig.NewReloadCoordinator(relayEnableTestHook{handlerRef: &handlerRef})
	ctrlSvc, err := appconfig.NewControlService(&appconfig.ControlServiceOptions{
		BaseYAMLPath:  baseYAMLPath,
		BaseYAMLBytes: baseYAML,
		Store:         ccStore,
		Reload:        reloadCoord,
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}

	appCfg := appchannel.Default()
	appCfg.Enabled = true
	appCfg.PublicBaseURL = webOrigin
	handler, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:        &appCfg,
		Identity:      identity,
		Store:         devStore,
		ConfigControl: ctrlSvc,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	handlerRef.Store(handler)

	relayCtx, cancelRelay := context.WithCancel(ctx)
	relayDone := make(chan struct{})
	go func() {
		defer close(relayDone)
		_ = handler.RelayManager().Run(relayCtx)
	}()
	t.Cleanup(func() {
		cancelRelay()
		<-relayDone
	})

	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	postEnable := func(payload map[string]any) (int, []byte) {
		t.Helper()
		raw, mErr := json.Marshal(payload)
		if mErr != nil {
			t.Fatalf("marshal enable payload: %v", mErr)
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1/app/relay/enable", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+webToken)
		req.Header.Set("Content-Type", "application/json")
		resp, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			t.Fatalf("POST /v1/app/relay/enable: %v", doErr)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, body
	}

	var deadConnHits int
	deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		deadConnHits++
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(deadSrv.Close)
	deadWSURL := "ws" + strings.TrimPrefix(deadSrv.URL, "http")

	if st, body := postEnable(map[string]any{
		"mode":          "custom",
		"url":           deadWSURL,
		"base_revision": 0,
	}); st != http.StatusForbidden {
		t.Fatalf("missing proof got status=%d body=%s, want 403", st, string(body))
	}
	if deadConnHits != 0 {
		t.Fatalf("relay/enable without valid proof attempted %d relay connections, want 0", deadConnHits)
	}

	var lc net.ListenConfig
	flakyLn, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen flaky: %v", err)
	}
	flakyAddr := flakyLn.Addr().String()
	_ = flakyLn.Close()
	targetWSURL := "ws://" + flakyAddr

	payloadSHA, err := appchannel.RelayEnablePayloadSHA256("custom", targetWSURL, "")
	if err != nil {
		t.Fatalf("RelayEnablePayloadSHA256: %v", err)
	}
	ch, err := ccStore.IssueChallenge(ctx, webDev.ID, principal.OwnerID, configcontrol.ActionConfigApply, 0, payloadSHA)
	if err != nil {
		t.Fatalf("IssueChallenge: %v", err)
	}
	if ch.WebAuthnOptions == nil || ch.WebAuthnOptions.Challenge == "" {
		t.Fatal("expected WebAuthnOptions on challenge")
	}
	proof := &configcontrol.UnlockProof{
		Nonce:    ch.Nonce,
		WebAuthn: signCountingWebAuthnAssertion(t, passkeyPriv, credID, rpID, webOrigin, ch.WebAuthnOptions.Challenge, 11),
	}

	if st, body := postEnable(map[string]any{
		"mode":          "custom",
		"url":           targetWSURL,
		"base_revision": 99,
		"unlock_proof":  proof,
	}); st != http.StatusConflict {
		t.Fatalf("stale base_revision got status=%d body=%s, want 409", st, string(body))
	}

	st, body := postEnable(map[string]any{
		"mode":          "custom",
		"url":           targetWSURL,
		"base_revision": 0,
		"unlock_proof":  proof,
	})
	if st != http.StatusBadGateway || !strings.Contains(string(body), string(appchannel.ErrorCodeRelayUnreachable)) {
		t.Fatalf("unreachable relay got status=%d body=%s, want 502 relay_unreachable", st, string(body))
	}
	var storedSignCount int64
	if err := db.QueryRowContext(ctx, `SELECT sign_count FROM app_webauthn_credential WHERE credential_id_b64 = ?`, credID).Scan(&storedSignCount); err != nil {
		t.Fatalf("read sign_count after failed probe: %v", err)
	}
	if storedSignCount != 10 {
		t.Fatalf("counting passkey sign_count changed on failed probe: got %d, want 10", storedSignCount)
	}

	liveLn, err := lc.Listen(ctx, "tcp", flakyAddr)
	if err != nil {
		t.Fatalf("rebind %s for live relay: %v", flakyAddr, err)
	}
	liveRelay, err := relayserver.New(&relayserver.Config{PublicHosts: []string{flakyAddr}})
	if err != nil {
		_ = liveLn.Close()
		t.Fatalf("relayserver.New: %v", err)
	}
	liveHTTP := &http.Server{Handler: liveRelay.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = liveHTTP.Serve(liveLn) }()
	t.Cleanup(func() {
		sCtx, sCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer sCancel()
		_ = liveHTTP.Shutdown(sCtx)
	})

	st, body = postEnable(map[string]any{
		"mode":          "custom",
		"url":           targetWSURL,
		"base_revision": 0,
		"unlock_proof":  proof,
	})
	if st != http.StatusOK {
		t.Fatalf("retry with same counting passkey proof got status=%d body=%s, want 200", st, string(body))
	}
	if err := db.QueryRowContext(ctx, `SELECT sign_count FROM app_webauthn_credential WHERE credential_id_b64 = ?`, credID).Scan(&storedSignCount); err != nil {
		t.Fatalf("read sign_count after success: %v", err)
	}
	if storedSignCount != 11 {
		t.Fatalf("counting passkey sign_count after success = %d, want 11", storedSignCount)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if handler.RelayManager().Status().State == appchannel.RelayStateConnected {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if got := handler.RelayManager().Status().State; got != appchannel.RelayStateConnected {
		t.Fatalf("relay did not connect hot after enable: state=%q", got)
	}

	routeID, _ := identity.RelayRouteID()
	xPriv, _ := identity.DeriveRelayStaticX25519()
	cWS, cResp, err := websocket.Dial(ctx, targetWSURL+"/v1/relay/client", &websocket.DialOptions{
		Subprotocols: []string{relayproto.Subprotocol},
	})
	if cResp != nil && cResp.Body != nil {
		_ = cResp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial relay client: %v", err)
	}
	defer func() { _ = cWS.CloseNow() }()
	openRaw, err := json.Marshal(relayproto.ClientConnectMessage{Type: relayproto.MsgTypeConnect, RouteID: routeID})
	if err != nil {
		t.Fatalf("marshal connect: %v", err)
	}
	if err := cWS.Write(ctx, websocket.MessageText, openRaw); err != nil {
		t.Fatalf("write connect: %v", err)
	}
	_, openedRaw, err := cWS.Read(ctx)
	if err != nil {
		t.Fatalf("read ready: %v", err)
	}
	var opened relayproto.ClientReadyMessage
	if err := json.Unmarshal(openedRaw, &opened); err != nil || opened.Type != relayproto.MsgTypeReady {
		t.Fatalf("unexpected ready message: %s", string(openedRaw))
	}
	initHS, err := relayproto.NewNoiseNKInitiator(routeID, xPriv.PublicKey().Bytes())
	if err != nil {
		t.Fatalf("NewNoiseNKInitiator: %v", err)
	}
	msg1, err := initHS.WriteMsg1()
	if err != nil {
		t.Fatalf("WriteMsg1: %v", err)
	}
	if err := cWS.Write(ctx, websocket.MessageBinary, msg1); err != nil {
		t.Fatalf("write msg1: %v", err)
	}
	_, msg2, err := cWS.Read(ctx)
	if err != nil {
		t.Fatalf("read msg2: %v", err)
	}
	if _, err := initHS.ReadMsg2(msg2); err != nil {
		t.Fatalf("ReadMsg2: %v", err)
	}

	sameHostSHA, _ := appchannel.RelayEnablePayloadSHA256("custom", targetWSURL, "")
	ch2, err := ccStore.IssueChallenge(ctx, webDev.ID, principal.OwnerID, configcontrol.ActionConfigApply, 1, sameHostSHA)
	if err != nil {
		t.Fatalf("IssueChallenge same host: %v", err)
	}
	proof2 := &configcontrol.UnlockProof{
		Nonce:    ch2.Nonce,
		WebAuthn: signCountingWebAuthnAssertion(t, passkeyPriv, credID, rpID, webOrigin, ch2.WebAuthnOptions.Challenge, 12),
	}
	st, body = postEnable(map[string]any{
		"mode":          "custom",
		"url":           targetWSURL,
		"base_revision": 1,
		"unlock_proof":  proof2,
	})
	if st != http.StatusOK {
		t.Fatalf("same-host enable got status=%d body=%s, want 200", st, string(body))
	}
	if got := handler.RelayManager().Status().ActiveClients; got < 1 {
		t.Fatalf("same-host enable closed active phone session (active_clients=%d)", got)
	}

	addrSHA, _ := appchannel.RelayEnablePayloadSHA256("address", "", "https://phone.example.com")
	ch3, err := ccStore.IssueChallenge(ctx, webDev.ID, principal.OwnerID, configcontrol.ActionConfigApply, 2, addrSHA)
	if err != nil {
		t.Fatalf("IssueChallenge address: %v", err)
	}
	proof3 := &configcontrol.UnlockProof{
		Nonce:    ch3.Nonce,
		WebAuthn: signCountingWebAuthnAssertion(t, passkeyPriv, credID, rpID, webOrigin, ch3.WebAuthnOptions.Challenge, 13),
	}
	st, body = postEnable(map[string]any{
		"mode":          "address",
		"address":       "https://phone.example.com",
		"base_revision": 2,
		"unlock_proof":  proof3,
	})
	if st != http.StatusOK {
		t.Fatalf("address enable got status=%d body=%s, want 200", st, string(body))
	}
	var addrStatus appchannel.RelayStatus
	if err := json.Unmarshal(body, &addrStatus); err != nil {
		t.Fatalf("decode address status: %v", err)
	}
	if addrStatus.Mode != appchannel.RelayModeAddress || addrStatus.Enabled {
		t.Fatalf("address mode must turn relay off, got %+v", addrStatus)
	}
	if handler.CurrentPhoneAddress() != "https://phone.example.com" {
		t.Fatalf("CurrentPhoneAddress = %q, want https://phone.example.com", handler.CurrentPhoneAddress())
	}

	doc, err := ctrlSvc.GetConfig(ctx, "channels")
	if err != nil {
		t.Fatalf("GetConfig after address enable: %v", err)
	}
	if doc.PendingRestart {
		t.Fatalf("phone_address + relay toggle must be hot (pending_restart=false), got %+v", doc.PendingRestartFields)
	}

	chAfter, err := ccStore.IssueChallenge(ctx, webDev.ID, principal.OwnerID, configcontrol.ActionConfigApply, 3, addrSHA)
	if err != nil {
		t.Fatalf("IssueChallenge after phone_address: %v", err)
	}
	if err := ccStore.VerifyChallengeWithoutConsuming(ctx, webDev, configcontrol.ActionConfigApply, 3, addrSHA, &configcontrol.UnlockProof{
		Nonce:    chAfter.Nonce,
		WebAuthn: signCountingWebAuthnAssertion(t, passkeyPriv, credID, rpID, webOrigin, chAfter.WebAuthnOptions.Challenge, 14),
	}); err != nil {
		t.Fatalf("existing WebAuthn passkey must keep working after phone_address change: %v", err)
	}

	lockedYAMLPath := filepath.Join(tmpDir, "locked.yaml")
	lockedYAML := []byte("version: 1\nconfig_mode: gitops_locked\nchannels:\n  app:\n    enabled: true\n    public_base_url: http://127.0.0.1:8285\n    relay:\n      enabled: false\n")
	if err := os.WriteFile(lockedYAMLPath, lockedYAML, 0o600); err != nil {
		t.Fatalf("write locked yaml: %v", err)
	}
	lockedCtrl, err := appconfig.NewControlService(&appconfig.ControlServiceOptions{
		BaseYAMLPath:  lockedYAMLPath,
		BaseYAMLBytes: lockedYAML,
		Store:         ccStore,
	})
	if err != nil {
		t.Fatalf("locked NewControlService: %v", err)
	}
	lockedHandler, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:        &appCfg,
		Identity:      identity,
		Store:         devStore,
		ConfigControl: lockedCtrl,
	})
	if err != nil {
		t.Fatalf("locked NewHandler: %v", err)
	}
	lockedTS := httptest.NewServer(lockedHandler)
	t.Cleanup(lockedTS.Close)

	lockedRaw, err := json.Marshal(map[string]any{
		"mode":          "custom",
		"url":           targetWSURL,
		"base_revision": 3,
		"unlock_proof": &configcontrol.UnlockProof{
			Nonce:    chAfter.Nonce,
			WebAuthn: signCountingWebAuthnAssertion(t, passkeyPriv, credID, rpID, webOrigin, chAfter.WebAuthnOptions.Challenge, 14),
		},
	})
	if err != nil {
		t.Fatalf("marshal locked payload: %v", err)
	}
	lockedReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, lockedTS.URL+"/v1/app/relay/enable", bytes.NewReader(lockedRaw))
	lockedReq.Header.Set("Authorization", "Bearer "+webToken)
	lockedReq.Header.Set("Content-Type", "application/json")
	lockedResp, err := http.DefaultClient.Do(lockedReq)
	if err != nil {
		t.Fatalf("locked relay/enable: %v", err)
	}
	var lockedEnv struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		File string `json:"file"`
	}
	_ = json.NewDecoder(lockedResp.Body).Decode(&lockedEnv)
	_ = lockedResp.Body.Close()
	if lockedResp.StatusCode != http.StatusConflict || lockedEnv.Error.Code != string(appchannel.ErrorCodeConfigLocked) || lockedEnv.File != lockedYAMLPath {
		t.Fatalf("gitops_locked relay/enable got status=%d env=%+v, want 409 config_locked file=%q", lockedResp.StatusCode, lockedEnv, lockedYAMLPath)
	}
	var consumedAfterLocked string
	if err := db.QueryRowContext(ctx, `SELECT consumed_at FROM app_config_challenge WHERE nonce = ?`, chAfter.Nonce).Scan(&consumedAfterLocked); err != nil {
		t.Fatalf("read challenge after config_locked: %v", err)
	}
	if consumedAfterLocked != "" {
		t.Fatalf("config_locked must not consume challenge, got consumed_at=%q", consumedAfterLocked)
	}
}
