package appchannel_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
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
)

func openWebAdminTestDB(t *testing.T) (*sql.DB, *appdevice.Store, *appdevice.ServerIdentity) {
	t.Helper()
	ctx := t.Context()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema(), configcontrol.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	identity, err := appdevice.LoadOrCreateIdentity(tmpDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	approvalStore := durablesqlite.NewApprovalCardStore(db)
	devStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: approvalStore,
	})
	return db, devStore, identity
}

func registerTestWebDevice(t *testing.T, devStore *appdevice.Store, platform string, caps []string) (dev *appdevice.Device, token string) {
	t.Helper()
	ctx := t.Context()
	setupCode, _, err := devStore.CreatePairingCode(ctx, principal.OwnerID, "cli:owner")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	res, err := devStore.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
		SetupCode:             setupCode,
		DeviceName:            "Admin Browser",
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
	dev, err = devStore.AuthenticateDevice(ctx, status.Credential)
	if err != nil {
		t.Fatalf("AuthenticateDevice: %v", err)
	}
	return dev, status.Credential
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return b
}

func httpGetWithCtx(t *testing.T, targetURL string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, targetURL, http.NoBody)
	if err != nil {
		t.Fatalf("NewRequestWithContext(%s): %v", targetURL, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", targetURL, err)
	}
	return resp
}

func TestWebAdminSPAEmbeddedOnAppListenerWithStrictCSP(t *testing.T) {
	_, devStore, _ := openWebAdminTestDB(t)
	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = "http://127.0.0.1:8285"

	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:        &cfg,
		Store:         devStore,
		ConfigControl: &testConfigControl{},
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	wantCSP := "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self' ws: wss:; frame-ancestors 'none'; base-uri 'none'"
	for _, route := range []string{"/", "/setup", "/setup?token=setup-tok-123", "/models", "/advanced"} {
		resp := httpGetWithCtx(t, srv.URL+route)
		var body bytes.Buffer
		_, _ = body.ReadFrom(resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", route, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Fatalf("GET %s Content-Type = %q, want text/html", route, ct)
		}
		if got := resp.Header.Get("Content-Security-Policy"); got != wantCSP {
			t.Fatalf("GET %s CSP = %q, want %q", route, got, wantCSP)
		}
		if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("GET %s X-Content-Type-Options = %q, want nosniff", route, got)
		}
		if got := resp.Header.Get("Referrer-Policy"); got != "no-referrer" {
			t.Fatalf("GET %s Referrer-Policy = %q, want no-referrer", route, got)
		}
		if !strings.Contains(body.String(), "<div id=\"root\">") {
			t.Fatalf("GET %s did not return SPA index.html", route)
		}
	}

	assetResp := httpGetWithCtx(t, srv.URL+"/assets/nonexistent.js")
	_ = assetResp.Body.Close()
	if assetResp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET missing asset status = %d, want 404", assetResp.StatusCode)
	}

	for _, apiPath := range []string{"/v1/app/config", "/v1/app/unknown", "/ws"} {
		apiResp := httpGetWithCtx(t, srv.URL+apiPath)
		_ = apiResp.Body.Close()
		if apiResp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("GET %s without auth status = %d, want 401 (must not serve SPA)", apiPath, apiResp.StatusCode)
		}
	}

	qResp := httpGetWithCtx(t, srv.URL+"/v1/app/config?token=leak")
	_ = qResp.Body.Close()
	if qResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /v1/app/config?token=leak status = %d, want 401", qResp.StatusCode)
	}
}

func buildTestES256COSEKey(t *testing.T, pub *ecdsa.PublicKey) []byte {
	t.Helper()
	raw, err := pub.Bytes()
	if err != nil || len(raw) != 65 || raw[0] != 0x04 {
		t.Fatalf("pub.Bytes: err=%v len=%d", err, len(raw))
	}
	xBytes := raw[1:33]
	yBytes := raw[33:65]
	var buf bytes.Buffer
	configcontrol.EncodeCBORUint(&buf, 5, 5)
	configcontrol.EncodeCBORUint(&buf, 0, 1)
	configcontrol.EncodeCBORUint(&buf, 0, 2)
	configcontrol.EncodeCBORUint(&buf, 0, 3)
	configcontrol.EncodeCBORUint(&buf, 1, 6)
	configcontrol.EncodeCBORUint(&buf, 1, 0)
	configcontrol.EncodeCBORUint(&buf, 0, 1)
	configcontrol.EncodeCBORUint(&buf, 1, 1)
	configcontrol.EncodeCBORUint(&buf, 2, uint64(len(xBytes)))
	buf.Write(xBytes)
	configcontrol.EncodeCBORUint(&buf, 1, 2)
	configcontrol.EncodeCBORUint(&buf, 2, uint64(len(yBytes)))
	buf.Write(yBytes)
	return buf.Bytes()
}

