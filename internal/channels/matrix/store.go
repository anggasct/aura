//go:build matrix_native

package matrix

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"golang.org/x/crypto/hkdf"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	storeMigrationOwner = "channel_matrix"
	storeBackupVersion  = 1
	storeNonceBytes     = 12
	storeKeyBytes       = 32
	maxReplayWindowSize = 4096
)

type TrustState string

const (
	TrustUnverified  TrustState = "unverified"
	TrustVerified    TrustState = "verified"
	TrustBlacklisted TrustState = "blacklisted"
)

type EventStatus string

const (
	EventStatusAccepted EventStatus = "accepted"
	EventStatusRejected EventStatus = "rejected"
	EventStatusRedacted EventStatus = "redacted"
)

type DeviceRecord struct {
	UserID             string     `json:"user_id"`
	DeviceID           string     `json:"device_id"`
	Curve25519Key      string     `json:"curve25519_key"`
	Ed25519Key         string     `json:"ed25519_key"`
	TrustState         TrustState `json:"trust_state"`
	VerifiedBy         string     `json:"verified_by,omitempty"`
	VerificationMethod string     `json:"verification_method,omitempty"`
	UpdatedAt          string     `json:"updated_at"`
}

type TrustAuditEntry struct {
	ID            int64      `json:"id"`
	UserID        string     `json:"user_id"`
	DeviceID      string     `json:"device_id"`
	PreviousState TrustState `json:"previous_state"`
	NewState      TrustState `json:"new_state"`
	Reason        string     `json:"reason"`
	Actor         string     `json:"actor"`
	RecordedAt    string     `json:"recorded_at"`
}

type EventDedupeRecord struct {
	EventID        string      `json:"event_id"`
	RoomID         string      `json:"room_id"`
	EventType      string      `json:"event_type"`
	RelationTarget string      `json:"relation_target,omitempty"`
	Status         EventStatus `json:"status"`
	NormalizedHash string      `json:"normalized_hash"`
	RecordedAt     string      `json:"recorded_at"`
}

type MediaDedupeRecord struct {
	MXCURI        string `json:"mxc_uri"`
	SHA256Hex     string `json:"sha256_hex"`
	ArtifactRefID string `json:"artifact_ref_id"`
	SizeBytes     int64  `json:"size_bytes"`
	MIMEType      string `json:"mime_type"`
	RecordedAt    string `json:"recorded_at"`
}

type AccountMetadata struct {
	Instance        string `json:"instance"`
	UserID          string `json:"user_id"`
	DeviceID        string `json:"device_id"`
	CryptoVersion   string `json:"crypto_version"`
	ProtocolVersion string `json:"protocol_version"`
	Identity        []byte `json:"identity"`
}

type backupPayload struct {
	Version          int                 `json:"version"`
	Instance         string              `json:"instance"`
	Account          *AccountMetadata    `json:"account,omitempty"`
	Devices          []DeviceRecord      `json:"devices"`
	InboundSessions  []backupInboundRow  `json:"inbound_sessions"`
	OutboundSessions []backupOutboundRow `json:"outbound_sessions"`
	OlmSessions      []backupOlmRow      `json:"olm_sessions"`
}

type backupInboundRow struct {
	RoomID         string `json:"room_id"`
	SessionID      string `json:"session_id"`
	SenderKey      string `json:"sender_key"`
	SenderDeviceID string `json:"sender_device_id"`
	SessionData    []byte `json:"session_data"`
	MaxSeenIndex   int64  `json:"max_seen_index"`
	SeenIndices    []int  `json:"seen_indices"`
}

type backupOutboundRow struct {
	RoomID       string `json:"room_id"`
	SessionID    string `json:"session_id"`
	SessionData  []byte `json:"session_data"`
	MessageIndex int64  `json:"message_index"`
	CreatedAt    string `json:"created_at"`
	RotatedAt    string `json:"rotated_at"`
}

type backupOlmRow struct {
	PeerCurve25519 string `json:"peer_curve25519"`
	SessionID      string `json:"session_id"`
	SessionData    []byte `json:"session_data"`
}

type backupEnvelope struct {
	Version    int    `json:"version"`
	Instance   string `json:"instance"`
	Salt       []byte `json:"salt"`
	Ciphertext []byte `json:"ciphertext"`
}

type Store struct {
	db       *sql.DB
	instance string
	mu       sync.RWMutex
	key      []byte
	locked   bool
}

