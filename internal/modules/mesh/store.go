package mesh

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	PeerStatusPending = "pending"
	PeerStatusActive  = "active"
	PeerStatusRevoked = "revoked"
)

type Peer struct {
	NodeID       string `json:"node_id"`
	OwnerID      string `json:"owner_id"`
	Name         string `json:"name"`
	Role         string `json:"role"`
	SigAlg       string `json:"sig_alg"`
	PubKeySigB64 string `json:"pubkey_sig_b64"`
	KEMAlg       string `json:"kem_alg"`
	PubKeyKEMB64 string `json:"pubkey_kem_b64"`
	Endpoint     string `json:"endpoint"`
	Status       string `json:"status"`
	LastSyncAt   string `json:"last_sync_at"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

type KeyEpoch struct {
	Epoch           int64  `json:"epoch"`
	OwnerID         string `json:"owner_id"`
	CryptoSuite     string `json:"crypto_suite"`
	WrappedKeysJSON string `json:"wrapped_keys_json"`
	RotatedByNodeID string `json:"rotated_by_node_id"`
	OwnerSigAlg     string `json:"owner_sig_alg"`
	OwnerSigB64     string `json:"owner_sig_b64"`
	CreatedAt       string `json:"created_at"`
}

type CausalEntry struct {
	EntryID        string   `json:"entry_id"`
	OwnerID        string   `json:"owner_id"`
	OriginNodeID   string   `json:"origin_node_id"`
	SenderSeq      int64    `json:"sender_seq"`
	KeyEpoch       int64    `json:"key_epoch"`
	HLCTS          string   `json:"hlc_ts"`
	StreamKind     string   `json:"stream_kind"`
	PayloadEnc     []byte   `json:"payload_enc,omitempty"`
	PayloadBlobRef string   `json:"payload_blob_ref,omitempty"`
	PayloadSHA256  string   `json:"payload_sha256"`
	ParentIDs      []string `json:"parent_ids"`
	SigAlg         string   `json:"sig_alg"`
	SignatureB64   string   `json:"signature_b64"`
	AppliedAt      string   `json:"applied_at"`
}

type PendingCausal struct {
	EntryID        string   `json:"entry_id"`
	OwnerID        string   `json:"owner_id"`
	OriginNodeID   string   `json:"origin_node_id"`
	SenderSeq      int64    `json:"sender_seq"`
	KeyEpoch       int64    `json:"key_epoch"`
	HLCTS          string   `json:"hlc_ts"`
	MissingParents []string `json:"missing_parents"`
	EnvelopeBlob   []byte   `json:"envelope_blob"`
	ReceivedAt     string   `json:"received_at"`
}

type SyncCursor struct {
	PeerNodeID    string `json:"peer_node_id"`
	LastAckedHLC  string `json:"last_acked_hlc"`
	LastSenderSeq int64  `json:"last_sender_seq"`
	LastRelaySeq  int64  `json:"last_relay_seq"`
	UpdatedAt     string `json:"updated_at"`
}

type LeaderSignature struct {
	NodeID       string `json:"node_id"`
	SigAlg       string `json:"sig_alg"`
	SignatureB64 string `json:"signature_b64"`
}

type LeaderLease struct {
	OwnerID          string            `json:"owner_id"`
	LeaderNodeID     string            `json:"leader_node_id"`
	FencingEpoch     int64             `json:"fencing_epoch"`
	LeaseExpiresAt   string            `json:"lease_expires_at"`
	QuorumSignatures []LeaderSignature `json:"quorum_signatures"`
	UpdatedAt        string            `json:"updated_at"`
}

type SQLiteStore struct {
	db  *sql.DB
	now func() time.Time
}

func NewSQLiteStore(db *sql.DB, now func() time.Time) (*SQLiteStore, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "mesh sqlite store requires a database")
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &SQLiteStore{db: db, now: now}, nil
}

func classifyDBErr(op string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("mesh: %s: %w", op, sqlite.Classify(err))
}

func (s *SQLiteStore) RunInTx(ctx context.Context, fn func(context.Context) error) error {
	return sqlite.RunInTx(ctx, s.db, fn)
}

func (s *SQLiteStore) UpsertPeer(ctx context.Context, p *Peer) error {
	if p == nil {
		return errorf(ErrorCodeInvalidArgument, "peer must not be nil")
	}
	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	if p.CreatedAt == "" {
		p.CreatedAt = nowStr
	}
	p.UpdatedAt = nowStr
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
INSERT INTO mesh_peer (
    node_id, owner_id, name, role, sig_alg, pubkey_sig_b64, kem_alg, pubkey_kem_b64,
    endpoint, status, last_sync_at, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(node_id) DO UPDATE SET
    owner_id = excluded.owner_id,
    name = excluded.name,
    role = excluded.role,
    sig_alg = excluded.sig_alg,
    pubkey_sig_b64 = excluded.pubkey_sig_b64,
    kem_alg = excluded.kem_alg,
    pubkey_kem_b64 = excluded.pubkey_kem_b64,
    endpoint = excluded.endpoint,
    status = excluded.status,
    last_sync_at = CASE WHEN excluded.last_sync_at <> '' THEN excluded.last_sync_at ELSE mesh_peer.last_sync_at END,
    updated_at = excluded.updated_at`,
		p.NodeID, p.OwnerID, p.Name, p.Role, p.SigAlg, p.PubKeySigB64, p.KEMAlg, p.PubKeyKEMB64,
		p.Endpoint, p.Status, p.LastSyncAt, p.CreatedAt, p.UpdatedAt,
	)
	if err != nil {
		return classifyDBErr("upsert peer "+p.NodeID, err)
	}
	return nil
}