func buildTestEdDSACOSEKey(pub ed25519.PublicKey) []byte {
	var buf bytes.Buffer
	configcontrol.EncodeCBORUint(&buf, 5, 4)
	// 1: 1 (kty=OKP)
	configcontrol.EncodeCBORUint(&buf, 0, 1)
	configcontrol.EncodeCBORUint(&buf, 0, 1)
	// 3: -8 (alg=EdDSA -> negint 7)
	configcontrol.EncodeCBORUint(&buf, 0, 3)
	configcontrol.EncodeCBORUint(&buf, 1, 7)
	// -1: 6 (crv=Ed25519)
	configcontrol.EncodeCBORUint(&buf, 1, 0)
	configcontrol.EncodeCBORUint(&buf, 0, 6)
	// -2: x (32 bytes)
	configcontrol.EncodeCBORUint(&buf, 1, 1)
	configcontrol.EncodeCBORUint(&buf, 2, uint64(len(pub)))
	buf.Write(pub)
	return buf.Bytes()
}

func buildTestAttestationObject(rpID string, flags byte, signCount uint32, credID, coseKey []byte) []byte {
	rpHash := sha256.Sum256([]byte(rpID))
	var authData bytes.Buffer
	authData.Write(rpHash[:])
	authData.WriteByte(flags)
	var sc [4]byte
	binary.BigEndian.PutUint32(sc[:], signCount)
	authData.Write(sc[:])
	// 16-byte AAGUID
	authData.Write(make([]byte, 16))
	var cl [2]byte
	binary.BigEndian.PutUint16(cl[:], uint16(len(credID)))
	authData.Write(cl[:])
	authData.Write(credID)
	authData.Write(coseKey)

	var att bytes.Buffer
	configcontrol.EncodeCBORUint(&att, 5, 2)
	// "fmt": "none"
	configcontrol.EncodeCBORUint(&att, 3, 3)
	att.WriteString("fmt")
	configcontrol.EncodeCBORUint(&att, 3, 4)
	att.WriteString("none")
	// "authData": bytes
	configcontrol.EncodeCBORUint(&att, 3, 8)
	att.WriteString("authData")
	ad := authData.Bytes()
	configcontrol.EncodeCBORUint(&att, 2, uint64(len(ad)))
	att.Write(ad)
	return att.Bytes()
}

func buildTestAuthData(rpID string, flags byte, signCount uint32) []byte {
	rpHash := sha256.Sum256([]byte(rpID))
	out := make([]byte, 37)
	copy(out[:32], rpHash[:])
	out[32] = flags
	binary.BigEndian.PutUint32(out[33:37], signCount)
	return out
}