func MatrixMigrations() []sqlite.Migration {
	return []sqlite.Migration{
		{
			Version: 1,
			Owner:   storeMigrationOwner,
			SQL: `
CREATE TABLE matrix_account_state (
    instance TEXT PRIMARY KEY,
    user_id TEXT NOT NULL,
    device_id TEXT NOT NULL,
    crypto_version TEXT NOT NULL,
    protocol_version TEXT NOT NULL,
    sealed_identity BLOB NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE matrix_sync_checkpoint (
    instance TEXT PRIMARY KEY,
    next_batch TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE matrix_event_dedupe (
    instance TEXT NOT NULL,
    event_id TEXT NOT NULL,
    room_id TEXT NOT NULL,
    event_type TEXT NOT NULL,
    relation_target TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    normalized_hash TEXT NOT NULL,
    recorded_at TEXT NOT NULL,
    PRIMARY KEY (instance, event_id)
);

CREATE TABLE matrix_device_trust (
    instance TEXT NOT NULL,
    user_id TEXT NOT NULL,
    device_id TEXT NOT NULL,
    curve25519_key TEXT NOT NULL,
    ed25519_key TEXT NOT NULL,
    trust_state TEXT NOT NULL,
    verified_by TEXT NOT NULL DEFAULT '',
    verification_method TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL,
    PRIMARY KEY (instance, user_id, device_id)
);

CREATE TABLE matrix_trust_audit (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    instance TEXT NOT NULL,
    user_id TEXT NOT NULL,
    device_id TEXT NOT NULL,
    previous_state TEXT NOT NULL,
    new_state TEXT NOT NULL,
    reason TEXT NOT NULL,
    actor TEXT NOT NULL,
    recorded_at TEXT NOT NULL
);

CREATE TABLE matrix_inbound_sessions (
    instance TEXT NOT NULL,
    room_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    sender_key TEXT NOT NULL,
    sender_device_id TEXT NOT NULL,
    sealed_session BLOB NOT NULL,
    max_seen_index INTEGER NOT NULL DEFAULT -1,
    seen_indices TEXT NOT NULL DEFAULT '[]',
    updated_at TEXT NOT NULL,
    PRIMARY KEY (instance, room_id, session_id)
);

CREATE TABLE matrix_outbound_sessions (
    instance TEXT NOT NULL,
    room_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    sealed_session BLOB NOT NULL,
    message_index INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    rotated_at TEXT NOT NULL,
    PRIMARY KEY (instance, room_id)
);

CREATE TABLE matrix_olm_sessions (
    instance TEXT NOT NULL,
    peer_curve25519 TEXT NOT NULL,
    session_id TEXT NOT NULL,
    sealed_session BLOB NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (instance, peer_curve25519, session_id)
);

CREATE TABLE matrix_media_dedupe (
    instance TEXT NOT NULL,
    mxc_uri TEXT NOT NULL,
    sha256_hex TEXT NOT NULL,
    artifact_ref_id TEXT NOT NULL,
    size_bytes INTEGER NOT NULL,
    mime_type TEXT NOT NULL,
    recorded_at TEXT NOT NULL,
    PRIMARY KEY (instance, mxc_uri, sha256_hex)
);`,
		},
	}
}

func OpenStore(ctx context.Context, dbPath, instance string, masterKey []byte) (*Store, error) {
	if dbPath == "" || instance == "" || len(masterKey) < 16 {
		return nil, fault.New(ErrorCodeInvalidArgument, "store path, instance, and encryption key are required")
	}
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{MaxOpenConnections: 1})
	if err != nil {
		return nil, fault.Wrap(ErrorCodeStorageFailed, "open matrix crypto database", err)
	}
	if err := sqlite.Migrate(ctx, db, MatrixMigrations()); err != nil {
		_ = db.Close()
		if fault.HasCode(err, sqlite.ErrorCodeMigrationChecksumMismatch) || fault.HasCode(err, sqlite.ErrorCodeMigrationSequenceInvalid) {
			return nil, fault.Wrap(ErrorCodeMigrationInvalid, "matrix schema migration verification failed", err)
		}
		return nil, fault.Wrap(ErrorCodeStorageFailed, "migrate matrix crypto database", err)
	}
	derivedKey, err := deriveStoreKey(masterKey, []byte("aura-matrix-store-v1:"+instance))
	if err != nil {
		_ = db.Close()
		return nil, fault.Wrap(ErrorCodeStorageFailed, "derive matrix store key", err)
	}
	return &Store{
		db:       db,
		instance: instance,
		key:      derivedKey,
	}, nil
}

func deriveStoreKey(secretMaterial, info []byte) ([]byte, error) {
	r := hkdf.New(sha256.New, secretMaterial, nil, info)
	out := make([]byte, storeKeyBytes)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) Lock() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.key)
	s.key = nil
	s.locked = true
}

func (s *Store) IsLocked() bool {
	if s == nil {
		return true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.locked
}

func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	s.Lock()
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) seal(aad string, plaintext []byte) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.locked || len(s.key) != storeKeyBytes {
		return nil, fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	return sealWithKey(s.key, []byte(aad), plaintext)
}

func (s *Store) unseal(aad string, ciphertext []byte) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.locked || len(s.key) != storeKeyBytes {
		return nil, fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	return unsealWithKey(s.key, []byte(aad), ciphertext)
}

func sealWithKey(key, aad, plaintext []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "initialize store cipher", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "initialize store aead", err)
	}
	nonce := make([]byte, storeNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "generate store nonce", err)
	}
	out := make([]byte, storeNonceBytes, storeNonceBytes+len(plaintext)+gcm.Overhead())
	copy(out, nonce)
	return gcm.Seal(out, nonce, plaintext, aad), nil
}

func unsealWithKey(key, aad, ciphertext []byte) ([]byte, error) {
	if len(ciphertext) < storeNonceBytes+16 {
		return nil, fault.New(ErrorCodeCryptoIntegrity, "encrypted store payload is truncated")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "initialize store cipher", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "initialize store aead", err)
	}
	nonce := ciphertext[:storeNonceBytes]
	body := ciphertext[storeNonceBytes:]
	plaintext, err := gcm.Open(nil, nonce, body, aad)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCryptoIntegrity, "decrypt store payload failed", err)
	}
	return plaintext, nil
}

