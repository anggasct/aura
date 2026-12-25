package configcontrol

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

func openSystemUpdateTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "update-challenge.db")
	db, err := dbsqlite.Open(t.Context(), dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	migrations, err := dbsqlite.History(durablesqlite.Schema(), appdevice.Schema(), Schema())
	if err != nil {
		t.Fatalf("schema history: %v", err)
	}
	if err := dbsqlite.Migrate(t.Context(), db, migrations); err != nil {
		t.Fatalf("migrate configcontrol: %v", err)
	}
	return db
}

func TestSystemUpdateMigrationUpgradeFromV106ToV138(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "upgrade.db")
	db, err := dbsqlite.Open(t.Context(), dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	all, err := dbsqlite.History(durablesqlite.Schema(), appdevice.Schema(), Schema())
	if err != nil {
		t.Fatalf("schema history: %v", err)
	}
	v138Idx := -1
	for i, m := range all {
		if m.Version == 138 {
			v138Idx = i
			break
		}
	}
	if v138Idx < 1 {
		t.Fatalf("migration v138 not found in history: %+v", all)
	}
	if err := dbsqlite.Migrate(t.Context(), db, all[:v138Idx]); err != nil {
		t.Fatalf("migrate to pre-v138: %v", err)
	}
	if err := dbsqlite.Migrate(t.Context(), db, all[:v138Idx+1]); err != nil {
		t.Fatalf("migrate pre-v138 -> v138: %v", err)
	}

	var tableName string
	if err := db.QueryRowContext(t.Context(), `SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'app_system_update_challenge'`).Scan(&tableName); err != nil {
		t.Fatalf("app_system_update_challenge table missing after v138 migration: %v", err)
	}
	var indexName string
	if err := db.QueryRowContext(t.Context(), `SELECT name FROM sqlite_master WHERE type = 'index' AND name = 'idx_app_system_update_challenge_expires'`).Scan(&indexName); err != nil {
		t.Fatalf("idx_app_system_update_challenge_expires index missing after v138 migration: %v", err)
	}
}

func TestBuildSystemUpdateMessageValidation(t *testing.T) {
	t.Parallel()
	validNonce := strings.Repeat("a", 64)
	validSHA := strings.Repeat("b", 64)

	msg, err := BuildSystemUpdateMessage("dev-1", validNonce, SystemUpdateActionApply, "v0.5.0", strings.ToUpper(validSHA))
	if err != nil {
		t.Fatalf("BuildSystemUpdateMessage valid: %v", err)
	}
	want := "aura-system-update-v1\x00dev-1\x00" + validNonce + "\x00apply\x00v0.5.0\x00" + validSHA
	if string(msg) != want {
		t.Fatalf("BuildSystemUpdateMessage = %q, want %q", string(msg), want)
	}

	invalidCases := []struct {
		name    string
		devID   string
		nonce   string
		action  string
		version string
		sha     string
	}{
		{name: "empty device", devID: "", nonce: validNonce, action: SystemUpdateActionApply, version: "v1.0.0", sha: validSHA},
		{name: "short nonce", devID: "dev-1", nonce: "short", action: SystemUpdateActionApply, version: "v1.0.0", sha: validSHA},
		{name: "bad action", devID: "dev-1", nonce: validNonce, action: "restart", version: "v1.0.0", sha: validSHA},
		{name: "empty version", devID: "dev-1", nonce: validNonce, action: SystemUpdateActionApply, version: "", sha: validSHA},
		{name: "short sha", devID: "dev-1", nonce: validNonce, action: SystemUpdateActionApply, version: "v1.0.0", sha: "abcd"},
		{name: "non-hex sha", devID: "dev-1", nonce: validNonce, action: SystemUpdateActionApply, version: "v1.0.0", sha: strings.Repeat("z", 64)},
		{name: "nul in device", devID: "dev\x001", nonce: validNonce, action: SystemUpdateActionApply, version: "v1.0.0", sha: validSHA},
		{name: "nul in version", devID: "dev-1", nonce: validNonce, action: SystemUpdateActionApply, version: "v1\x00.0", sha: validSHA},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := BuildSystemUpdateMessage(tc.devID, tc.nonce, tc.action, tc.version, tc.sha); !fault.HasCode(err, ErrorCodeUnlockInvalid) {
				t.Fatalf("BuildSystemUpdateMessage(%s) err = %v, want config_unlock_invalid", tc.name, err)
			}
		})
	}
}