func TestWebAuthnPasskeyRegistrationAndConfigApplyUnlock(t *testing.T) {
	db, devStore, _ := openWebAdminTestDB(t)

	const (
		rpID   = "aura.example.com"
		origin = "https://aura.example.com"
	)
	now := time.Date(2026, 12, 19, 17, 0, 0, 0, time.UTC)
	ccStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{
		Clock: func() time.Time { return now },
		WebAuthn: &configcontrol.WebAuthnOptions{
			RPID:    rpID,
			Origins: []string{origin},
		},
	})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}

	webDev, webToken := registerTestWebDevice(t, devStore, appdevice.PlatformWeb, []string{appdevice.CapabilityConfigAdmin})
	_, iosToken := registerTestWebDevice(t, devStore, appdevice.PlatformIOS, []string{appdevice.CapabilityConfigAdmin})

	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = origin
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:   &cfg,
		Store:    devStore,
		WebAuthn: ccStore,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	// Non-web device must be rejected on WebAuthn registration.
	reqNonWeb, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/app/webauthn/register/begin", http.NoBody)
	reqNonWeb.Header.Set("Authorization", "Bearer "+iosToken)
	respNonWeb, err := http.DefaultClient.Do(reqNonWeb)
	if err != nil {
		t.Fatalf("non-web begin: %v", err)
	}
	_ = respNonWeb.Body.Close()
	if respNonWeb.StatusCode != http.StatusForbidden {
		t.Fatalf("non-web register/begin status = %d, want 403", respNonWeb.StatusCode)
	}

	// Register ES256 Passkey via HTTP endpoints.
	beginReq, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/app/webauthn/register/begin", http.NoBody)
	beginReq.Header.Set("Authorization", "Bearer "+webToken)
	beginResp, err := http.DefaultClient.Do(beginReq)
	if err != nil {
		t.Fatalf("register/begin: %v", err)
	}
	var creationOpts configcontrol.WebAuthnCreationOptions
	if err := json.NewDecoder(beginResp.Body).Decode(&creationOpts); err != nil {
		t.Fatalf("decode creationOpts: %v", err)
	}
	_ = beginResp.Body.Close()
	if beginResp.StatusCode != http.StatusOK {
		t.Fatalf("register/begin status = %d, want 200", beginResp.StatusCode)
	}
	if creationOpts.RP.ID != rpID || creationOpts.AuthenticatorSelection.UserVerification != "required" {
		t.Fatalf("unexpected creationOpts: %+v", creationOpts)
	}

	esPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate P-256 key: %v", err)
	}
	credID := []byte("passkey-es256-cred-1")
	credIDB64 := base64.RawURLEncoding.EncodeToString(credID)
	coseKey := buildTestES256COSEKey(t, &esPriv.PublicKey)
	attObj := buildTestAttestationObject(rpID, 0x01|0x04|0x40, 0, credID, coseKey)

	badClientData := mustJSON(t, map[string]any{
		"type":      "webauthn.create",
		"challenge": creationOpts.Challenge,
		"origin":    "https://evil.example.com",
	})
	badFinishBody := mustJSON(t, configcontrol.WebAuthnRegistrationFinishRequest{
		ID:   credIDB64,
		Type: "public-key",
		Response: configcontrol.WebAuthnRegistrationResponse{
			ClientDataJSON:    base64.RawURLEncoding.EncodeToString(badClientData),
			AttestationObject: base64.RawURLEncoding.EncodeToString(attObj),
		},
	})
	badFinishReq, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/app/webauthn/register/finish", bytes.NewReader(badFinishBody))
	badFinishReq.Header.Set("Authorization", "Bearer "+webToken)
	badFinishResp, err := http.DefaultClient.Do(badFinishReq)
	if err != nil {
		t.Fatalf("bad finish: %v", err)
	}
	_ = badFinishResp.Body.Close()
	if badFinishResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("wrong origin register/finish status = %d, want 400", badFinishResp.StatusCode)
	}

	goodClientData := mustJSON(t, map[string]any{
		"type":      "webauthn.create",
		"challenge": creationOpts.Challenge,
		"origin":    origin,
	})
	finishBody := mustJSON(t, configcontrol.WebAuthnRegistrationFinishRequest{
		ID:   credIDB64,
		Type: "public-key",
		Response: configcontrol.WebAuthnRegistrationResponse{
			ClientDataJSON:    base64.RawURLEncoding.EncodeToString(goodClientData),
			AttestationObject: base64.RawURLEncoding.EncodeToString(attObj),
			Transports:        []string{"internal"},
		},
	})
	finishReq, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/app/webauthn/register/finish", bytes.NewReader(finishBody))
	finishReq.Header.Set("Authorization", "Bearer "+webToken)
	finishResp, err := http.DefaultClient.Do(finishReq)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	var regCred configcontrol.WebAuthnCredential
	if err := json.NewDecoder(finishResp.Body).Decode(&regCred); err != nil {
		t.Fatalf("decode regCred: %v", err)
	}
	_ = finishResp.Body.Close()
	if finishResp.StatusCode != http.StatusOK || regCred.CredentialIDB64 != credIDB64 {
		t.Fatalf("register/finish status=%d cred=%+v", finishResp.StatusCode, regCred)
	}

	// Also register an EdDSA Passkey on the same web device.
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519: %v", err)
	}
	edOpts, err := ccStore.BeginWebAuthnRegistration(context.Background(), webDev)
	if err != nil {
		t.Fatalf("BeginWebAuthnRegistration ed25519: %v", err)
	}
	edCredID := []byte("passkey-eddsa-cred-2")
	edCredIDB64 := base64.RawURLEncoding.EncodeToString(edCredID)
	edClientData := mustJSON(t, map[string]any{
		"type":      "webauthn.create",
		"challenge": edOpts.Challenge,
		"origin":    origin,
	})
	edAttObj := buildTestAttestationObject(rpID, 0x01|0x04|0x40, 0, edCredID, buildTestEdDSACOSEKey(edPub))
	if _, err := ccStore.FinishWebAuthnRegistration(context.Background(), webDev, &configcontrol.WebAuthnRegistrationFinishRequest{
		ID:   edCredIDB64,
		Type: "public-key",
		Response: configcontrol.WebAuthnRegistrationResponse{
			ClientDataJSON:    base64.RawURLEncoding.EncodeToString(edClientData),
			AttestationObject: base64.RawURLEncoding.EncodeToString(edAttObj),
		},
	}); err != nil {
		t.Fatalf("FinishWebAuthnRegistration ed25519: %v", err)
	}

	// Issue config challenge and verify WebAuthnOptions binding.
	patchSHA := strings.Repeat("ab", 32)
	ch, err := ccStore.IssueChallenge(context.Background(), webDev.ID, webDev.OwnerID, configcontrol.ActionConfigApply, 0, patchSHA)
	if err != nil {
		t.Fatalf("IssueChallenge: %v", err)
	}
	if ch.WebAuthnOptions == nil || ch.WebAuthnOptions.RPID != rpID || ch.WebAuthnOptions.UserVerification != "required" {
		t.Fatalf("expected populated webauthn_options, got %+v", ch.WebAuthnOptions)
	}
	if len(ch.WebAuthnOptions.AllowCredentials) != 2 {
		t.Fatalf("allowCredentials len = %d, want 2", len(ch.WebAuthnOptions.AllowCredentials))
	}

	signES256Assertion := func(challengeB64, assertOrigin, assertRPID string, flags byte, signCount uint32) *configcontrol.WebAuthnAssertion {
		cd := mustJSON(t, map[string]any{
			"type":      "webauthn.get",
			"challenge": challengeB64,
			"origin":    assertOrigin,
		})
		ad := buildTestAuthData(assertRPID, flags, signCount)
		cdHash := sha256.Sum256(cd)
		signed := append(append([]byte(nil), ad...), cdHash[:]...)
		digest := sha256.Sum256(signed)
		sigDER, signErr := ecdsa.SignASN1(rand.Reader, esPriv, digest[:])
		if signErr != nil {
			t.Fatalf("sign ES256: %v", signErr)
		}
		return &configcontrol.WebAuthnAssertion{
			CredentialID:      credIDB64,
			ClientDataJSON:    base64.RawURLEncoding.EncodeToString(cd),
			AuthenticatorData: base64.RawURLEncoding.EncodeToString(ad),
			Signature:         base64.RawURLEncoding.EncodeToString(sigDER),
		}
	}

	// Reject missing UV flag.
	if err := ccStore.VerifyAndConsumeConfigUnlock(context.Background(), webDev, configcontrol.ActionConfigApply, 0, patchSHA, &configcontrol.UnlockProof{
		Nonce:    ch.Nonce,
		WebAuthn: signES256Assertion(ch.WebAuthnOptions.Challenge, origin, rpID, 0x01, 1),
	}); err == nil {
		t.Fatalf("expected failure when UV flag is missing")
	}

	// Reject wrong origin.
	if err := ccStore.VerifyAndConsumeConfigUnlock(context.Background(), webDev, configcontrol.ActionConfigApply, 0, patchSHA, &configcontrol.UnlockProof{
		Nonce:    ch.Nonce,
		WebAuthn: signES256Assertion(ch.WebAuthnOptions.Challenge, "https://phishing.example.com", rpID, 0x01|0x04, 1),
	}); err == nil {
		t.Fatalf("expected failure on wrong origin")
	}

	// Reject wrong rpIdHash.
	if err := ccStore.VerifyAndConsumeConfigUnlock(context.Background(), webDev, configcontrol.ActionConfigApply, 0, patchSHA, &configcontrol.UnlockProof{
		Nonce:    ch.Nonce,
		WebAuthn: signES256Assertion(ch.WebAuthnOptions.Challenge, origin, "other.example.com", 0x01|0x04, 1),
	}); err == nil {
		t.Fatalf("expected failure on wrong rpIdHash")
	}

	// Valid ES256 assertion with UP+UV and signCount=1 succeeds.
	validProof := &configcontrol.UnlockProof{
		Nonce:    ch.Nonce,
		WebAuthn: signES256Assertion(ch.WebAuthnOptions.Challenge, origin, rpID, 0x01|0x04, 1),
	}
	if err := ccStore.VerifyAndConsumeConfigUnlock(context.Background(), webDev, configcontrol.ActionConfigApply, 0, patchSHA, validProof); err != nil {
		t.Fatalf("valid ES256 VerifyAndConsumeConfigUnlock failed: %v", err)
	}

	// Replaying the same consumed challenge must fail closed.
	if err := ccStore.VerifyAndConsumeConfigUnlock(context.Background(), webDev, configcontrol.ActionConfigApply, 0, patchSHA, validProof); err == nil {
		t.Fatalf("expected replay of consumed challenge to fail")
	}

	// Sign-count monotonicity: next challenge with signCount=1 (not > 1) must fail; signCount=2 succeeds.
	ch2, err := ccStore.IssueChallenge(context.Background(), webDev.ID, webDev.OwnerID, configcontrol.ActionConfigApply, 1, patchSHA)
	if err != nil {
		t.Fatalf("IssueChallenge 2: %v", err)
	}
	if err := ccStore.VerifyAndConsumeConfigUnlock(context.Background(), webDev, configcontrol.ActionConfigApply, 1, patchSHA, &configcontrol.UnlockProof{
		Nonce:    ch2.Nonce,
		WebAuthn: signES256Assertion(ch2.WebAuthnOptions.Challenge, origin, rpID, 0x01|0x04, 1),
	}); err == nil {
		t.Fatalf("expected non-monotonic sign_count=1 to fail")
	}
	if err := ccStore.VerifyAndConsumeConfigUnlock(context.Background(), webDev, configcontrol.ActionConfigApply, 1, patchSHA, &configcontrol.UnlockProof{
		Nonce:    ch2.Nonce,
		WebAuthn: signES256Assertion(ch2.WebAuthnOptions.Challenge, origin, rpID, 0x01|0x04, 2),
	}); err != nil {
		t.Fatalf("expected monotonic sign_count=2 to succeed: %v", err)
	}

	// EdDSA assertion verification also succeeds end-to-end.
	ch3, err := ccStore.IssueChallenge(context.Background(), webDev.ID, webDev.OwnerID, configcontrol.ActionConfigApply, 2, patchSHA)
	if err != nil {
		t.Fatalf("IssueChallenge 3: %v", err)
	}
	edCD := mustJSON(t, map[string]any{
		"type":      "webauthn.get",
		"challenge": ch3.WebAuthnOptions.Challenge,
		"origin":    origin,
	})
	edAD := buildTestAuthData(rpID, 0x01|0x04, 1)
	edCDHash := sha256.Sum256(edCD)
	edSigned := append(append([]byte(nil), edAD...), edCDHash[:]...)
	edSig := ed25519.Sign(edPriv, edSigned)
	if err := ccStore.VerifyAndConsumeConfigUnlock(context.Background(), webDev, configcontrol.ActionConfigApply, 2, patchSHA, &configcontrol.UnlockProof{
		Nonce: ch3.Nonce,
		WebAuthn: &configcontrol.WebAuthnAssertion{
			CredentialID:      edCredIDB64,
			ClientDataJSON:    base64.RawURLEncoding.EncodeToString(edCD),
			AuthenticatorData: base64.RawURLEncoding.EncodeToString(edAD),
			Signature:         base64.RawURLEncoding.EncodeToString(edSig),
		},
	}); err != nil {
		t.Fatalf("valid EdDSA VerifyAndConsumeConfigUnlock failed: %v", err)
	}
}