func (s *Store) LoadAccountState(ctx context.Context) (*AccountMetadata, bool, error) {
	if s.IsLocked() {
		return nil, false, fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	var meta AccountMetadata
	var sealed []byte
	err := sqlite.Conn(ctx, s.db).QueryRowContext(
		ctx,
		`SELECT instance, user_id, device_id, crypto_version, protocol_version, sealed_identity FROM matrix_account_state WHERE instance = ?`,
		s.instance,
	).Scan(&meta.Instance, &meta.UserID, &meta.DeviceID, &meta.CryptoVersion, &meta.ProtocolVersion, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fault.Wrap(ErrorCodeStorageFailed, "load matrix account state", sqlite.Classify(err))
	}
	plain, err := s.unseal("matrix_account_state:"+s.instance, sealed)
	if err != nil {
		return nil, false, err
	}
	meta.Identity = plain
	return &meta, true, nil
}

func (s *Store) SaveAccountState(ctx context.Context, meta *AccountMetadata, at time.Time) error {
	if meta == nil {
		return fault.New(ErrorCodeInvalidArgument, "account metadata must not be nil")
	}
	sealed, err := s.seal("matrix_account_state:"+s.instance, meta.Identity)
	if err != nil {
		return err
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(
		ctx,
		`INSERT INTO matrix_account_state (instance, user_id, device_id, crypto_version, protocol_version, sealed_identity, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(instance) DO UPDATE SET
		   user_id = excluded.user_id,
		   device_id = excluded.device_id,
		   crypto_version = excluded.crypto_version,
		   protocol_version = excluded.protocol_version,
		   sealed_identity = excluded.sealed_identity,
		   updated_at = excluded.updated_at`,
		s.instance, meta.UserID, meta.DeviceID, meta.CryptoVersion, meta.ProtocolVersion, sealed, at.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "save matrix account state", sqlite.Classify(err))
	}
	return nil
}

func (s *Store) LoadCheckpoint(ctx context.Context) (nextBatch string, found bool, err error) {
	err = sqlite.Conn(ctx, s.db).QueryRowContext(
		ctx,
		`SELECT next_batch FROM matrix_sync_checkpoint WHERE instance = ?`,
		s.instance,
	).Scan(&nextBatch)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fault.Wrap(ErrorCodeStorageFailed, "load matrix sync checkpoint", sqlite.Classify(err))
	}
	return nextBatch, true, nil
}

func (s *Store) SaveCheckpoint(ctx context.Context, nextBatch string, at time.Time) error {
	if nextBatch == "" {
		return fault.New(ErrorCodeInvalidArgument, "next_batch must not be empty")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(
		ctx,
		`INSERT INTO matrix_sync_checkpoint (instance, next_batch, updated_at)
		 VALUES (?, ?, ?)
		 ON CONFLICT(instance) DO UPDATE SET
		   next_batch = excluded.next_batch,
		   updated_at = excluded.updated_at`,
		s.instance, nextBatch, at.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "save matrix sync checkpoint", sqlite.Classify(err))
	}
	return nil
}

func (s *Store) LookupEvent(ctx context.Context, eventID string) (EventDedupeRecord, bool, error) {
	var rec EventDedupeRecord
	err := sqlite.Conn(ctx, s.db).QueryRowContext(
		ctx,
		`SELECT event_id, room_id, event_type, relation_target, status, normalized_hash, recorded_at
		 FROM matrix_event_dedupe WHERE instance = ? AND event_id = ?`,
		s.instance, eventID,
	).Scan(&rec.EventID, &rec.RoomID, &rec.EventType, &rec.RelationTarget, &rec.Status, &rec.NormalizedHash, &rec.RecordedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return EventDedupeRecord{}, false, nil
	}
	if err != nil {
		return EventDedupeRecord{}, false, fault.Wrap(ErrorCodeStorageFailed, "lookup matrix event dedupe", sqlite.Classify(err))
	}
	return rec, true, nil
}

func (s *Store) RecordEvent(ctx context.Context, rec *EventDedupeRecord) (inserted bool, err error) {
	if rec == nil || rec.EventID == "" {
		return false, fault.New(ErrorCodeInvalidArgument, "event dedupe record must not be nil")
	}
	res, execErr := sqlite.Conn(ctx, s.db).ExecContext(
		ctx,
		`INSERT INTO matrix_event_dedupe (instance, event_id, room_id, event_type, relation_target, status, normalized_hash, recorded_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(instance, event_id) DO NOTHING`,
		s.instance, rec.EventID, rec.RoomID, rec.EventType, rec.RelationTarget, string(rec.Status), rec.NormalizedHash, rec.RecordedAt,
	)
	if execErr != nil {
		return false, fault.Wrap(ErrorCodeStorageFailed, "record matrix event dedupe", sqlite.Classify(execErr))
	}
	affected, rowsErr := res.RowsAffected()
	if rowsErr != nil {
		return false, fault.Wrap(ErrorCodeStorageFailed, "read affected rows", sqlite.Classify(rowsErr))
	}
	return affected > 0, nil
}