func TestSystemUpdateChallengeHardwareEd25519AndP256AndDomainIsolation(t *testing.T) {
	t.Parallel()
	db := openSystemUpdateTestDB(t)
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	store, err := NewStore(db, StoreOptions{Clock: clock})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey ed25519: %v", err)
	}
	edDev := &appdevice.Device{
		ID:           "dev-ed-1",
		OwnerID:      "owner-1",
		Platform:     appdevice.PlatformAndroid,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(edPub),
	}

	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey p256: %v", err)
	}
	ecdhPub, err := ecPriv.PublicKey.ECDH()
	if err != nil {
		t.Fatalf("ECDH: %v", err)
	}
	ecDev := &appdevice.Device{
		ID:           "dev-ec-1",
		OwnerID:      "owner-1",
		Platform:     appdevice.PlatformIOS,
		PublicKeyAlg: appdevice.KeyAlgECDSAP256,
		PublicKeyB64: base64.StdEncoding.EncodeToString(ecdhPub.Bytes()),
	}

	shaA := strings.Repeat("a", 64)
	shaB := strings.Repeat("b", 64)

	ch, err := store.IssueSystemUpdateChallenge(t.Context(), edDev.ID, edDev.OwnerID, SystemUpdateActionApply, "v0.5.0", shaA)
	if err != nil {
		t.Fatalf("IssueSystemUpdateChallenge: %v", err)
	}
	if ch.Domain != SystemUpdateDomain || ch.TargetSHA256 != shaA || ch.Action != SystemUpdateActionApply {
		t.Fatalf("unexpected challenge: %+v", ch)
	}

	if err := store.VerifyAndConsumeSystemUpdateChallenge(t.Context(), edDev, SystemUpdateActionApply, "v0.5.0", shaA, nil); !fault.HasCode(err, ErrorCodeUnlockRequired) {
		t.Fatalf("missing proof err = %v, want config_unlock_required", err)
	}

	cfgCh, err := store.IssueChallenge(t.Context(), edDev.ID, edDev.OwnerID, ActionSystemRestart, 0, shaA)
	if err != nil {
		t.Fatalf("IssueChallenge config: %v", err)
	}
	cfgMsg, err := BuildConfigApplyMessage(edDev.ID, cfgCh.Nonce, 0, shaA)
	if err != nil {
		t.Fatalf("BuildConfigApplyMessage: %v", err)
	}
	cfgProof := &UnlockProof{
		Nonce:     cfgCh.Nonce,
		SigFormat: appdevice.SigFormatEd25519,
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(edPriv, cfgMsg)),
	}
	if err := store.VerifyAndConsumeSystemUpdateChallenge(t.Context(), edDev, SystemUpdateActionApply, "v0.5.0", shaA, cfgProof); !fault.HasCode(err, ErrorCodeUnlockInvalid) {
		t.Fatalf("cross-domain config proof err = %v, want config_unlock_invalid", err)
	}

	msgA, err := BuildSystemUpdateMessage(edDev.ID, ch.Nonce, SystemUpdateActionApply, "v0.5.0", shaA)
	if err != nil {
		t.Fatalf("BuildSystemUpdateMessage: %v", err)
	}
	proofA := &UnlockProof{
		Nonce:     ch.Nonce,
		SigFormat: appdevice.SigFormatEd25519,
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(edPriv, msgA)),
	}
	if err := store.VerifyAndConsumeSystemUpdateChallenge(t.Context(), edDev, SystemUpdateActionApply, "v0.6.0", shaA, proofA); !fault.HasCode(err, ErrorCodeUnlockInvalid) {
		t.Fatalf("wrong version err = %v, want config_unlock_invalid", err)
	}
	if err := store.VerifyAndConsumeSystemUpdateChallenge(t.Context(), edDev, SystemUpdateActionApply, "v0.5.0", shaB, proofA); !fault.HasCode(err, ErrorCodeUnlockInvalid) {
		t.Fatalf("wrong sha err = %v, want config_unlock_invalid", err)
	}
	if err := store.VerifyAndConsumeSystemUpdateChallenge(t.Context(), edDev, SystemUpdateActionRollback, "v0.5.0", shaA, proofA); !fault.HasCode(err, ErrorCodeUnlockInvalid) {
		t.Fatalf("wrong action err = %v, want config_unlock_invalid", err)
	}

	if err := store.VerifyAndConsumeSystemUpdateChallenge(t.Context(), edDev, SystemUpdateActionApply, "v0.5.0", shaA, proofA); err != nil {
		t.Fatalf("valid Ed25519 proof rejected: %v", err)
	}
	if err := store.VerifyAndConsumeSystemUpdateChallenge(t.Context(), edDev, SystemUpdateActionApply, "v0.5.0", shaA, proofA); !fault.HasCode(err, ErrorCodeUnlockInvalid) {
		t.Fatalf("replayed proof err = %v, want config_unlock_invalid", err)
	}

	chEC, err := store.IssueSystemUpdateChallenge(t.Context(), ecDev.ID, ecDev.OwnerID, SystemUpdateActionRollback, "v0.4.0", shaB)
	if err != nil {
		t.Fatalf("IssueSystemUpdateChallenge p256: %v", err)
	}
	msgEC, err := BuildSystemUpdateMessage(ecDev.ID, chEC.Nonce, SystemUpdateActionRollback, "v0.4.0", shaB)
	if err != nil {
		t.Fatalf("BuildSystemUpdateMessage p256: %v", err)
	}
	hashEC := sha256.Sum256(msgEC)
	sigEC, err := ecdsa.SignASN1(rand.Reader, ecPriv, hashEC[:])
	if err != nil {
		t.Fatalf("SignASN1: %v", err)
	}
	proofEC := &UnlockProof{
		Nonce:     chEC.Nonce,
		SigFormat: appdevice.SigFormatASN1DER,
		Signature: base64.StdEncoding.EncodeToString(sigEC),
	}
	if err := store.VerifyAndConsumeSystemUpdateChallenge(t.Context(), ecDev, SystemUpdateActionRollback, "v0.4.0", shaB, proofEC); err != nil {
		t.Fatalf("valid P-256 proof rejected: %v", err)
	}

	chExp, err := store.IssueSystemUpdateChallenge(t.Context(), edDev.ID, edDev.OwnerID, SystemUpdateActionApply, "v0.5.1", shaA)
	if err != nil {
		t.Fatalf("IssueSystemUpdateChallenge exp: %v", err)
	}
	msgExp, err := BuildSystemUpdateMessage(edDev.ID, chExp.Nonce, SystemUpdateActionApply, "v0.5.1", shaA)
	if err != nil {
		t.Fatalf("BuildSystemUpdateMessage exp: %v", err)
	}
	mu.Lock()
	now = now.Add(ChallengeTTL + time.Second)
	mu.Unlock()
	if err := store.VerifyAndConsumeSystemUpdateChallenge(t.Context(), edDev, SystemUpdateActionApply, "v0.5.1", shaA, &UnlockProof{
		Nonce:     chExp.Nonce,
		SigFormat: appdevice.SigFormatEd25519,
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(edPriv, msgExp)),
	}); !fault.HasCode(err, ErrorCodeUnlockInvalid) {
		t.Fatalf("expired proof err = %v, want config_unlock_invalid", err)
	}
}

