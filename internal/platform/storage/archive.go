package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

type ArchiveArtifact struct {
	ID           string
	BlobDigest   string
	MediaType    string
	ByteSize     int64
	SessionID    string
	EventID      *string
	Filename     string
	MetadataJSON string
	CreatedAt    string
}

type ArtifactArchiveStore struct {
	db   *sql.DB
	root string
}

func NewArtifactArchiveStore(db *sql.DB, root string) *ArtifactArchiveStore {
	return &ArtifactArchiveStore{db: db, root: root}
}

func (s *ArtifactArchiveStore) ListOwnerArtifacts(ctx context.Context, ownerID string) ([]ArchiveArtifact, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("artifact archive store")
	}
	if strings.TrimSpace(ownerID) == "" {
		return nil, Errorf(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT ar.id, ar.blob_digest, b.media_type, b.size_bytes,
		       ar.session_id, ar.event_id, ar.filename, ar.metadata_json, ar.created_at
		FROM artifact_ref ar
		INNER JOIN blob b ON b.digest = ar.blob_digest
		INNER JOIN session s ON s.id = ar.session_id
		WHERE s.owner_id = ?
		ORDER BY ar.id ASC, ar.blob_digest ASC
	`, ownerID)
	if err != nil {
		return nil, sqlite.Classify(err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]ArchiveArtifact, 0)
	for rows.Next() {
		var rec ArchiveArtifact
		var eventID sql.NullString
		if err := rows.Scan(
			&rec.ID, &rec.BlobDigest, &rec.MediaType, &rec.ByteSize,
			&rec.SessionID, &eventID, &rec.Filename, &rec.MetadataJSON, &rec.CreatedAt,
		); err != nil {
			return nil, sqlite.Classify(err)
		}
		if eventID.Valid {
			v := eventID.String
			rec.EventID = &v
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(err)
	}
	return out, nil
}

func (s *ArtifactArchiveStore) ReadBlob(ctx context.Context, digest string) ([]byte, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("artifact archive store")
	}
	var relPath string
	if err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT relative_path FROM blob WHERE digest = ?
	`, digest).Scan(&relPath); err != nil {
		return nil, sqlite.Classify(err)
	}
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, Errorf(ErrorCodeArtifactBlobMissing, "failed to open artifact root")
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(filepath.FromSlash(relPath))
	if err != nil {
		return nil, Errorf(ErrorCodeArtifactBlobMissing, "artifact blob file missing")
	}
	defer func() { _ = f.Close() }()
	const maxReadBytes = 128 * 1024 * 1024
	data, err := io.ReadAll(io.LimitReader(f, maxReadBytes+1))
	if err != nil {
		return nil, Errorf(ErrorCodeArtifactBlobMissing, "failed to read artifact blob")
	}
	if len(data) > maxReadBytes {
		return nil, Errorf(ErrorCodeArtifactQuotaExceeded, "artifact blob exceeds maximum readable size")
	}
	return data, nil
}