func (s *Store) UpsertObservedDevice(ctx context.Context, userID, deviceID, curve25519Key, ed25519Key string, at time.Time) (DeviceRecord, error) {
	if userID == "" || deviceID == "" || curve25519Key == "" || ed25519Key == "" {
		return DeviceRecord{}, fault.New(ErrorCodeInvalidArgument, "device identity fields are required")
	}
	var out DeviceRecord
	var keyChanged bool
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		existing, found, loadErr := s.GetDevice(txCtx, userID, deviceID)
		if loadErr != nil {
			return loadErr
		}
		nowStr := at.UTC().Format(time.RFC3339Nano)
		if !found {
			_, execErr := sqlite.Conn(txCtx, s.db).ExecContext(
				txCtx,
				`INSERT INTO matrix_device_trust (instance, user_id, device_id, curve25519_key, ed25519_key, trust_state, verified_by, verification_method, updated_at)
				 VALUES (?, ?, ?, ?, ?, ?, '', '', ?)`,
				s.instance, userID, deviceID, curve25519Key, ed25519Key, string(TrustUnverified), nowStr,
			)
			if execErr != nil {
				return fault.Wrap(ErrorCodeStorageFailed, "insert observed device", sqlite.Classify(execErr))
			}
			out = DeviceRecord{
				UserID:        userID,
				DeviceID:      deviceID,
				Curve25519Key: curve25519Key,
				Ed25519Key:    ed25519Key,
				TrustState:    TrustUnverified,
				UpdatedAt:     nowStr,
			}
			return nil
		}
		if existing.Curve25519Key != curve25519Key || existing.Ed25519Key != ed25519Key {
			if existing.TrustState != TrustBlacklisted {
				if _, execErr := sqlite.Conn(txCtx, s.db).ExecContext(
					txCtx,
					`UPDATE matrix_device_trust SET trust_state = ?, updated_at = ? WHERE instance = ? AND user_id = ? AND device_id = ?`,
					string(TrustBlacklisted), nowStr, s.instance, userID, deviceID,
				); execErr != nil {
					return fault.Wrap(ErrorCodeStorageFailed, "blacklist changed device", sqlite.Classify(execErr))
				}
				if _, auditErr := sqlite.Conn(txCtx, s.db).ExecContext(
					txCtx,
					`INSERT INTO matrix_trust_audit (instance, user_id, device_id, previous_state, new_state, reason, actor, recorded_at)
					 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
					s.instance, userID, deviceID, string(existing.TrustState), string(TrustBlacklisted), "device_key_changed", "system", nowStr,
				); auditErr != nil {
					return fault.Wrap(ErrorCodeStorageFailed, "audit changed device", sqlite.Classify(auditErr))
				}
				if _, delErr := sqlite.Conn(txCtx, s.db).ExecContext(
					txCtx,
					`DELETE FROM matrix_outbound_sessions WHERE instance = ?`,
					s.instance,
				); delErr != nil {
					return fault.Wrap(ErrorCodeStorageFailed, "invalidate outbound sessions on key change", sqlite.Classify(delErr))
				}
			}
			keyChanged = true
			return nil
		}
		out = existing
		return nil
	})
	if err != nil {
		return DeviceRecord{}, err
	}
	if keyChanged {
		return DeviceRecord{}, fault.New(ErrorCodeDeviceKeyChanged, "observed device presented a different cryptographic key")
	}
	return out, nil
}

func (s *Store) GetDevice(ctx context.Context, userID, deviceID string) (DeviceRecord, bool, error) {
	var rec DeviceRecord
	err := sqlite.Conn(ctx, s.db).QueryRowContext(
		ctx,
		`SELECT user_id, device_id, curve25519_key, ed25519_key, trust_state, verified_by, verification_method, updated_at
		 FROM matrix_device_trust WHERE instance = ? AND user_id = ? AND device_id = ?`,
		s.instance, userID, deviceID,
	).Scan(&rec.UserID, &rec.DeviceID, &rec.Curve25519Key, &rec.Ed25519Key, &rec.TrustState, &rec.VerifiedBy, &rec.VerificationMethod, &rec.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return DeviceRecord{}, false, nil
	}
	if err != nil {
		return DeviceRecord{}, false, fault.Wrap(ErrorCodeStorageFailed, "load device trust", sqlite.Classify(err))
	}
	return rec, true, nil
}

func (s *Store) ListVerifiedDevices(ctx context.Context, userID string) ([]DeviceRecord, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(
		ctx,
		`SELECT user_id, device_id, curve25519_key, ed25519_key, trust_state, verified_by, verification_method, updated_at
		 FROM matrix_device_trust WHERE instance = ? AND user_id = ? AND trust_state = ? ORDER BY device_id`,
		s.instance, userID, string(TrustVerified),
	)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeStorageFailed, "list verified devices", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	var out []DeviceRecord
	for rows.Next() {
		var rec DeviceRecord
		if err := rows.Scan(&rec.UserID, &rec.DeviceID, &rec.Curve25519Key, &rec.Ed25519Key, &rec.TrustState, &rec.VerifiedBy, &rec.VerificationMethod, &rec.UpdatedAt); err != nil {
			return nil, fault.Wrap(ErrorCodeStorageFailed, "scan verified device", sqlite.Classify(err))
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fault.Wrap(ErrorCodeStorageFailed, "iterate verified devices", sqlite.Classify(err))
	}
	return out, nil
}

func (s *Store) SetDeviceTrust(ctx context.Context, userID, deviceID string, newState TrustState, method, reason, actor string, at time.Time) error {
	if userID == "" || deviceID == "" || actor == "" || reason == "" {
		return fault.New(ErrorCodeInvalidArgument, "device trust update requires user, device, reason, and actor")
	}
	if newState != TrustUnverified && newState != TrustVerified && newState != TrustBlacklisted {
		return fault.New(ErrorCodeInvalidArgument, "unsupported device trust state")
	}
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		existing, found, err := s.GetDevice(txCtx, userID, deviceID)
		if err != nil {
			return err
		}
		if !found {
			return fault.New(ErrorCodeUnverifiedDevice, "device is not registered")
		}
		nowStr := at.UTC().Format(time.RFC3339Nano)
		verifiedBy := ""
		if newState == TrustVerified {
			verifiedBy = actor
		}
		if _, err := sqlite.Conn(txCtx, s.db).ExecContext(
			txCtx,
			`UPDATE matrix_device_trust SET trust_state = ?, verified_by = ?, verification_method = ?, updated_at = ?
			 WHERE instance = ? AND user_id = ? AND device_id = ?`,
			string(newState), verifiedBy, method, nowStr, s.instance, userID, deviceID,
		); err != nil {
			return fault.Wrap(ErrorCodeStorageFailed, "update device trust", sqlite.Classify(err))
		}
		if _, err := sqlite.Conn(txCtx, s.db).ExecContext(
			txCtx,
			`INSERT INTO matrix_trust_audit (instance, user_id, device_id, previous_state, new_state, reason, actor, recorded_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			s.instance, userID, deviceID, string(existing.TrustState), string(newState), reason, actor, nowStr,
		); err != nil {
			return fault.Wrap(ErrorCodeStorageFailed, "record trust audit entry", sqlite.Classify(err))
		}
		return nil
	})
}

func (s *Store) ListTrustAudit(ctx context.Context) ([]TrustAuditEntry, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(
		ctx,
		`SELECT id, user_id, device_id, previous_state, new_state, reason, actor, recorded_at
		 FROM matrix_trust_audit WHERE instance = ? ORDER BY id ASC`,
		s.instance,
	)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeStorageFailed, "list trust audit", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	var out []TrustAuditEntry
	for rows.Next() {
		var entry TrustAuditEntry
		if err := rows.Scan(&entry.ID, &entry.UserID, &entry.DeviceID, &entry.PreviousState, &entry.NewState, &entry.Reason, &entry.Actor, &entry.RecordedAt); err != nil {
			return nil, fault.Wrap(ErrorCodeStorageFailed, "scan trust audit", sqlite.Classify(err))
		}
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fault.Wrap(ErrorCodeStorageFailed, "iterate trust audit", sqlite.Classify(err))
	}
	return out, nil
}

type StoredInboundSession struct {
	RoomID         string
	SessionID      string
	SenderKey      string
	SenderDeviceID string
	SessionData    []byte
	MaxSeenIndex   int64
	SeenIndices    []int
}

func (s *Store) SaveInboundSession(ctx context.Context, sess *StoredInboundSession, at time.Time) error {
	if sess == nil || sess.RoomID == "" || sess.SessionID == "" {
		return fault.New(ErrorCodeInvalidArgument, "inbound session requires room and session id")
	}
	sealed, err := s.seal("matrix_inbound_sessions:"+s.instance+":"+sess.RoomID+":"+sess.SessionID, sess.SessionData)
	if err != nil {
		return err
	}
	seen := slices.Clone(sess.SeenIndices)
	if seen == nil {
		seen = []int{}
	}
	slices.Sort(seen)
	seen = slices.Compact(seen)
	if len(seen) > maxReplayWindowSize {
		seen = seen[len(seen)-maxReplayWindowSize:]
	}
	seenJSON, err := json.Marshal(seen)
	if err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "marshal replay window", err)
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(
		ctx,
		`INSERT INTO matrix_inbound_sessions (instance, room_id, session_id, sender_key, sender_device_id, sealed_session, max_seen_index, seen_indices, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(instance, room_id, session_id) DO UPDATE SET
		   sender_key = excluded.sender_key,
		   sender_device_id = excluded.sender_device_id,
		   sealed_session = excluded.sealed_session,
		   max_seen_index = excluded.max_seen_index,
		   seen_indices = excluded.seen_indices,
		   updated_at = excluded.updated_at`,
		s.instance, sess.RoomID, sess.SessionID, sess.SenderKey, sess.SenderDeviceID, sealed, sess.MaxSeenIndex, string(seenJSON), at.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "save inbound megolm session", sqlite.Classify(err))
	}
	return nil
}