func (s *SQLiteStore) GetPeer(ctx context.Context, ownerID, nodeID string) (*Peer, error) {
	var p Peer
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
SELECT node_id, owner_id, name, role, sig_alg, pubkey_sig_b64, kem_alg, pubkey_kem_b64,
       endpoint, status, last_sync_at, created_at, updated_at
FROM mesh_peer
WHERE owner_id = ? AND node_id = ?`, ownerID, nodeID).Scan(
		&p.NodeID, &p.OwnerID, &p.Name, &p.Role, &p.SigAlg, &p.PubKeySigB64, &p.KEMAlg, &p.PubKeyKEMB64,
		&p.Endpoint, &p.Status, &p.LastSyncAt, &p.CreatedAt, &p.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errorf(ErrorCodeNotFound, "mesh peer %q not found", nodeID)
	}
	if err != nil {
		return nil, classifyDBErr("get peer "+nodeID, err)
	}
	return &p, nil
}

func (s *SQLiteStore) ListPeers(ctx context.Context, ownerID string) ([]Peer, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
SELECT node_id, owner_id, name, role, sig_alg, pubkey_sig_b64, kem_alg, pubkey_kem_b64,
       endpoint, status, last_sync_at, created_at, updated_at
FROM mesh_peer
WHERE owner_id = ?
ORDER BY created_at ASC, node_id ASC`, ownerID)
	if err != nil {
		return nil, classifyDBErr("list peers", err)
	}
	defer func() { _ = rows.Close() }()
	var peers []Peer
	for rows.Next() {
		var p Peer
		if err := rows.Scan(
			&p.NodeID, &p.OwnerID, &p.Name, &p.Role, &p.SigAlg, &p.PubKeySigB64, &p.KEMAlg, &p.PubKeyKEMB64,
			&p.Endpoint, &p.Status, &p.LastSyncAt, &p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, classifyDBErr("scan peer", err)
		}
		peers = append(peers, p)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("list peers", err)
	}
	return peers, nil
}

func (s *SQLiteStore) ListActivePeers(ctx context.Context, ownerID string) ([]Peer, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
SELECT node_id, owner_id, name, role, sig_alg, pubkey_sig_b64, kem_alg, pubkey_kem_b64,
       endpoint, status, last_sync_at, created_at, updated_at
FROM mesh_peer
WHERE owner_id = ? AND status = 'active'
ORDER BY created_at ASC, node_id ASC`, ownerID)
	if err != nil {
		return nil, classifyDBErr("list active peers", err)
	}
	defer func() { _ = rows.Close() }()
	var peers []Peer
	for rows.Next() {
		var p Peer
		if err := rows.Scan(
			&p.NodeID, &p.OwnerID, &p.Name, &p.Role, &p.SigAlg, &p.PubKeySigB64, &p.KEMAlg, &p.PubKeyKEMB64,
			&p.Endpoint, &p.Status, &p.LastSyncAt, &p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, classifyDBErr("scan active peer", err)
		}
		peers = append(peers, p)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("list active peers", err)
	}
	return peers, nil
}

func (s *SQLiteStore) ListAllActivePeerEndpoints(ctx context.Context) ([]string, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
SELECT DISTINCT endpoint
FROM mesh_peer
WHERE status = 'active' AND endpoint != ''
ORDER BY endpoint ASC`)
	if err != nil {
		return nil, classifyDBErr("list active peer endpoints", err)
	}
	defer func() { _ = rows.Close() }()
	var endpoints []string
	for rows.Next() {
		var ep string
		if err := rows.Scan(&ep); err != nil {
			return nil, classifyDBErr("scan active peer endpoint", err)
		}
		endpoints = append(endpoints, ep)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("list active peer endpoints", err)
	}
	return endpoints, nil
}

