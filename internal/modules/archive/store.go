package archive

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type SQLiteStore struct {
	db  *sql.DB
	now func() time.Time
}

func NewSQLiteStore(db *sql.DB, now func() time.Time) (*SQLiteStore, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if now == nil {
		now = time.Now
	}
	return &SQLiteStore{db: db, now: now}, nil
}

func (s *SQLiteStore) DB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}

func (s *SQLiteStore) LatestTombstoneHead(ctx context.Context, ownerID string) (seq int64, head string, err error) {
	if s == nil || s.db == nil {
		return 0, "", errorf(ErrorCodeInvalidArgument, "archive store must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return 0, "", errorf(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	err = sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT seq, entry_sha256
		FROM archive_tombstone
		WHERE owner_id = ?
		ORDER BY seq DESC
		LIMIT 1
	`, ownerID).Scan(&seq, &head)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, genesisTombstoneHash, nil
	}
	if err != nil {
		return 0, "", classifyStorageError(err, "failed to read tombstone chain head")
	}
	return seq, head, nil
}

func (s *SQLiteStore) AppendTombstone(ctx context.Context, t *Tombstone) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeInvalidArgument, "archive store must not be nil")
	}
	if t == nil {
		return errorf(ErrorCodeInvalidArgument, "tombstone must not be nil")
	}
	if !validTargetKind(t.TargetKind) {
		return errorf(ErrorCodeInvalidArgument, "unsupported target kind %q", t.TargetKind)
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO archive_tombstone (
			id, owner_id, seq, target_kind, target_id, reason,
			prev_tombstone_sha256, entry_sha256,
			sig_alg, signer_key_id, signature_b64, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, t.ID, t.OwnerID, t.Seq, t.TargetKind, t.TargetID, t.Reason,
		t.PrevTombstoneSHA256, t.EntrySHA256,
		t.SigAlg, t.SignerKeyID, t.SignatureB64, t.CreatedAt)
	if err != nil {
		return classifyStorageError(err, "failed to append archive tombstone")
	}
	return nil
}

func (s *SQLiteStore) InsertTombstoneIdempotent(ctx context.Context, t *Tombstone) (bool, error) {
	if s == nil || s.db == nil {
		return false, errorf(ErrorCodeInvalidArgument, "archive store must not be nil")
	}
	if t == nil {
		return false, errorf(ErrorCodeInvalidArgument, "tombstone must not be nil")
	}
	if !validTargetKind(t.TargetKind) {
		return false, errorf(ErrorCodeInvalidArgument, "unsupported target kind %q", t.TargetKind)
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT OR IGNORE INTO archive_tombstone (
			id, owner_id, seq, target_kind, target_id, reason,
			prev_tombstone_sha256, entry_sha256,
			sig_alg, signer_key_id, signature_b64, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, t.ID, t.OwnerID, t.Seq, t.TargetKind, t.TargetID, t.Reason,
		t.PrevTombstoneSHA256, t.EntrySHA256,
		t.SigAlg, t.SignerKeyID, t.SignatureB64, t.CreatedAt)
	if err != nil {
		return false, classifyStorageError(err, "failed to import archive tombstone")
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, classifyStorageError(err, "failed to inspect tombstone import count")
	}
	return affected > 0, nil
}

func (s *SQLiteStore) ListTombstones(ctx context.Context, ownerID string) ([]Tombstone, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "archive store must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, owner_id, seq, target_kind, target_id, reason,
		       prev_tombstone_sha256, entry_sha256,
		       sig_alg, signer_key_id, signature_b64, created_at
		FROM archive_tombstone
		WHERE owner_id = ?
		ORDER BY seq ASC
	`, ownerID)
	if err != nil {
		return nil, classifyStorageError(err, "failed to list archive tombstones")
	}
	defer func() { _ = rows.Close() }()

	out := make([]Tombstone, 0)
	for rows.Next() {
		var t Tombstone
		if err := rows.Scan(
			&t.ID, &t.OwnerID, &t.Seq, &t.TargetKind, &t.TargetID, &t.Reason,
			&t.PrevTombstoneSHA256, &t.EntrySHA256,
			&t.SigAlg, &t.SignerKeyID, &t.SignatureB64, &t.CreatedAt,
		); err != nil {
			return nil, classifyStorageError(err, "failed to scan archive tombstone")
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyStorageError(err, "failed to iterate archive tombstones")
	}
	return out, nil
}

func (s *SQLiteStore) AppendAuditLog(ctx context.Context, entry *AuditLogEntry) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeInvalidArgument, "archive store must not be nil")
	}
	if entry == nil {
		return errorf(ErrorCodeInvalidArgument, "audit log entry must not be nil")
	}
	if !validAuditAction(entry.Action) {
		return errorf(ErrorCodeInvalidArgument, "unsupported audit action %q", entry.Action)
	}
	id := entry.ID
	if id == "" {
		id = "aud_" + randomHex(12)
	}
	createdAt := entry.CreatedAt
	if createdAt == "" {
		createdAt = s.now().UTC().Format(time.RFC3339Nano)
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO archive_audit_log (
			id, owner_id, action, archive_id, manifest_sha256,
			crypto_suite, record_count, artifact_count, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, entry.OwnerID, entry.Action, entry.ArchiveID, entry.ManifestSHA256,
		entry.CryptoSuite, entry.RecordCount, entry.ArtifactCount, createdAt)
	if err != nil {
		return classifyStorageError(err, "failed to append archive audit log")
	}
	return nil
}

func (s *SQLiteStore) ListAuditLogs(ctx context.Context, ownerID string) ([]AuditLogEntry, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "archive store must not be nil")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, owner_id, action, archive_id, manifest_sha256,
		       crypto_suite, record_count, artifact_count, created_at
		FROM archive_audit_log
		WHERE owner_id = ?
		ORDER BY created_at ASC, id ASC
	`, ownerID)
	if err != nil {
		return nil, classifyStorageError(err, "failed to list archive audit logs")
	}
	defer func() { _ = rows.Close() }()

	out := make([]AuditLogEntry, 0)
	for rows.Next() {
		var e AuditLogEntry
		if err := rows.Scan(
			&e.ID, &e.OwnerID, &e.Action, &e.ArchiveID, &e.ManifestSHA256,
			&e.CryptoSuite, &e.RecordCount, &e.ArtifactCount, &e.CreatedAt,
		); err != nil {
			return nil, classifyStorageError(err, "failed to scan archive audit log")
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyStorageError(err, "failed to iterate archive audit logs")
	}
	return out, nil
}

func classifyStorageError(err error, detail string) error {
	classified := sqlite.Classify(err)
	if fault.HasCode(classified, sqlite.ErrorCodeConstraint) ||
		fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique) ||
		fault.HasCode(classified, sqlite.ErrorCodeConstraintPrimaryKey) ||
		fault.HasCode(classified, sqlite.ErrorCodeConstraintCheck) ||
		fault.HasCode(classified, sqlite.ErrorCodeConstraintNotNull) ||
		fault.HasCode(classified, sqlite.ErrorCodeConstraintForeignKey) {
		return wrapError(ErrorCodeInvalidArgument, detail, classified)
	}
	return wrapError(ErrorCodeStorageFailed, detail, classified)
}