func (s *Store) LoadInboundSession(ctx context.Context, roomID, sessionID string) (*StoredInboundSession, bool, error) {
	if s.IsLocked() {
		return nil, false, fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	var sess StoredInboundSession
	var sealed []byte
	var seenJSON string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(
		ctx,
		`SELECT room_id, session_id, sender_key, sender_device_id, sealed_session, max_seen_index, seen_indices
		 FROM matrix_inbound_sessions WHERE instance = ? AND room_id = ? AND session_id = ?`,
		s.instance, roomID, sessionID,
	).Scan(&sess.RoomID, &sess.SessionID, &sess.SenderKey, &sess.SenderDeviceID, &sealed, &sess.MaxSeenIndex, &seenJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fault.Wrap(ErrorCodeStorageFailed, "load inbound megolm session", sqlite.Classify(err))
	}
	plain, err := s.unseal("matrix_inbound_sessions:"+s.instance+":"+roomID+":"+sessionID, sealed)
	if err != nil {
		return nil, false, err
	}
	if err := json.Unmarshal([]byte(seenJSON), &sess.SeenIndices); err != nil {
		return nil, false, fault.Wrap(ErrorCodeStorageFailed, "decode replay window", err)
	}
	sess.SessionData = plain
	return &sess, true, nil
}

type StoredOutboundSession struct {
	RoomID       string
	SessionID    string
	SessionData  []byte
	MessageIndex int64
	CreatedAt    time.Time
	RotatedAt    time.Time
}

func (s *Store) SaveOutboundSession(ctx context.Context, sess *StoredOutboundSession) error {
	if sess == nil || sess.RoomID == "" || sess.SessionID == "" {
		return fault.New(ErrorCodeInvalidArgument, "outbound session requires room and session id")
	}
	sealed, err := s.seal("matrix_outbound_sessions:"+s.instance+":"+sess.RoomID, sess.SessionData)
	if err != nil {
		return err
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(
		ctx,
		`INSERT INTO matrix_outbound_sessions (instance, room_id, session_id, sealed_session, message_index, created_at, rotated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(instance, room_id) DO UPDATE SET
		   session_id = excluded.session_id,
		   sealed_session = excluded.sealed_session,
		   message_index = excluded.message_index,
		   created_at = excluded.created_at,
		   rotated_at = excluded.rotated_at`,
		s.instance, sess.RoomID, sess.SessionID, sealed, sess.MessageIndex,
		sess.CreatedAt.UTC().Format(time.RFC3339Nano), sess.RotatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "save outbound megolm session", sqlite.Classify(err))
	}
	return nil
}

func (s *Store) LoadOutboundSession(ctx context.Context, roomID string) (*StoredOutboundSession, bool, error) {
	if s.IsLocked() {
		return nil, false, fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	var sess StoredOutboundSession
	var sealed []byte
	var createdStr, rotatedStr string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(
		ctx,
		`SELECT room_id, session_id, sealed_session, message_index, created_at, rotated_at
		 FROM matrix_outbound_sessions WHERE instance = ? AND room_id = ?`,
		s.instance, roomID,
	).Scan(&sess.RoomID, &sess.SessionID, &sealed, &sess.MessageIndex, &createdStr, &rotatedStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fault.Wrap(ErrorCodeStorageFailed, "load outbound megolm session", sqlite.Classify(err))
	}
	plain, err := s.unseal("matrix_outbound_sessions:"+s.instance+":"+roomID, sealed)
	if err != nil {
		return nil, false, err
	}
	createdAt, err := time.Parse(time.RFC3339Nano, createdStr)
	if err != nil {
		return nil, false, fault.Wrap(ErrorCodeStorageFailed, "parse outbound session created timestamp", err)
	}
	rotatedAt, err := time.Parse(time.RFC3339Nano, rotatedStr)
	if err != nil {
		return nil, false, fault.Wrap(ErrorCodeStorageFailed, "parse outbound session rotated timestamp", err)
	}
	sess.SessionData = plain
	sess.CreatedAt = createdAt
	sess.RotatedAt = rotatedAt
	return &sess, true, nil
}

func (s *Store) DeleteOutboundSessions(ctx context.Context) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(
		ctx,
		`DELETE FROM matrix_outbound_sessions WHERE instance = ?`,
		s.instance,
	)
	if err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "invalidate outbound megolm sessions", sqlite.Classify(err))
	}
	return nil
}