func (s *SQLiteStore) UpdatePeerStatus(ctx context.Context, ownerID, nodeID, status string) error {
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
UPDATE mesh_peer SET status = ?, updated_at = ?
WHERE owner_id = ? AND node_id = ?`, status, s.now().UTC().Format(time.RFC3339Nano), ownerID, nodeID)
	if err != nil {
		return classifyDBErr("update peer status", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return classifyDBErr("peer status rows affected", err)
	}
	if affected == 0 {
		return errorf(ErrorCodeNotFound, "mesh peer %q not found", nodeID)
	}
	return nil
}

func (s *SQLiteStore) UpdatePeerLastSync(ctx context.Context, ownerID, nodeID, ts string) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
UPDATE mesh_peer SET last_sync_at = ?, updated_at = ? WHERE owner_id = ? AND node_id = ?`,
		ts, s.now().UTC().Format(time.RFC3339Nano), ownerID, nodeID)
	return classifyDBErr("update peer last sync", err)
}

func (s *SQLiteStore) InsertKeyEpoch(ctx context.Context, ke *KeyEpoch) error {
	if ke == nil {
		return errorf(ErrorCodeInvalidArgument, "key epoch must not be nil")
	}
	if ke.CreatedAt == "" {
		ke.CreatedAt = s.now().UTC().Format(time.RFC3339Nano)
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
INSERT INTO mesh_key_epoch (
    epoch, owner_id, crypto_suite, wrapped_keys_json, rotated_by_node_id,
    owner_sig_alg, owner_sig_b64, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		ke.Epoch, ke.OwnerID, ke.CryptoSuite, ke.WrappedKeysJSON, ke.RotatedByNodeID,
		ke.OwnerSigAlg, ke.OwnerSigB64, ke.CreatedAt,
	)
	if err != nil {
		return classifyDBErr(fmt.Sprintf("insert key epoch %d", ke.Epoch), err)
	}
	return nil
}

func (s *SQLiteStore) GetKeyEpoch(ctx context.Context, ownerID string, epoch int64) (*KeyEpoch, error) {
	var ke KeyEpoch
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
SELECT epoch, owner_id, crypto_suite, wrapped_keys_json, rotated_by_node_id,
       owner_sig_alg, owner_sig_b64, created_at
FROM mesh_key_epoch
WHERE owner_id = ? AND epoch = ?`, ownerID, epoch).Scan(
		&ke.Epoch, &ke.OwnerID, &ke.CryptoSuite, &ke.WrappedKeysJSON, &ke.RotatedByNodeID,
		&ke.OwnerSigAlg, &ke.OwnerSigB64, &ke.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errorf(ErrorCodeNotFound, "mesh key epoch %d not found", epoch)
	}
	if err != nil {
		return nil, classifyDBErr(fmt.Sprintf("get key epoch %d", epoch), err)
	}
	return &ke, nil
}

func (s *SQLiteStore) LatestKeyEpoch(ctx context.Context, ownerID string) (*KeyEpoch, error) {
	var ke KeyEpoch
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
SELECT epoch, owner_id, crypto_suite, wrapped_keys_json, rotated_by_node_id,
       owner_sig_alg, owner_sig_b64, created_at
FROM mesh_key_epoch
WHERE owner_id = ?
ORDER BY epoch DESC
LIMIT 1`, ownerID).Scan(
		&ke.Epoch, &ke.OwnerID, &ke.CryptoSuite, &ke.WrappedKeysJSON, &ke.RotatedByNodeID,
		&ke.OwnerSigAlg, &ke.OwnerSigB64, &ke.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errorf(ErrorCodeNotFound, "no key epoch found for owner %q", ownerID)
	}
	if err != nil {
		return nil, classifyDBErr("latest key epoch", err)
	}
	return &ke, nil
}