func (s *ArtifactArchiveStore) ImportArtifact(ctx context.Context, rec *ArchiveArtifact, content []byte) (bool, error) {
	if s == nil || s.db == nil || rec == nil {
		return false, errNilArgument("artifact archive store or record")
	}
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	if digest != rec.BlobDigest {
		return false, Errorf(ErrorCodeInvalidArgument, "artifact blob digest mismatch")
	}
	relPath := blobRelativePath(digest)
	fullPath := filepath.Join(s.root, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o700); err != nil {
		return false, Errorf(ErrorCodeBackupInvalid, "failed to create blob directory")
	}
	if _, statErr := os.Stat(fullPath); os.IsNotExist(statErr) {
		tmp, tmpErr := os.CreateTemp(filepath.Dir(fullPath), "blob-import-*")
		if tmpErr != nil {
			return false, Errorf(ErrorCodeBackupInvalid, "failed to create temp blob")
		}
		tmpName := tmp.Name()
		cleanup := true
		defer func() {
			if cleanup {
				_ = os.Remove(tmpName)
			}
		}()
		if err := tmp.Chmod(0o600); err != nil {
			_ = tmp.Close()
			return false, Errorf(ErrorCodeBackupInvalid, "failed to set blob permissions")
		}
		if _, err := tmp.Write(content); err != nil {
			_ = tmp.Close()
			return false, Errorf(ErrorCodeBackupInvalid, "failed to write blob")
		}
		if err := tmp.Sync(); err != nil {
			_ = tmp.Close()
			return false, Errorf(ErrorCodeBackupInvalid, "failed to sync blob")
		}
		if err := tmp.Close(); err != nil {
			return false, Errorf(ErrorCodeBackupInvalid, "failed to close blob")
		}
		if err := os.Rename(tmpName, fullPath); err != nil {
			return false, Errorf(ErrorCodeBackupInvalid, "failed to commit blob")
		}
		cleanup = false
		_ = syncPath(filepath.Dir(fullPath))
	}

	createdAt := rec.CreatedAt
	if createdAt == "" {
		createdAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT OR IGNORE INTO blob (digest, size_bytes, media_type, relative_path, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, digest, int64(len(content)), rec.MediaType, relPath, createdAt); err != nil {
		return false, sqlite.Classify(err)
	}

	var eventID any
	if rec.EventID != nil {
		eventID = *rec.EventID
	}
	meta := rec.MetadataJSON
	if meta == "" {
		meta = "{}"
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT OR IGNORE INTO artifact_ref (id, blob_digest, session_id, event_id, filename, metadata_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, digest, rec.SessionID, eventID, rec.Filename, meta, createdAt)
	if err != nil {
		return false, sqlite.Classify(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(err)
	}
	return n > 0, nil
}

func (s *ArtifactArchiveStore) DeleteOwnerArtifact(ctx context.Context, ownerID, artifactID string) (deleted bool, unlinked []string, err error) {
	if s == nil || s.db == nil {
		return false, nil, errNilArgument("artifact archive store")
	}
	conn := sqlite.Conn(ctx, s.db)
	gallery := hasTable(ctx, conn, "generated_image")
	var digest string
	query := `
		SELECT ar.blob_digest
		FROM artifact_ref ar
		INNER JOIN session s ON s.id = ar.session_id
		WHERE ar.id = ? AND s.owner_id = ?`
	args := []any{artifactID, ownerID}
	if gallery {
		query += `
		UNION
		SELECT ar.blob_digest
		FROM artifact_ref ar
		INNER JOIN generated_image g ON g.artifact_id = ar.id OR g.retired_artifact_id = ar.id
		WHERE ar.id = ? AND g.owner_id = ?`
		args = append(args, artifactID, ownerID)
	}
	err = conn.QueryRowContext(ctx, query, args...).Scan(&digest)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, sqlite.Classify(err)
	}
	if gallery {
		if _, err := conn.ExecContext(ctx,
			`DELETE FROM generated_image WHERE owner_id = ? AND (artifact_id = ? OR retired_artifact_id = ?)`,
			ownerID, artifactID, artifactID,
		); err != nil {
			return false, nil, sqlite.Classify(err)
		}
	}
	res, err := conn.ExecContext(ctx, `DELETE FROM artifact_ref WHERE id = ?`, artifactID)
	if err != nil {
		return false, nil, sqlite.Classify(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, nil, sqlite.Classify(err)
	}
	orphaned, err := s.dropOrphanedPictureSources(ctx)
	if err != nil {
		return n > 0, nil, err
	}
	unlinked, err = s.pruneUnreferencedBlobs(ctx, append(orphaned, digest))
	if err != nil {
		return n > 0, nil, err
	}
	return n > 0, unlinked, nil
}

func (s *ArtifactArchiveStore) DeleteSessionArtifacts(ctx context.Context, ownerID, sessionID string) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, errNilArgument("artifact archive store")
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT DISTINCT ar.blob_digest
		FROM artifact_ref ar
		INNER JOIN session s ON s.id = ar.session_id
		WHERE ar.session_id = ? AND s.owner_id = ?
	`, sessionID, ownerID)
	if err != nil {
		return nil, sqlite.Classify(err)
	}
	defer func() { _ = rows.Close() }()
	var digests []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, sqlite.Classify(err)
		}
		digests = append(digests, d)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(err)
	}
	if hasTable(ctx, conn, "generated_image") {
		if _, err := conn.ExecContext(ctx,
			`DELETE FROM generated_image WHERE session_id = ? AND session_id IN (SELECT id FROM session WHERE owner_id = ?)`,
			sessionID, ownerID,
		); err != nil {
			return nil, sqlite.Classify(err)
		}
	}
	if len(digests) == 0 {
		return nil, nil
	}
	if _, err := conn.ExecContext(ctx, `
		DELETE FROM artifact_ref
		WHERE session_id = ?
		  AND session_id IN (SELECT id FROM session WHERE owner_id = ?)
	`, sessionID, ownerID); err != nil {
		return nil, sqlite.Classify(err)
	}
	orphaned, err := s.dropOrphanedPictureSources(ctx)
	if err != nil {
		return nil, err
	}
	return s.pruneUnreferencedBlobs(ctx, append(digests, orphaned...))
}

// dropOrphanedPictureSources removes the files of already deleted pictures that were kept only
// because another picture was made from them, once no such picture is left.
func (s *ArtifactArchiveStore) dropOrphanedPictureSources(ctx context.Context) ([]string, error) {
	conn := sqlite.Conn(ctx, s.db)
	if !hasTable(ctx, conn, "generated_image") {
		return nil, nil
	}
	const orphaned = `session_id IS NULL AND id IN (
		SELECT gone.retired_artifact_id FROM generated_image gone
		WHERE gone.deleted_at <> '' AND gone.retired_artifact_id <> ''
		  AND NOT EXISTS (
			SELECT 1 FROM generated_image live
			WHERE live.deleted_at = ''
			  AND (live.artifact_id = gone.retired_artifact_id
				OR live.parent_artifact_id = gone.retired_artifact_id
				OR live.mask_artifact_id = gone.retired_artifact_id
				OR EXISTS (SELECT 1 FROM json_each(live.reference_artifact_ids_json) WHERE value = gone.retired_artifact_id))))`
	rows, err := conn.QueryContext(ctx, `SELECT blob_digest FROM artifact_ref WHERE `+orphaned)
	if err != nil {
		return nil, sqlite.Classify(err)
	}
	defer func() { _ = rows.Close() }()
	var digests []string
	for rows.Next() {
		var digest string
		if err := rows.Scan(&digest); err != nil {
			return nil, sqlite.Classify(err)
		}
		digests = append(digests, digest)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(err)
	}
	if len(digests) == 0 {
		return nil, nil
	}
	if _, err := conn.ExecContext(ctx, `DELETE FROM artifact_ref WHERE `+orphaned); err != nil {
		return nil, sqlite.Classify(err)
	}
	return digests, nil
}

func (s *ArtifactArchiveStore) pruneUnreferencedBlobs(ctx context.Context, digests []string) ([]string, error) {
	conn := sqlite.Conn(ctx, s.db)
	var unlinked []string
	for _, digest := range digests {
		var refs int
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM artifact_ref WHERE blob_digest = ?`, digest).Scan(&refs); err != nil {
			return nil, sqlite.Classify(err)
		}
		if refs > 0 {
			continue
		}
		var relPath string
		err := conn.QueryRowContext(ctx, `SELECT relative_path FROM blob WHERE digest = ?`, digest).Scan(&relPath)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, sqlite.Classify(err)
		}
		if hasTable(ctx, conn, "erased_blob") && len(digest) == 64 {
			if _, err := conn.ExecContext(ctx, `
				INSERT INTO erased_blob (digest, reason, erased_at)
				VALUES (?, ?, ?)
				ON CONFLICT(digest) DO NOTHING`,
				strings.ToLower(digest), string(EraseReasonArchiveForget), sqlite.FormatTime(time.Now().UTC()),
			); err != nil {
				return nil, sqlite.Classify(err)
			}
		}
		if _, err := conn.ExecContext(ctx, `DELETE FROM blob WHERE digest = ?`, digest); err != nil {
			return nil, sqlite.Classify(err)
		}
		unlinked = append(unlinked, relPath)
	}
	return unlinked, nil
}

func (s *ArtifactArchiveStore) UnlinkBlobs(relPaths []string) {
	if s == nil || strings.TrimSpace(s.root) == "" || len(relPaths) == 0 {
		return
	}
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	for _, relPath := range relPaths {
		_ = root.Remove(filepath.FromSlash(relPath))
		if digest := path.Base(relPath); len(digest) == 64 {
			_ = root.Remove(filepath.FromSlash(ThumbnailRelPath(digest)))
		}
	}
}