func (s *Store) SaveOlmSession(ctx context.Context, peerCurve25519, sessionID string, sessionData []byte, at time.Time) error {
	if peerCurve25519 == "" || sessionID == "" {
		return fault.New(ErrorCodeInvalidArgument, "olm session requires peer key and session id")
	}
	sealed, err := s.seal("matrix_olm_sessions:"+s.instance+":"+peerCurve25519+":"+sessionID, sessionData)
	if err != nil {
		return err
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(
		ctx,
		`INSERT INTO matrix_olm_sessions (instance, peer_curve25519, session_id, sealed_session, updated_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(instance, peer_curve25519, session_id) DO UPDATE SET
		   sealed_session = excluded.sealed_session,
		   updated_at = excluded.updated_at`,
		s.instance, peerCurve25519, sessionID, sealed, at.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "save olm session", sqlite.Classify(err))
	}
	return nil
}

func (s *Store) LoadOlmSession(ctx context.Context, peerCurve25519, sessionID string) (sessionData []byte, found bool, err error) {
	if s.IsLocked() {
		return nil, false, fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	var sealed []byte
	err = sqlite.Conn(ctx, s.db).QueryRowContext(
		ctx,
		`SELECT sealed_session FROM matrix_olm_sessions WHERE instance = ? AND peer_curve25519 = ? AND session_id = ?`,
		s.instance, peerCurve25519, sessionID,
	).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fault.Wrap(ErrorCodeStorageFailed, "load olm session", sqlite.Classify(err))
	}
	plain, err := s.unseal("matrix_olm_sessions:"+s.instance+":"+peerCurve25519+":"+sessionID, sealed)
	if err != nil {
		return nil, false, err
	}
	return plain, true, nil
}

func (s *Store) LookupMedia(ctx context.Context, mxcURI, sha256Hex string) (MediaDedupeRecord, bool, error) {
	var rec MediaDedupeRecord
	err := sqlite.Conn(ctx, s.db).QueryRowContext(
		ctx,
		`SELECT mxc_uri, sha256_hex, artifact_ref_id, size_bytes, mime_type, recorded_at
		 FROM matrix_media_dedupe WHERE instance = ? AND mxc_uri = ? AND sha256_hex = ?`,
		s.instance, mxcURI, sha256Hex,
	).Scan(&rec.MXCURI, &rec.SHA256Hex, &rec.ArtifactRefID, &rec.SizeBytes, &rec.MIMEType, &rec.RecordedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return MediaDedupeRecord{}, false, nil
	}
	if err != nil {
		return MediaDedupeRecord{}, false, fault.Wrap(ErrorCodeStorageFailed, "lookup matrix media dedupe", sqlite.Classify(err))
	}
	return rec, true, nil
}

func (s *Store) RecordMedia(ctx context.Context, rec *MediaDedupeRecord) error {
	if rec == nil || rec.MXCURI == "" || rec.SHA256Hex == "" || rec.ArtifactRefID == "" {
		return fault.New(ErrorCodeInvalidArgument, "media dedupe record is incomplete")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(
		ctx,
		`INSERT INTO matrix_media_dedupe (instance, mxc_uri, sha256_hex, artifact_ref_id, size_bytes, mime_type, recorded_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(instance, mxc_uri, sha256_hex) DO NOTHING`,
		s.instance, rec.MXCURI, rec.SHA256Hex, rec.ArtifactRefID, rec.SizeBytes, rec.MIMEType, rec.RecordedAt,
	)
	if err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "record matrix media dedupe", sqlite.Classify(err))
	}
	return nil
}

