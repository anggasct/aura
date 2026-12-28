package storage

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

type EraseReason string

const (
	EraseReasonPrincipalErase    EraseReason = "principal_erase"
	EraseReasonArchiveForget     EraseReason = "archive_forget"
	EraseReasonVoiceRetention    EraseReason = "voice_retention"
	EraseReasonMeetingPurge      EraseReason = "meeting_purge"
	EraseReasonBotDocumentDelete EraseReason = "bot_document_delete"
	EraseReasonMemoryDelete      EraseReason = "memory_delete"
	EraseReasonOwnerEraseAll     EraseReason = "owner_erase_all"
)

func ValidEraseReason(reason EraseReason) bool {
	switch reason {
	case EraseReasonPrincipalErase, EraseReasonArchiveForget, EraseReasonVoiceRetention,
		EraseReasonMeetingPurge, EraseReasonBotDocumentDelete, EraseReasonMemoryDelete, EraseReasonOwnerEraseAll:
		return true
	default:
		return false
	}
}

func EraseBlob(ctx context.Context, db *sql.DB, artifactRoot, digest string, reason EraseReason) error {
	if db == nil {
		return errNilArgument("database handle")
	}
	normDigest := strings.ToLower(strings.TrimSpace(digest))
	if len(normDigest) != 64 {
		return Errorf(ErrorCodeInvalidArgument, "blob digest must be 64 hex characters")
	}
	if _, err := hex.DecodeString(normDigest); err != nil {
		return Errorf(ErrorCodeInvalidArgument, "blob digest must be valid hex")
	}
	if !ValidEraseReason(reason) {
		return Errorf(ErrorCodeInvalidArgument, "invalid erase reason %q", reason)
	}

	var relPath string
	now := sqlite.FormatTime(time.Now().UTC())
	err := sqlite.RunInTx(ctx, db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, db)
		if err := conn.QueryRowContext(txCtx, `SELECT relative_path FROM blob WHERE digest = ?`, normDigest).Scan(&relPath); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return classify(err)
		}
		if hasTable(txCtx, conn, "erased_blob") {
			if _, err := conn.ExecContext(txCtx, `
				INSERT INTO erased_blob (digest, reason, erased_at)
				VALUES (?, ?, ?)
				ON CONFLICT(digest) DO NOTHING`,
				normDigest, string(reason), now,
			); err != nil {
				return classify(err)
			}
		}
		if err := deleteBlobDependentRowsTx(txCtx, conn, normDigest); err != nil {
			return err
		}
		if _, err := conn.ExecContext(txCtx, `DELETE FROM blob WHERE digest = ?`, normDigest); err != nil {
			return classify(err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if strings.TrimSpace(artifactRoot) == "" {
		return nil
	}
	if relPath == "" {
		relPath = blobRelativePath(normDigest)
	}
	absPath, err := resolveRootedPath(artifactRoot, relPath)
	if err != nil {
		return err
	}
	if err := os.Remove(absPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove erased blob %s: %w", normDigest, err)
	}
	return removeThumbnail(artifactRoot, normDigest)
}

func ThumbnailRelPath(digestHex string) string {
	return path.Join("thumbnails", digestHex[:2], digestHex+"_384.jpg")
}

func removeThumbnail(artifactRoot, digest string) error {
	if len(digest) != 64 {
		return nil
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return Errorf(ErrorCodeInvalidArgument, "blob digest must be valid hex")
	}
	absPath, err := resolveRootedPath(artifactRoot, ThumbnailRelPath(digest))
	if err != nil {
		return err
	}
	if err := os.Remove(absPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove erased thumbnail %s: %w", digest, err)
	}
	return nil
}

func EraseBlobsByDigests(ctx context.Context, db *sql.DB, artifactRoot string, digests []string, reason EraseReason) (int, error) {
	if len(digests) == 0 {
		return 0, nil
	}
	erased := 0
	seen := make(map[string]struct{}, len(digests))
	for _, raw := range digests {
		d := strings.ToLower(strings.TrimSpace(raw))
		if d == "" {
			continue
		}
		if _, dup := seen[d]; dup {
			continue
		}
		seen[d] = struct{}{}
		if err := EraseBlob(ctx, db, artifactRoot, d, reason); err != nil {
			return erased, err
		}
		erased++
	}
	return erased, nil
}

func EraseBlobsForSession(ctx context.Context, db *sql.DB, artifactRoot, sessionID string, reason EraseReason) (int, error) {
	if db == nil {
		return 0, errNilArgument("database handle")
	}
	digests, err := listSessionBlobDigests(ctx, db, sessionID)
	if err != nil {
		return 0, err
	}
	return EraseBlobsByDigests(ctx, db, artifactRoot, digests, reason)
}

func listSessionBlobDigests(ctx context.Context, db *sql.DB, sessionID string) ([]string, error) {
	rows, err := sqlite.Conn(ctx, db).QueryContext(ctx, `SELECT DISTINCT blob_digest FROM artifact_ref WHERE session_id = ?`, sessionID)
	if err != nil {
		return nil, classify(err)
	}
	defer func() { _ = rows.Close() }()
	var digests []string
	for rows.Next() {
		var d string
		if scanErr := rows.Scan(&d); scanErr != nil {
			return nil, classify(scanErr)
		}
		digests = append(digests, d)
	}
	if iterErr := rows.Err(); iterErr != nil {
		return nil, classify(iterErr)
	}
	return digests, nil
}

func ListErasedBlobs(ctx context.Context, db *sql.DB) (map[string]struct{}, error) {
	out := map[string]struct{}{}
	if db == nil {
		return out, nil
	}
	conn := sqlite.Conn(ctx, db)
	if !hasTable(ctx, conn, "erased_blob") {
		return out, nil
	}
	rows, err := conn.QueryContext(ctx, `SELECT digest FROM erased_blob`)
	if err != nil {
		return nil, classify(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, classify(err)
		}
		out[strings.ToLower(strings.TrimSpace(d))] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, classify(err)
	}
	return out, nil
}

func deleteBlobDependentRowsTx(ctx context.Context, conn sqlite.Querier, digest string) error {
	if hasTable(ctx, conn, "generated_image") {
		if _, err := conn.ExecContext(ctx, `DELETE FROM generated_image WHERE artifact_id IN (SELECT id FROM artifact_ref WHERE blob_digest = ?)`, digest); err != nil {
			return classify(err)
		}
	}
	if hasTable(ctx, conn, "app_attachment_upload") {
		if _, err := conn.ExecContext(ctx, `DELETE FROM app_attachment_upload WHERE primary_artifact_id IN (SELECT id FROM artifact_ref WHERE blob_digest = ?)`, digest); err != nil {
			return classify(err)
		}
	}
	if hasTable(ctx, conn, "artifact_ref") {
		if _, err := conn.ExecContext(ctx, `DELETE FROM artifact_ref WHERE blob_digest = ?`, digest); err != nil {
			return classify(err)
		}
	}
	return nil
}

func hasTable(ctx context.Context, conn sqlite.Querier, name string) bool {
	var count int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&count); err != nil {
		return false
	}
	return count > 0
}
