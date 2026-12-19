//go:build matrix_native

package matrix

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func openTestCryptoPair(t *testing.T) (botStore *Store, botCrypto *CryptoMachine, ownerStore *Store, ownerCrypto *CryptoMachine, now time.Time) {
	t.Helper()
	ctx := t.Context()
	now = time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)

	botDB := filepath.Join(t.TempDir(), "bot_matrix_e2ee.db")
	ownerDB := filepath.Join(t.TempDir(), "owner_matrix_e2ee.db")

	var err error
	botStore, err = OpenStore(ctx, botDB, "owner", []byte("bot-master-encryption-key-material"))
	if err != nil {
		t.Fatalf("OpenStore bot: %v", err)
	}
	t.Cleanup(func() { _ = botStore.Close() })

	ownerStore, err = OpenStore(ctx, ownerDB, "peer", []byte("owner-master-encryption-key-material"))
	if err != nil {
		t.Fatalf("OpenStore owner: %v", err)
	}
	t.Cleanup(func() { _ = ownerStore.Close() })

	botCrypto, err = NewCryptoMachine(ctx, botStore, "@aura:example.org", "AURA01", now)
	if err != nil {
		t.Fatalf("NewCryptoMachine bot: %v", err)
	}
	ownerCrypto, err = NewCryptoMachine(ctx, ownerStore, "@owner:example.org", "OWNER01", now)
	if err != nil {
		t.Fatalf("NewCryptoMachine owner: %v", err)
	}
	return botStore, botCrypto, ownerStore, ownerCrypto, now
}

func verifyBidirectional(t *testing.T, botStore *Store, botCrypto *CryptoMachine, ownerStore *Store, ownerCrypto *CryptoMachine, now time.Time) {
	t.Helper()
	ctx := t.Context()
	botCurve, botEd := botCrypto.IdentityKeys()
	ownerCurve, ownerEd := ownerCrypto.IdentityKeys()

	rec, err := botStore.UpsertObservedDevice(ctx, "@owner:example.org", "OWNER01", ownerCurve, ownerEd, now)
	if err != nil {
		t.Fatalf("bot UpsertObservedDevice: %v", err)
	}
	if rec.TrustState != TrustUnverified {
		t.Fatalf("newly seen device must be unverified, got %s", rec.TrustState)
	}
	if _, err := ownerStore.UpsertObservedDevice(ctx, "@aura:example.org", "AURA01", botCurve, botEd, now); err != nil {
		t.Fatalf("owner UpsertObservedDevice: %v", err)
	}

	ephem, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ephemeral key: %v", err)
	}
	peerPub := base64.RawStdEncoding.EncodeToString(ephem.PublicKey().Bytes())
	pv, err := botCrypto.StartVerification("@owner:example.org", "OWNER01", "tx-verify-1", peerPub, now)
	if err != nil {
		t.Fatalf("StartVerification: %v", err)
	}
	if err := botCrypto.ConfirmVerification(ctx, "@owner:example.org", "OWNER01", "tx-verify-1", "000000-wrong", "local-owner", now); !fault.HasCode(err, ErrorCodeUnverifiedDevice) {
		t.Fatalf("wrong SAS confirmation err = %v, want %s", err, ErrorCodeUnverifiedDevice)
	}
	pv2, err := botCrypto.StartVerification("@owner:example.org", "OWNER01", "tx-verify-2", peerPub, now)
	if err != nil {
		t.Fatalf("StartVerification 2: %v", err)
	}
	if err := botCrypto.ConfirmVerification(ctx, "@owner:example.org", "OWNER01", "tx-verify-2", pv2.SASCode, "local-owner", now); err != nil {
		t.Fatalf("ConfirmVerification: %v", err)
	}
	if err := ownerStore.SetDeviceTrust(ctx, "@aura:example.org", "AURA01", TrustVerified, "m.sas.v1", "owner_sas_confirmed", "local-owner", now); err != nil {
		t.Fatalf("owner SetDeviceTrust: %v", err)
	}
	_ = pv
}