func (s *Store) ExportEncryptedBackup(ctx context.Context, backupKey []byte) ([]byte, error) {
	if s.IsLocked() {
		return nil, fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	if len(backupKey) < 16 {
		return nil, fault.New(ErrorCodeInvalidArgument, "backup key must be at least 16 bytes")
	}
	payload := backupPayload{
		Version:  storeBackupVersion,
		Instance: s.instance,
	}
	if acct, found, err := s.LoadAccountState(ctx); err != nil {
		return nil, err
	} else if found {
		payload.Account = acct
	}
	if err := s.collectBackupDevices(ctx, &payload); err != nil {
		return nil, err
	}
	if err := s.collectBackupInbound(ctx, &payload); err != nil {
		return nil, err
	}
	if err := s.collectBackupOutbound(ctx, &payload); err != nil {
		return nil, err
	}
	if err := s.collectBackupOlm(ctx, &payload); err != nil {
		return nil, err
	}
	plain, err := json.Marshal(payload)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeBackupInvalid, "encode backup payload", err)
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, fault.Wrap(ErrorCodeBackupInvalid, "generate backup salt", err)
	}
	derived, err := deriveBackupKey(backupKey, salt, s.instance)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeBackupInvalid, "derive backup key", err)
	}
	aad := fmt.Sprintf("aura-matrix-backup-v%d:%s", storeBackupVersion, s.instance)
	ciphertext, err := sealWithKey(derived, []byte(aad), plain)
	clear(derived)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeBackupInvalid, "encrypt backup payload", err)
	}
	env := backupEnvelope{
		Version:    storeBackupVersion,
		Instance:   s.instance,
		Salt:       salt,
		Ciphertext: ciphertext,
	}
	encoded, err := json.Marshal(env)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeBackupInvalid, "encode backup envelope", err)
	}
	return encoded, nil
}

func (s *Store) ImportEncryptedBackup(ctx context.Context, backupKey, blob []byte, at time.Time) error {
	if s.IsLocked() {
		return fault.New(ErrorCodeStoreLocked, "matrix crypto store is locked")
	}
	if len(backupKey) < 16 || len(blob) == 0 {
		return fault.New(ErrorCodeInvalidArgument, "backup key and encrypted backup blob are required")
	}
	var env backupEnvelope
	if err := json.Unmarshal(blob, &env); err != nil {
		return fault.Wrap(ErrorCodeBackupInvalid, "decode backup envelope", err)
	}
	if env.Version != storeBackupVersion || env.Instance != s.instance || len(env.Salt) != 16 || len(env.Ciphertext) == 0 {
		return fault.New(ErrorCodeBackupInvalid, "backup envelope version, instance, or salt is invalid")
	}
	derived, err := deriveBackupKey(backupKey, env.Salt, s.instance)
	if err != nil {
		return fault.Wrap(ErrorCodeBackupInvalid, "derive backup key", err)
	}
	aad := fmt.Sprintf("aura-matrix-backup-v%d:%s", storeBackupVersion, s.instance)
	plain, err := unsealWithKey(derived, []byte(aad), env.Ciphertext)
	clear(derived)
	if err != nil {
		return fault.Wrap(ErrorCodeBackupInvalid, "decrypt backup payload failed", err)
	}
	var payload backupPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return fault.Wrap(ErrorCodeBackupInvalid, "decode backup payload", err)
	}
	if payload.Version != storeBackupVersion || payload.Instance != s.instance {
		return fault.New(ErrorCodeBackupInvalid, "backup payload version or instance mismatch")
	}
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		if payload.Account != nil {
			if err := s.SaveAccountState(txCtx, payload.Account, at); err != nil {
				return err
			}
		}
		for i := range payload.Devices {
			dev := &payload.Devices[i]
			if _, err := sqlite.Conn(txCtx, s.db).ExecContext(
				txCtx,
				`INSERT INTO matrix_device_trust (instance, user_id, device_id, curve25519_key, ed25519_key, trust_state, verified_by, verification_method, updated_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
				 ON CONFLICT(instance, user_id, device_id) DO UPDATE SET
				   curve25519_key = excluded.curve25519_key,
				   ed25519_key = excluded.ed25519_key,
				   trust_state = excluded.trust_state,
				   verified_by = excluded.verified_by,
				   verification_method = excluded.verification_method,
				   updated_at = excluded.updated_at`,
				s.instance, dev.UserID, dev.DeviceID, dev.Curve25519Key, dev.Ed25519Key, string(dev.TrustState), dev.VerifiedBy, dev.VerificationMethod, dev.UpdatedAt,
			); err != nil {
				return fault.Wrap(ErrorCodeStorageFailed, "restore device trust", sqlite.Classify(err))
			}
		}
		for _, inRow := range payload.InboundSessions {
			if err := s.SaveInboundSession(txCtx, &StoredInboundSession{
				RoomID:         inRow.RoomID,
				SessionID:      inRow.SessionID,
				SenderKey:      inRow.SenderKey,
				SenderDeviceID: inRow.SenderDeviceID,
				SessionData:    inRow.SessionData,
				MaxSeenIndex:   inRow.MaxSeenIndex,
				SeenIndices:    slices.Clone(inRow.SeenIndices),
			}, at); err != nil {
				return err
			}
		}
		for _, outRow := range payload.OutboundSessions {
			createdAt, err := time.Parse(time.RFC3339Nano, outRow.CreatedAt)
			if err != nil {
				return fault.Wrap(ErrorCodeBackupInvalid, "invalid outbound session created_at", err)
			}
			rotatedAt, err := time.Parse(time.RFC3339Nano, outRow.RotatedAt)
			if err != nil {
				return fault.Wrap(ErrorCodeBackupInvalid, "invalid outbound session rotated_at", err)
			}
			if err := s.SaveOutboundSession(txCtx, &StoredOutboundSession{
				RoomID:       outRow.RoomID,
				SessionID:    outRow.SessionID,
				SessionData:  outRow.SessionData,
				MessageIndex: outRow.MessageIndex,
				CreatedAt:    createdAt,
				RotatedAt:    rotatedAt,
			}); err != nil {
				return err
			}
		}
		for _, olmRow := range payload.OlmSessions {
			if err := s.SaveOlmSession(txCtx, olmRow.PeerCurve25519, olmRow.SessionID, olmRow.SessionData, at); err != nil {
				return err
			}
		}
		return nil
	})
}