func (s *SQLiteStore) InsertCausalEntry(ctx context.Context, entry *CausalEntry) error {
	if entry == nil {
		return errorf(ErrorCodeInvalidArgument, "causal entry must not be nil")
	}
	parents := entry.ParentIDs
	if parents == nil {
		parents = []string{}
	}
	parentsJSON, err := json.Marshal(parents)
	if err != nil {
		return err
	}
	if entry.AppliedAt == "" {
		entry.AppliedAt = s.now().UTC().Format(time.RFC3339Nano)
	}
	var payloadEncArg any
	if len(entry.PayloadEnc) > 0 {
		payloadEncArg = entry.PayloadEnc
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
INSERT INTO mesh_causal_log (
    entry_id, owner_id, origin_node_id, sender_seq, key_epoch, hlc_ts, stream_kind,
    payload_enc, payload_blob_ref, payload_sha256, parent_ids_json, sig_alg, signature_b64, applied_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.EntryID, entry.OwnerID, entry.OriginNodeID, entry.SenderSeq, entry.KeyEpoch, entry.HLCTS, entry.StreamKind,
		payloadEncArg, entry.PayloadBlobRef, entry.PayloadSHA256, string(parentsJSON), entry.SigAlg, entry.SignatureB64, entry.AppliedAt,
	)
	if err != nil {
		classified := sqlite.Classify(err)
		if fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique) {
			return errorf(ErrorCodeReplayDetected, "duplicate causal entry or sender_seq for %s", entry.EntryID)
		}
		return fmt.Errorf("mesh: insert causal entry %s: %w", entry.EntryID, classified)
	}
	return nil
}

func (s *SQLiteStore) HasCausalEntry(ctx context.Context, ownerID, entryID string) (bool, error) {
	var exists int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT 1 FROM mesh_causal_log WHERE owner_id = ? AND entry_id = ?`, ownerID, entryID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, classifyDBErr("has causal entry", err)
	}
	return true, nil
}

func (s *SQLiteStore) HasSenderSeq(ctx context.Context, ownerID, originNodeID string, senderSeq int64) (bool, error) {
	var exists int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
SELECT 1 FROM mesh_causal_log WHERE owner_id = ? AND origin_node_id = ? AND sender_seq = ?`,
		ownerID, originNodeID, senderSeq).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, classifyDBErr("has sender seq", err)
	}
	return true, nil
}

func (s *SQLiteStore) GetCausalEntry(ctx context.Context, ownerID, entryID string) (*CausalEntry, error) {
	var e CausalEntry
	var parentsJSON string
	var payloadEnc []byte
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
SELECT entry_id, owner_id, origin_node_id, sender_seq, key_epoch, hlc_ts, stream_kind,
       payload_enc, payload_blob_ref, payload_sha256, parent_ids_json, sig_alg, signature_b64, applied_at
FROM mesh_causal_log
WHERE owner_id = ? AND entry_id = ?`, ownerID, entryID).Scan(
		&e.EntryID, &e.OwnerID, &e.OriginNodeID, &e.SenderSeq, &e.KeyEpoch, &e.HLCTS, &e.StreamKind,
		&payloadEnc, &e.PayloadBlobRef, &e.PayloadSHA256, &parentsJSON, &e.SigAlg, &e.SignatureB64, &e.AppliedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errorf(ErrorCodeNotFound, "causal entry %q not found", entryID)
	}
	if err != nil {
		return nil, classifyDBErr("get causal entry "+entryID, err)
	}
	e.PayloadEnc = payloadEnc
	if err := json.Unmarshal([]byte(parentsJSON), &e.ParentIDs); err != nil {
		return nil, fmt.Errorf("mesh: decode parent_ids_json: %w", err)
	}
	return &e, nil
}

func (s *SQLiteStore) ListCausalEntries(ctx context.Context, ownerID string) ([]CausalEntry, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
SELECT entry_id, owner_id, origin_node_id, sender_seq, key_epoch, hlc_ts, stream_kind,
       payload_enc, payload_blob_ref, payload_sha256, parent_ids_json, sig_alg, signature_b64, applied_at
FROM mesh_causal_log
WHERE owner_id = ?
ORDER BY hlc_ts ASC, entry_id ASC`, ownerID)
	if err != nil {
		return nil, classifyDBErr("list causal entries", err)
	}
	defer func() { _ = rows.Close() }()
	var entries []CausalEntry
	for rows.Next() {
		var e CausalEntry
		var parentsJSON string
		var payloadEnc []byte
		if err := rows.Scan(
			&e.EntryID, &e.OwnerID, &e.OriginNodeID, &e.SenderSeq, &e.KeyEpoch, &e.HLCTS, &e.StreamKind,
			&payloadEnc, &e.PayloadBlobRef, &e.PayloadSHA256, &parentsJSON, &e.SigAlg, &e.SignatureB64, &e.AppliedAt,
		); err != nil {
			return nil, classifyDBErr("scan causal entry", err)
		}
		e.PayloadEnc = payloadEnc
		if err := json.Unmarshal([]byte(parentsJSON), &e.ParentIDs); err != nil {
			return nil, fmt.Errorf("mesh: decode parent_ids_json: %w", err)
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("list causal entries", err)
	}
	return entries, nil
}