func TestStorePermissionsAndMigrationChecksumEnforcement(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "matrix_e2ee.db")
	store, err := OpenStore(ctx, dbPath, "owner", []byte("store-encryption-secret-material"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("Stat db: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("db permissions = %o, want 0600", perm)
	}

	rawDB, err := sqlite.Open(ctx, dbPath, sqlite.Options{MaxOpenConnections: 1})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	if _, err := rawDB.ExecContext(ctx, `UPDATE schema_migration SET checksum = 'tampered' WHERE version = 1`); err != nil {
		_ = rawDB.Close()
		t.Fatalf("tamper checksum: %v", err)
	}
	_ = rawDB.Close()

	if _, err := OpenStore(ctx, dbPath, "owner", []byte("store-encryption-secret-material")); !fault.HasCode(err, ErrorCodeMigrationInvalid) {
		t.Fatalf("OpenStore after checksum tamper err = %v, want %s", err, ErrorCodeMigrationInvalid)
	}
}

func TestCryptoAccountVersionMismatchFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	dbPath := filepath.Join(t.TempDir(), "matrix_e2ee.db")
	store, err := OpenStore(ctx, dbPath, "owner", []byte("store-encryption-secret-material"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	if _, err := NewCryptoMachine(ctx, store, "@aura:example.org", "AURA01", now); err != nil {
		t.Fatalf("NewCryptoMachine: %v", err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE matrix_account_state SET crypto_version = 'unsupported-v0' WHERE instance = 'owner'`); err != nil {
		t.Fatalf("tamper crypto_version: %v", err)
	}
	if _, err := NewCryptoMachine(ctx, store, "@aura:example.org", "AURA01", now); !fault.HasCode(err, ErrorCodeCryptoUnsupported) {
		t.Fatalf("NewCryptoMachine err = %v, want %s", err, ErrorCodeCryptoUnsupported)
	}
	_ = store.Close()
}

func TestE2EEConformanceMegolmOlmVerificationReplayAndThreats(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	botStore, botCrypto, ownerStore, ownerCrypto, now := openTestCryptoPair(t)
	verifyBidirectional(t, botStore, botCrypto, ownerStore, ownerCrypto, now)

	audit, err := botStore.ListTrustAudit(ctx)
	if err != nil {
		t.Fatalf("ListTrustAudit: %v", err)
	}
	if len(audit) != 1 || audit[0].NewState != TrustVerified || audit[0].Actor != "local-owner" {
		t.Fatalf("audit = %+v, want 1 verified audit entry", audit)
	}

	roomID := "!encrypted:example.org"
	enc, share, err := ownerCrypto.EncryptRoomEvent(ctx, roomID, eventTypeMessage, map[string]any{"msgtype": "m.text", "body": "secret hello"}, now)
	if err != nil {
		t.Fatalf("owner EncryptRoomEvent: %v", err)
	}
	if share == nil {
		t.Fatal("expected initial outbound session to produce a room key share")
	}

	if _, err := botCrypto.DecryptRoomEvent(ctx, roomID, "@owner:example.org", enc, now); !fault.HasCode(err, ErrorCodeUndecryptable) {
		t.Fatalf("DecryptRoomEvent before key share err = %v, want %s", err, ErrorCodeUndecryptable)
	}

	olmEnv, err := ownerCrypto.EncryptToDevice(ctx, "@aura:example.org", "AURA01", eventTypeRoomKey, share, now)
	if err != nil {
		t.Fatalf("owner EncryptToDevice: %v", err)
	}
	decryptedTD, err := botCrypto.DecryptToDevice(ctx, "@owner:example.org", olmEnv, now)
	if err != nil {
		t.Fatalf("bot DecryptToDevice: %v", err)
	}
	var receivedShare RoomKeyShare
	if err := json.Unmarshal(decryptedTD.Content, &receivedShare); err != nil {
		t.Fatalf("unmarshal received share: %v", err)
	}
	if err := botCrypto.ImportInboundRoomKey(ctx, "@owner:example.org", olmEnv.SenderDevice, olmEnv.SenderKey, &receivedShare, now); err != nil {
		t.Fatalf("ImportInboundRoomKey: %v", err)
	}

	if _, err := botCrypto.DecryptToDevice(ctx, "@owner:example.org", olmEnv, now); !fault.HasCode(err, ErrorCodeReplayDetected) {
		t.Fatalf("replayed Olm DecryptToDevice err = %v, want %s", err, ErrorCodeReplayDetected)
	}

	plain, err := botCrypto.DecryptRoomEvent(ctx, roomID, "@owner:example.org", enc, now)
	if err != nil {
		t.Fatalf("bot DecryptRoomEvent: %v", err)
	}
	if plain.RoomID != roomID || plain.Type != eventTypeMessage {
		t.Fatalf("decrypted event = %+v", plain)
	}

	if _, err := botCrypto.DecryptRoomEvent(ctx, roomID, "@owner:example.org", enc, now); !fault.HasCode(err, ErrorCodeReplayDetected) {
		t.Fatalf("replayed Megolm DecryptRoomEvent err = %v, want %s", err, ErrorCodeReplayDetected)
	}

	enc2, share2, err := ownerCrypto.EncryptRoomEvent(ctx, roomID, eventTypeMessage, map[string]any{"msgtype": "m.text", "body": "second"}, now)
	if err != nil {
		t.Fatalf("owner EncryptRoomEvent 2: %v", err)
	}
	if share2 != nil {
		t.Fatal("did not expect key rotation on second message")
	}

	if _, err := botCrypto.DecryptRoomEvent(ctx, "!otherroom:example.org", "@owner:example.org", enc2, now); !fault.HasCode(err, ErrorCodeUndecryptable) {
		t.Fatalf("cross-room transplant err = %v, want %s", err, ErrorCodeUndecryptable)
	}

	tampered := *enc2
	tampered.Ciphertext = base64.RawStdEncoding.EncodeToString([]byte("tampered-ciphertext-bytes"))
	if _, err := botCrypto.DecryptRoomEvent(ctx, roomID, "@owner:example.org", &tampered, now); !fault.HasCode(err, ErrorCodeCryptoIntegrity) {
		t.Fatalf("tampered ciphertext err = %v, want %s", err, ErrorCodeCryptoIntegrity)
	}

	badAlg := *enc2
	badAlg.Algorithm = "m.unsupported.v0"
	if _, err := botCrypto.DecryptRoomEvent(ctx, roomID, "@owner:example.org", &badAlg, now); !fault.HasCode(err, ErrorCodeCryptoUnsupported) {
		t.Fatalf("unsupported algorithm err = %v, want %s", err, ErrorCodeCryptoUnsupported)
	}

	if _, err := botCrypto.DecryptRoomEvent(ctx, roomID, "@otheruser:example.org", enc2, now); !fault.HasCode(err, ErrorCodeUnverifiedDevice) {
		t.Fatalf("cross-user device trust bypass err = %v, want %s", err, ErrorCodeUnverifiedDevice)
	}

	ownerCrypto.SetRotationPolicy(2, time.Hour)
	enc3, share3, err := ownerCrypto.EncryptRoomEvent(ctx, roomID, eventTypeMessage, map[string]any{"msgtype": "m.text", "body": "rotated"}, now)
	if err != nil {
		t.Fatalf("owner EncryptRoomEvent rotated: %v", err)
	}
	if share3 == nil || enc3.SessionID == enc.SessionID {
		t.Fatal("expected outbound megolm session rotation at message limit")
	}

	if _, err := botStore.UpsertObservedDevice(ctx, "@owner:example.org", "OWNER01", "DIFFERENT_KEY", "DIFFERENT_ED", now); !fault.HasCode(err, ErrorCodeDeviceKeyChanged) {
		t.Fatalf("device key change err = %v, want %s", err, ErrorCodeDeviceKeyChanged)
	}
	changedDev, found, err := botStore.GetDevice(ctx, "@owner:example.org", "OWNER01")
	if err != nil || !found || changedDev.TrustState != TrustBlacklisted {
		t.Fatalf("changed device = %+v (found=%v, err=%v), want blacklisted", changedDev, found, err)
	}
}

func TestCryptoRegressionDirectionalOlmRatchetPersistenceImmutabilityAndKeyChange(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	botStore, botCrypto, ownerStore, ownerCrypto, now := openTestCryptoPair(t)
	verifyBidirectional(t, botStore, botCrypto, ownerStore, ownerCrypto, now)

	botCurve, _ := botCrypto.IdentityKeys()
	ownerCurve, _ := ownerCrypto.IdentityKeys()
	sessID := olmSessionID(botCurve, ownerCurve)
	shared := make([]byte, 32)
	_, _ = rand.Read(shared)
	k1, n1, err := deriveOlmMessageKeys(shared, sessID, botCurve, ownerCurve, 0)
	if err != nil {
		t.Fatalf("deriveOlmMessageKeys A->B: %v", err)
	}
	k2, n2, err := deriveOlmMessageKeys(shared, sessID, ownerCurve, botCurve, 0)
	if err != nil {
		t.Fatalf("deriveOlmMessageKeys B->A: %v", err)
	}
	if bytes.Equal(k1, k2) || bytes.Equal(n1, n2) {
		t.Fatal("directional Olm keys/nonces must differ between A->B and B->A for counter 0")
	}

	mA, err := botCrypto.EncryptToDevice(ctx, "@owner:example.org", "OWNER01", "m.test", map[string]string{"dir": "a2b"}, now)
	if err != nil {
		t.Fatalf("bot EncryptToDevice: %v", err)
	}
	mB, err := ownerCrypto.EncryptToDevice(ctx, "@aura:example.org", "AURA01", "m.test", map[string]string{"dir": "b2a"}, now)
	if err != nil {
		t.Fatalf("owner EncryptToDevice: %v", err)
	}
	if mA.Counter != 0 || mB.Counter != 0 {
		t.Fatalf("expected both peers to start at counter 0, got %d and %d", mA.Counter, mB.Counter)
	}
	if _, err := ownerCrypto.DecryptToDevice(ctx, "@aura:example.org", mA, now); err != nil {
		t.Fatalf("owner DecryptToDevice: %v", err)
	}
	if _, err := botCrypto.DecryptToDevice(ctx, "@owner:example.org", mB, now); err != nil {
		t.Fatalf("bot DecryptToDevice: %v", err)
	}

	roomID := "!ratchet:example.org"
	enc0, share, err := ownerCrypto.EncryptRoomEvent(ctx, roomID, eventTypeMessage, map[string]any{"msgtype": "m.text", "body": "m0"}, now)
	if err != nil {
		t.Fatalf("EncryptRoomEvent 0: %v", err)
	}
	if err := botCrypto.ImportInboundRoomKey(ctx, "@owner:example.org", "OWNER01", ownerCurve, share, now); err != nil {
		t.Fatalf("ImportInboundRoomKey: %v", err)
	}
	if _, err := botCrypto.DecryptRoomEvent(ctx, roomID, "@owner:example.org", enc0, now); err != nil {
		t.Fatalf("DecryptRoomEvent 0: %v", err)
	}

	stored, found, err := botStore.LoadInboundSession(ctx, roomID, share.SessionID)
	if err != nil || !found {
		t.Fatalf("LoadInboundSession: found=%v err=%v", found, err)
	}
	var state megolmSessionState
	if err := json.Unmarshal(stored.SessionData, &state); err != nil {
		t.Fatalf("unmarshal inbound state: %v", err)
	}
	if state.ChainIndex != 1 || state.MinIndex != 1 {
		t.Fatalf("inbound ratchet not persisted forward: chain=%d min=%d, want 1/1", state.ChainIndex, state.MinIndex)
	}

	if err := botCrypto.ImportInboundRoomKey(ctx, "@owner:example.org", "OWNER01", ownerCurve, share, now); err != nil {
		t.Fatalf("idempotent re-import err = %v", err)
	}
	if _, err := botCrypto.DecryptRoomEvent(ctx, roomID, "@owner:example.org", enc0, now); !fault.HasCode(err, ErrorCodeReplayDetected) {
		t.Fatalf("re-import must not reset replay state; err = %v, want %s", err, ErrorCodeReplayDetected)
	}

	hijackShare := *share
	hijackShare.SigningKey = base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	if err := botCrypto.ImportInboundRoomKey(ctx, "@owner:example.org", "OWNER01", ownerCurve, &hijackShare, now); !fault.HasCode(err, ErrorCodeCryptoIntegrity) {
		t.Fatalf("conflicting signing key import err = %v, want %s", err, ErrorCodeCryptoIntegrity)
	}

	if _, _, err := botCrypto.EncryptRoomEvent(ctx, roomID, eventTypeMessage, map[string]any{"msgtype": "m.text", "body": "out"}, now); err != nil {
		t.Fatalf("bot EncryptRoomEvent: %v", err)
	}
	if _, err := botStore.UpsertObservedDevice(ctx, "@owner:example.org", "UNVERIFIED01", "curve-a", "ed-a", now); err != nil {
		t.Fatalf("insert unverified device: %v", err)
	}
	if _, err := botStore.UpsertObservedDevice(ctx, "@owner:example.org", "UNVERIFIED01", "curve-b", "ed-b", now); !fault.HasCode(err, ErrorCodeDeviceKeyChanged) {
		t.Fatalf("unverified key change err = %v, want %s", err, ErrorCodeDeviceKeyChanged)
	}
	uDev, found, err := botStore.GetDevice(ctx, "@owner:example.org", "UNVERIFIED01")
	if err != nil || !found || uDev.TrustState != TrustBlacklisted {
		t.Fatalf("unverified device after key change = %+v, want blacklisted", uDev)
	}
	if _, outFound, err := botStore.LoadOutboundSession(ctx, roomID); err != nil || outFound {
		t.Fatalf("outbound session must be invalidated on device key change: found=%v err=%v", outFound, err)
	}
}

func TestEncryptedBackupRestoreAndLockSemantics(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	botStore, botCrypto, ownerStore, ownerCrypto, now := openTestCryptoPair(t)
	verifyBidirectional(t, botStore, botCrypto, ownerStore, ownerCrypto, now)

	roomID := "!backup:example.org"
	enc, share, err := ownerCrypto.EncryptRoomEvent(ctx, roomID, eventTypeMessage, map[string]any{"msgtype": "m.text", "body": "after-restore"}, now)
	if err != nil {
		t.Fatalf("EncryptRoomEvent: %v", err)
	}
	ownerCurve, _ := ownerCrypto.IdentityKeys()
	if err := botCrypto.ImportInboundRoomKey(ctx, "@owner:example.org", "OWNER01", ownerCurve, share, now); err != nil {
		t.Fatalf("ImportInboundRoomKey: %v", err)
	}

	backupKey := []byte("backup-passphrase-secret-material-32")
	blob, err := botStore.ExportEncryptedBackup(ctx, backupKey)
	if err != nil {
		t.Fatalf("ExportEncryptedBackup: %v", err)
	}

	freshDB := filepath.Join(t.TempDir(), "restored_matrix_e2ee.db")
	restoredStore, err := OpenStore(ctx, freshDB, "owner", []byte("new-host-store-master-key-material"))
	if err != nil {
		t.Fatalf("OpenStore restored: %v", err)
	}
	defer func() { _ = restoredStore.Close() }()

	if err := restoredStore.ImportEncryptedBackup(ctx, []byte("wrong-backup-key-material-00000"), blob, now); !fault.HasCode(err, ErrorCodeBackupInvalid) {
		t.Fatalf("ImportEncryptedBackup wrong key err = %v, want %s", err, ErrorCodeBackupInvalid)
	}
	if err := restoredStore.ImportEncryptedBackup(ctx, backupKey, blob, now); err != nil {
		t.Fatalf("ImportEncryptedBackup: %v", err)
	}

	restoredCrypto, err := NewCryptoMachine(ctx, restoredStore, "@aura:example.org", "AURA01", now)
	if err != nil {
		t.Fatalf("NewCryptoMachine restored: %v", err)
	}
	decrypted, err := restoredCrypto.DecryptRoomEvent(ctx, roomID, "@owner:example.org", enc, now)
	if err != nil {
		t.Fatalf("DecryptRoomEvent after restore: %v", err)
	}
	if decrypted.RoomID != roomID {
		t.Fatalf("decrypted room = %q, want %q", decrypted.RoomID, roomID)
	}

	restoredStore.Lock()
	if _, err := restoredCrypto.DecryptRoomEvent(ctx, roomID, "@owner:example.org", enc, now); !fault.HasCode(err, ErrorCodeStoreLocked) {
		t.Fatalf("DecryptRoomEvent after Lock err = %v, want %s", err, ErrorCodeStoreLocked)
	}
	var _ *sql.DB
}