func TestSystemUpdateChallengeWebAuthnAndConcurrentSingleUse(t *testing.T) {
	t.Parallel()
	db := openSystemUpdateTestDB(t)
	now := time.Date(2026, 12, 24, 11, 0, 0, 0, time.UTC)
	store, err := NewStore(db, StoreOptions{
		Clock: func() time.Time { return now },
		WebAuthn: &WebAuthnOptions{
			RPID:    "aura.example.com",
			Origins: []string{"https://aura.example.com"},
		},
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	deviceStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:       db,
		Identity: identity,
		Clock:    func() time.Time { return now },
	})
	setupTok, _, err := store.IssueSetupToken(t.Context())
	if err != nil {
		t.Fatalf("IssueSetupToken: %v", err)
	}
	webPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey web: %v", err)
	}
	claimed, err := store.ClaimSetupOwner(t.Context(), deviceStore, &SetupClaimInput{
		SetupToken:   setupTok,
		DeviceName:   "Owner Web",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(webPub),
	})
	if err != nil {
		t.Fatalf("ClaimSetupOwner: %v", err)
	}
	webDev := claimed.Device

	credPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey webauthn: %v", err)
	}
	coseKey := encodeTestCOSEES256(t, &credPriv.PublicKey)
	credID := base64.RawURLEncoding.EncodeToString([]byte("cred-sys-update-1"))
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO app_webauthn_credential (credential_id_b64, device_id, owner_id, public_key_cose, aaguid, sign_count, transports_json, created_at, last_used_at)
		VALUES (?, ?, ?, ?, '', 1, '["internal"]', ?, '')`,
		credID, webDev.ID, webDev.OwnerID, coseKey, formatUTCNano(now),
	); err != nil {
		t.Fatalf("insert webauthn credential: %v", err)
	}

	sha := strings.Repeat("c", 64)
	ch, err := store.IssueSystemUpdateChallenge(t.Context(), webDev.ID, webDev.OwnerID, SystemUpdateActionApply, "v0.7.0", sha)
	if err != nil {
		t.Fatalf("IssueSystemUpdateChallenge webauthn: %v", err)
	}
	if ch.WebAuthnOptions == nil || ch.WebAuthnOptions.Challenge == "" || len(ch.WebAuthnOptions.AllowCredentials) != 1 {
		t.Fatalf("expected populated webauthn_options, got %+v", ch.WebAuthnOptions)
	}

	clientDataJSON, err := json.Marshal(map[string]any{
		"type":      "webauthn.get",
		"challenge": ch.WebAuthnOptions.Challenge,
		"origin":    "https://aura.example.com",
	})
	if err != nil {
		t.Fatalf("marshal clientDataJSON: %v", err)
	}
	rpHash := sha256.Sum256([]byte("aura.example.com"))
	authData := make([]byte, 37)
	copy(authData[:32], rpHash[:])
	authData[32] = 0x05
	binary.BigEndian.PutUint32(authData[33:37], 2)

	clientDataHash := sha256.Sum256(clientDataJSON)
	signedPayload := append(append([]byte(nil), authData...), clientDataHash[:]...)
	digest := sha256.Sum256(signedPayload)
	sig, err := ecdsa.SignASN1(rand.Reader, credPriv, digest[:])
	if err != nil {
		t.Fatalf("SignASN1 webauthn: %v", err)
	}

	proof := &UnlockProof{
		Nonce: ch.Nonce,
		WebAuthn: &WebAuthnAssertion{
			CredentialID:      credID,
			ClientDataJSON:    base64.RawURLEncoding.EncodeToString(clientDataJSON),
			AuthenticatorData: base64.RawURLEncoding.EncodeToString(authData),
			Signature:         base64.RawURLEncoding.EncodeToString(sig),
		},
	}

	if err := store.VerifyAndConsumeSystemUpdateChallenge(t.Context(), webDev, SystemUpdateActionApply, "v0.7.0", sha, proof); err != nil {
		t.Fatalf("WebAuthn system update verify failed: %v", err)
	}
	if err := store.VerifyAndConsumeSystemUpdateChallenge(t.Context(), webDev, SystemUpdateActionApply, "v0.7.0", sha, proof); !fault.HasCode(err, ErrorCodeUnlockInvalid) {
		t.Fatalf("WebAuthn replay err = %v, want config_unlock_invalid", err)
	}

	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey ed25519: %v", err)
	}
	edDev := &appdevice.Device{
		ID:           "dev-race-1",
		OwnerID:      "owner-1",
		Platform:     appdevice.PlatformAndroid,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(edPub),
	}
	chRace, err := store.IssueSystemUpdateChallenge(t.Context(), edDev.ID, edDev.OwnerID, SystemUpdateActionApply, "v0.8.0", sha)
	if err != nil {
		t.Fatalf("IssueSystemUpdateChallenge race: %v", err)
	}
	msgRace, err := BuildSystemUpdateMessage(edDev.ID, chRace.Nonce, SystemUpdateActionApply, "v0.8.0", sha)
	if err != nil {
		t.Fatalf("BuildSystemUpdateMessage race: %v", err)
	}
	proofRace := &UnlockProof{
		Nonce:     chRace.Nonce,
		SigFormat: appdevice.SigFormatEd25519,
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(edPriv, msgRace)),
	}

	const workers = 6
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results <- store.VerifyAndConsumeSystemUpdateChallenge(t.Context(), edDev, SystemUpdateActionApply, "v0.8.0", sha, proofRace)
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	successes := 0
	for res := range results {
		if res == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent single-use successes = %d, want 1", successes)
	}
}

func encodeTestCOSEES256(t *testing.T, pub *ecdsa.PublicKey) []byte {
	t.Helper()
	uncompressed, err := pub.Bytes()
	if err != nil || len(uncompressed) != 65 {
		t.Fatalf("ecdsa public key bytes: len=%d err=%v", len(uncompressed), err)
	}
	out := []byte{
		0xa5,
		0x01, 0x02,
		0x03, 0x26,
		0x20, 0x01,
		0x21, 0x58, 0x20,
	}
	out = append(out, uncompressed[1:33]...)
	out = append(out, 0x22, 0x58, 0x20)
	out = append(out, uncompressed[33:65]...)
	return out
}