func deriveBackupKey(backupKey, salt []byte, instance string) ([]byte, error) {
	r := hkdf.New(sha256.New, backupKey, salt, []byte("aura-matrix-backup-key-v1:"+instance))
	out := make([]byte, storeKeyBytes)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) collectBackupDevices(ctx context.Context, payload *backupPayload) error {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(
		ctx,
		`SELECT user_id, device_id, curve25519_key, ed25519_key, trust_state, verified_by, verification_method, updated_at
		 FROM matrix_device_trust WHERE instance = ? ORDER BY user_id, device_id`,
		s.instance,
	)
	if err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "export device trust", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var dev DeviceRecord
		if err := rows.Scan(&dev.UserID, &dev.DeviceID, &dev.Curve25519Key, &dev.Ed25519Key, &dev.TrustState, &dev.VerifiedBy, &dev.VerificationMethod, &dev.UpdatedAt); err != nil {
			return fault.Wrap(ErrorCodeStorageFailed, "scan exported device", sqlite.Classify(err))
		}
		payload.Devices = append(payload.Devices, dev)
	}
	if err := rows.Err(); err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "iterate exported devices", sqlite.Classify(err))
	}
	return nil
}

func (s *Store) collectBackupInbound(ctx context.Context, payload *backupPayload) error {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(
		ctx,
		`SELECT room_id, session_id, sender_key, sender_device_id, sealed_session, max_seen_index, seen_indices
		 FROM matrix_inbound_sessions WHERE instance = ? ORDER BY room_id, session_id`,
		s.instance,
	)
	if err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "export inbound sessions", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var row backupInboundRow
		var sealed []byte
		var seenJSON string
		if err := rows.Scan(&row.RoomID, &row.SessionID, &row.SenderKey, &row.SenderDeviceID, &sealed, &row.MaxSeenIndex, &seenJSON); err != nil {
			return fault.Wrap(ErrorCodeStorageFailed, "scan exported inbound session", sqlite.Classify(err))
		}
		plain, err := s.unseal("matrix_inbound_sessions:"+s.instance+":"+row.RoomID+":"+row.SessionID, sealed)
		if err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(seenJSON), &row.SeenIndices); err != nil {
			return fault.Wrap(ErrorCodeStorageFailed, "decode exported replay window", err)
		}
		row.SessionData = plain
		payload.InboundSessions = append(payload.InboundSessions, row)
	}
	if err := rows.Err(); err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "iterate exported inbound sessions", sqlite.Classify(err))
	}
	return nil
}

func (s *Store) collectBackupOutbound(ctx context.Context, payload *backupPayload) error {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(
		ctx,
		`SELECT room_id, session_id, sealed_session, message_index, created_at, rotated_at
		 FROM matrix_outbound_sessions WHERE instance = ? ORDER BY room_id`,
		s.instance,
	)
	if err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "export outbound sessions", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var row backupOutboundRow
		var sealed []byte
		if err := rows.Scan(&row.RoomID, &row.SessionID, &sealed, &row.MessageIndex, &row.CreatedAt, &row.RotatedAt); err != nil {
			return fault.Wrap(ErrorCodeStorageFailed, "scan exported outbound session", sqlite.Classify(err))
		}
		plain, err := s.unseal("matrix_outbound_sessions:"+s.instance+":"+row.RoomID, sealed)
		if err != nil {
			return err
		}
		row.SessionData = plain
		payload.OutboundSessions = append(payload.OutboundSessions, row)
	}
	if err := rows.Err(); err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "iterate exported outbound sessions", sqlite.Classify(err))
	}
	return nil
}

func (s *Store) collectBackupOlm(ctx context.Context, payload *backupPayload) error {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(
		ctx,
		`SELECT peer_curve25519, session_id, sealed_session
		 FROM matrix_olm_sessions WHERE instance = ? ORDER BY peer_curve25519, session_id`,
		s.instance,
	)
	if err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "export olm sessions", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var row backupOlmRow
		var sealed []byte
		if err := rows.Scan(&row.PeerCurve25519, &row.SessionID, &sealed); err != nil {
			return fault.Wrap(ErrorCodeStorageFailed, "scan exported olm session", sqlite.Classify(err))
		}
		plain, err := s.unseal("matrix_olm_sessions:"+s.instance+":"+row.PeerCurve25519+":"+row.SessionID, sealed)
		if err != nil {
			return err
		}
		row.SessionData = plain
		payload.OlmSessions = append(payload.OlmSessions, row)
	}
	if err := rows.Err(); err != nil {
		return fault.Wrap(ErrorCodeStorageFailed, "iterate exported olm sessions", sqlite.Classify(err))
	}
	return nil
}