func (s *SQLiteStore) MaxSenderSeq(ctx context.Context, ownerID, originNodeID string) (int64, error) {
	var seq int64
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
SELECT COALESCE(MAX(sender_seq), 0) FROM mesh_causal_log WHERE owner_id = ? AND origin_node_id = ?`,
		ownerID, originNodeID).Scan(&seq)
	if err != nil {
		return 0, classifyDBErr("max sender seq", err)
	}
	return seq, nil
}

func (s *SQLiteStore) CountPendingCausal(ctx context.Context, ownerID string) (int, error) {
	var count int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT COUNT(*) FROM mesh_pending_causal WHERE owner_id = ?`, ownerID).Scan(&count)
	return count, classifyDBErr("count pending causal", err)
}

func (s *SQLiteStore) GetPendingCausal(ctx context.Context, ownerID, entryID string) (*PendingCausal, error) {
	var p PendingCausal
	var missingJSON string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
SELECT entry_id, owner_id, origin_node_id, sender_seq, key_epoch, hlc_ts,
       missing_parents_json, envelope_blob, received_at
FROM mesh_pending_causal
WHERE owner_id = ? AND entry_id = ?`, ownerID, entryID).Scan(
		&p.EntryID, &p.OwnerID, &p.OriginNodeID, &p.SenderSeq, &p.KeyEpoch, &p.HLCTS,
		&missingJSON, &p.EnvelopeBlob, &p.ReceivedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errorf(ErrorCodeNotFound, "pending causal entry %q not found", entryID)
	}
	if err != nil {
		return nil, classifyDBErr("get pending causal", err)
	}
	if err := json.Unmarshal([]byte(missingJSON), &p.MissingParents); err != nil {
		return nil, fmt.Errorf("mesh: decode missing_parents_json: %w", err)
	}
	return &p, nil
}

func (s *SQLiteStore) StagePendingCausal(ctx context.Context, p *PendingCausal, maxEntries int) error {
	if p == nil {
		return errorf(ErrorCodeInvalidArgument, "pending causal entry must not be nil")
	}
	count, err := s.CountPendingCausal(ctx, p.OwnerID)
	if err != nil {
		return err
	}
	var exists int
	err = sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT 1 FROM mesh_pending_causal WHERE owner_id = ? AND entry_id = ?`, p.OwnerID, p.EntryID).Scan(&exists)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return classifyDBErr("check pending causal exists", err)
	}
	if errors.Is(err, sql.ErrNoRows) && maxEntries > 0 && count >= maxEntries {
		return errorf(ErrorCodePendingBufferFull, "pending causal buffer reached max_pending_entries (%d)", maxEntries)
	}
	missingJSON, err := json.Marshal(p.MissingParents)
	if err != nil {
		return err
	}
	if p.ReceivedAt == "" {
		p.ReceivedAt = s.now().UTC().Format(time.RFC3339Nano)
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
INSERT INTO mesh_pending_causal (
    entry_id, owner_id, origin_node_id, sender_seq, key_epoch, hlc_ts,
    missing_parents_json, envelope_blob, received_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(entry_id) DO UPDATE SET
    missing_parents_json = excluded.missing_parents_json,
    envelope_blob = excluded.envelope_blob`,
		p.EntryID, p.OwnerID, p.OriginNodeID, p.SenderSeq, p.KeyEpoch, p.HLCTS,
		string(missingJSON), p.EnvelopeBlob, p.ReceivedAt,
	)
	if err != nil {
		return classifyDBErr("stage pending causal "+p.EntryID, err)
	}
	return nil
}

func (s *SQLiteStore) ListPendingCausal(ctx context.Context, ownerID string) ([]PendingCausal, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
SELECT entry_id, owner_id, origin_node_id, sender_seq, key_epoch, hlc_ts,
       missing_parents_json, envelope_blob, received_at
FROM mesh_pending_causal
WHERE owner_id = ?
ORDER BY hlc_ts ASC, entry_id ASC`, ownerID)
	if err != nil {
		return nil, classifyDBErr("list pending causal", err)
	}
	defer func() { _ = rows.Close() }()
	var out []PendingCausal
	for rows.Next() {
		var p PendingCausal
		var missingJSON string
		if err := rows.Scan(
			&p.EntryID, &p.OwnerID, &p.OriginNodeID, &p.SenderSeq, &p.KeyEpoch, &p.HLCTS,
			&missingJSON, &p.EnvelopeBlob, &p.ReceivedAt,
		); err != nil {
			return nil, classifyDBErr("scan pending causal", err)
		}
		if err := json.Unmarshal([]byte(missingJSON), &p.MissingParents); err != nil {
			return nil, fmt.Errorf("mesh: decode missing_parents_json: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("list pending causal", err)
	}
	return out, nil
}

func (s *SQLiteStore) DeletePendingCausal(ctx context.Context, entryID string) error {
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `DELETE FROM mesh_pending_causal WHERE entry_id = ?`, entryID)
	return classifyDBErr("delete pending causal", err)
}

func (s *SQLiteStore) GetSyncCursor(ctx context.Context, peerNodeID string) (*SyncCursor, error) {
	var c SyncCursor
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
SELECT peer_node_id, last_acked_hlc, last_sender_seq, last_relay_seq, updated_at
FROM mesh_sync_cursor
WHERE peer_node_id = ?`, peerNodeID).Scan(
		&c.PeerNodeID, &c.LastAckedHLC, &c.LastSenderSeq, &c.LastRelaySeq, &c.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return &SyncCursor{PeerNodeID: peerNodeID}, nil
	}
	if err != nil {
		return nil, classifyDBErr("get sync cursor", err)
	}
	return &c, nil
}

func (s *SQLiteStore) UpsertSyncCursor(ctx context.Context, c *SyncCursor) error {
	if c == nil {
		return errorf(ErrorCodeInvalidArgument, "sync cursor must not be nil")
	}
	c.UpdatedAt = s.now().UTC().Format(time.RFC3339Nano)
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
INSERT INTO mesh_sync_cursor (peer_node_id, last_acked_hlc, last_sender_seq, last_relay_seq, updated_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT(peer_node_id) DO UPDATE SET
    last_acked_hlc = CASE WHEN excluded.last_acked_hlc > mesh_sync_cursor.last_acked_hlc THEN excluded.last_acked_hlc ELSE mesh_sync_cursor.last_acked_hlc END,
    last_sender_seq = MAX(mesh_sync_cursor.last_sender_seq, excluded.last_sender_seq),
    last_relay_seq = MAX(mesh_sync_cursor.last_relay_seq, excluded.last_relay_seq),
    updated_at = excluded.updated_at`,
		c.PeerNodeID, c.LastAckedHLC, c.LastSenderSeq, c.LastRelaySeq, c.UpdatedAt,
	)
	if err != nil {
		return classifyDBErr("upsert sync cursor", err)
	}
	return nil
}

