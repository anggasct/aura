package appchannel_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestUnclaimedSetupModeQRTokenSingleUseAndPermanentLockout(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "aura.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema(), configcontrol.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	deviceStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:       db,
		Identity: identity,
		Clock:    clock,
	})
	cfgStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{Clock: clock})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}

	newHandler := func() *appchannel.Handler {
		t.Helper()
		setupSvc := appchannel.NewSetupService(cfgStore, deviceStore, identity, "127.0.0.1:8285")
		h, hErr := appchannel.NewHandler(&appchannel.HandlerOptions{
			Config:        &appchannel.Config{Enabled: true, ListenAddress: "127.0.0.1:8285"},
			Identity:      identity,
			Store:         deviceStore,
			ConfigControl: &testConfigControl{},
			SetupControl:  setupSvc,
			Clock:         clock,
		})
		if hErr != nil {
			t.Fatalf("NewHandler: %v", hErr)
		}
		return h
	}

	h := newHandler()

	// 1. Unclaimed status returns 200 with fingerprint & protocol version.
	statusRec := httptest.NewRecorder()
	h.ServeHTTP(statusRec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/setup/status", http.NoBody))
	if statusRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/setup/status = %d, want 200; body=%s", statusRec.Code, statusRec.Body.String())
	}
	var statusBody appchannel.SetupStatusResponse
	if err := json.Unmarshal(statusRec.Body.Bytes(), &statusBody); err != nil {
		t.Fatalf("decode setup status: %v", err)
	}
	if !statusBody.Unclaimed || statusBody.ServerFingerprint != identity.Fingerprint() || statusBody.ProtocolVersion != appdevice.ProtocolVersion {
		t.Fatalf("unexpected setup status: %+v", statusBody)
	}

	// 2. Issue single-use 256-bit token (SHA-256 hashed in SQLite) and verify QR/URIs.
	expiredToken, expiredAt, err := cfgStore.IssueSetupToken(ctx)
	if err != nil {
		t.Fatalf("IssueSetupToken (expired): %v", err)
	}
	if len(expiredToken) != 64 {
		t.Fatalf("setup token hex length = %d, want 64 (256-bit)", len(expiredToken))
	}
	deepLink, localURL := configcontrol.BuildSetupURIs("http://127.0.0.1:8285", identity.Fingerprint(), expiredToken)
	if !strings.HasPrefix(deepLink, "aura://setup?") || !strings.Contains(deepLink, "token="+expiredToken) || !strings.Contains(localURL, "/setup?token="+expiredToken) {
		t.Fatalf("unexpected setup URIs: deepLink=%q localURL=%q", deepLink, localURL)
	}
	card := configcontrol.FormatSetupCard(deepLink, localURL, identity.Fingerprint(), expiredAt)
	if !strings.Contains(card, identity.Fingerprint()) || !strings.Contains(card, deepLink) {
		t.Fatalf("setup card missing fingerprint or deep link: %s", card)
	}

	// Verify only SHA-256 hash is stored in app_setup_token (never raw token).
	var storedHash string
	sum := sha256.Sum256([]byte(expiredToken))
	wantHash := hex.EncodeToString(sum[:])
	if err := db.QueryRowContext(ctx, `SELECT token_sha256 FROM app_setup_token WHERE token_sha256 = ?`, wantHash).Scan(&storedHash); err != nil {
		t.Fatalf("lookup hashed setup token: %v", err)
	}

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	postClaim := func(handler http.Handler, payload appchannel.SetupClaimRequest) *httptest.ResponseRecorder {
		raw, mErr := json.Marshal(payload)
		if mErr != nil {
			t.Fatalf("marshal claim: %v", mErr)
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/setup/claim", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 3. Invalid token fails with 401 setup_token_invalid.
	badRec := postClaim(h, appchannel.SetupClaimRequest{
		SetupToken:   "0000000000000000000000000000000000000000000000000000000000000000",
		DeviceName:   "Owner Phone",
		Platform:     appdevice.PlatformIOS,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: pubB64,
	})
	if badRec.Code != http.StatusUnauthorized || !strings.Contains(badRec.Body.String(), string(configcontrol.ErrorCodeSetupTokenInvalid)) {
		t.Fatalf("invalid token response = %d %s, want 401 %s", badRec.Code, badRec.Body.String(), configcontrol.ErrorCodeSetupTokenInvalid)
	}

	// 4. Expired token (after 15-minute TTL) fails with 401 setup_token_expired.
	now = now.Add(configcontrol.SetupTokenTTL + time.Second)
	expRec := postClaim(h, appchannel.SetupClaimRequest{
		SetupToken:   expiredToken,
		DeviceName:   "Owner Phone",
		Platform:     appdevice.PlatformIOS,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: pubB64,
	})
	if expRec.Code != http.StatusUnauthorized || !strings.Contains(expRec.Body.String(), string(configcontrol.ErrorCodeSetupTokenExpired)) {
		t.Fatalf("expired token response = %d %s, want 401 %s", expRec.Code, expRec.Body.String(), configcontrol.ErrorCodeSetupTokenExpired)
	}

	// 5. Fresh token succeeds and grants Owner device with CapabilityConfigAdmin.
	validToken, _, err := cfgStore.IssueSetupToken(ctx)
	if err != nil {
		t.Fatalf("IssueSetupToken (valid): %v", err)
	}
	claimRec := postClaim(h, appchannel.SetupClaimRequest{
		SetupToken:   validToken,
		DeviceName:   "Owner Pixel",
		Platform:     appdevice.PlatformAndroid,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: pubB64,
	})
	if claimRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/app/setup/claim = %d, want 200; body=%s", claimRec.Code, claimRec.Body.String())
	}
	var claimBody appchannel.SetupClaimResponse
	if err := json.Unmarshal(claimRec.Body.Bytes(), &claimBody); err != nil {
		t.Fatalf("decode claim response: %v", err)
	}
	if claimBody.DeviceID == "" || !strings.HasPrefix(claimBody.Credential, appdevice.DeviceCredentialPrefix) {
		t.Fatalf("unexpected claim credentials: %+v", claimBody)
	}
	if !slices.Contains(claimBody.Capabilities, appdevice.CapabilityConfigAdmin) {
		t.Fatalf("claimed owner device missing %s capability: %v", appdevice.CapabilityConfigAdmin, claimBody.Capabilities)
	}

	// Verify the newly claimed owner device authenticates to /v1/app/config.
	cfgReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/config", http.NoBody)
	cfgReq.Header.Set("Authorization", "Bearer "+claimBody.Credential)
	cfgRec := httptest.NewRecorder()
	h.ServeHTTP(cfgRec, cfgReq)
	if cfgRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/config with claimed owner credential = %d, want 200; body=%s", cfgRec.Code, cfgRec.Body.String())
	}

	// 6. Single-use & permanent lockout: replay and post-restart fresh handler both return 410 setup_already_claimed.
	restartedHandler := newHandler()

	replayRec := postClaim(restartedHandler, appchannel.SetupClaimRequest{
		SetupToken:   validToken,
		DeviceName:   "Attacker Device",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: pubB64,
	})
	if replayRec.Code != http.StatusGone || !strings.Contains(replayRec.Body.String(), string(configcontrol.ErrorCodeSetupAlreadyClaimed)) {
		t.Fatalf("post-claim replay = %d %s, want 410 %s", replayRec.Code, replayRec.Body.String(), configcontrol.ErrorCodeSetupAlreadyClaimed)
	}

	postRestartStatus := httptest.NewRecorder()
	restartedHandler.ServeHTTP(postRestartStatus, httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/setup/status", http.NoBody))
	if postRestartStatus.Code != http.StatusGone || !strings.Contains(postRestartStatus.Body.String(), string(configcontrol.ErrorCodeSetupAlreadyClaimed)) {
		t.Fatalf("post-restart status = %d %s, want 410 %s", postRestartStatus.Code, postRestartStatus.Body.String(), configcontrol.ErrorCodeSetupAlreadyClaimed)
	}

	if _, _, err := cfgStore.IssueSetupToken(ctx); err == nil {
		t.Fatal("IssueSetupToken succeeded after owner device was claimed; want setup_already_claimed")
	}
}