func (s *SQLiteStore) GetLeaderLease(ctx context.Context, ownerID string) (*LeaderLease, error) {
	var l LeaderLease
	var sigsJSON string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
SELECT owner_id, leader_node_id, fencing_epoch, lease_expires_at, quorum_signatures_json, updated_at
FROM mesh_leader_lease
WHERE owner_id = ?`, ownerID).Scan(
		&l.OwnerID, &l.LeaderNodeID, &l.FencingEpoch, &l.LeaseExpiresAt, &sigsJSON, &l.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errorf(ErrorCodeNotFound, "no leader lease found for owner %q", ownerID)
	}
	if err != nil {
		return nil, classifyDBErr("get leader lease", err)
	}
	if err := json.Unmarshal([]byte(sigsJSON), &l.QuorumSignatures); err != nil {
		return nil, fmt.Errorf("mesh: decode quorum_signatures_json: %w", err)
	}
	return &l, nil
}

// AcquireOrAdvanceLeaderLease enforces strictly monotonic fencing_epoch progression
// via SQL guard WHERE owner_id = ? AND fencing_epoch < ?.
func (s *SQLiteStore) AcquireOrAdvanceLeaderLease(ctx context.Context, lease *LeaderLease) error {
	if lease == nil || lease.FencingEpoch < 1 {
		return errorf(ErrorCodeInvalidArgument, "valid leader lease with fencing_epoch >= 1 is required")
	}
	sigs := lease.QuorumSignatures
	if sigs == nil {
		sigs = []LeaderSignature{}
	}
	sigsJSON, err := json.Marshal(sigs)
	if err != nil {
		return err
	}
	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	lease.UpdatedAt = nowStr

	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		res, err := conn.ExecContext(txCtx, `
UPDATE mesh_leader_lease
SET leader_node_id = ?, fencing_epoch = ?, lease_expires_at = ?, quorum_signatures_json = ?, updated_at = ?
WHERE owner_id = ? AND fencing_epoch < ?`,
			lease.LeaderNodeID, lease.FencingEpoch, lease.LeaseExpiresAt, string(sigsJSON), nowStr,
			lease.OwnerID, lease.FencingEpoch,
		)
		if err != nil {
			return classifyDBErr("advance leader lease", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return classifyDBErr("advance leader lease rows affected", err)
		}
		if affected > 0 {
			return nil
		}
		var existingEpoch int64
		err = conn.QueryRowContext(txCtx, `SELECT fencing_epoch FROM mesh_leader_lease WHERE owner_id = ?`, lease.OwnerID).Scan(&existingEpoch)
		if err == nil {
			return errorf(ErrorCodeStaleFencingEpoch, "cannot regress or replay fencing_epoch %d (current %d)", lease.FencingEpoch, existingEpoch)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return classifyDBErr("check existing leader lease", err)
		}
		_, err = conn.ExecContext(txCtx, `
INSERT INTO mesh_leader_lease (owner_id, leader_node_id, fencing_epoch, lease_expires_at, quorum_signatures_json, updated_at)
VALUES (?, ?, ?, ?, ?, ?)`,
			lease.OwnerID, lease.LeaderNodeID, lease.FencingEpoch, lease.LeaseExpiresAt, string(sigsJSON), nowStr,
		)
		if err != nil {
			return classifyDBErr("insert leader lease", err)
		}
		return nil
	})
}

func (s *SQLiteStore) RenewLeaderLease(ctx context.Context, lease *LeaderLease) error {
	if lease == nil || lease.FencingEpoch < 1 {
		return errorf(ErrorCodeInvalidArgument, "valid leader lease with fencing_epoch >= 1 is required")
	}
	sigs := lease.QuorumSignatures
	if sigs == nil {
		sigs = []LeaderSignature{}
	}
	sigsJSON, err := json.Marshal(sigs)
	if err != nil {
		return err
	}
	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	lease.UpdatedAt = nowStr
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
UPDATE mesh_leader_lease
SET lease_expires_at = ?, quorum_signatures_json = ?, updated_at = ?
WHERE owner_id = ? AND leader_node_id = ? AND fencing_epoch = ?`,
		lease.LeaseExpiresAt, string(sigsJSON), nowStr,
		lease.OwnerID, lease.LeaderNodeID, lease.FencingEpoch,
	)
	if err != nil {
		return classifyDBErr("renew leader lease", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return classifyDBErr("renew leader lease rows affected", err)
	}
	if affected == 0 {
		return errorf(ErrorCodeStaleFencingEpoch, "leader lease renewal rejected: stale epoch %d or not current leader", lease.FencingEpoch)
	}
	return nil
}
