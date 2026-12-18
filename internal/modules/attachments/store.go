package attachments

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

type Store interface {
	ListOwnerArtifacts(ctx context.Context, ownerID, sessionID, query string, limit int) ([]ArtifactSummary, error)
	GetOwnerArtifact(ctx context.Context, ownerID, artifactID string) (ArtifactSummary, error)
	VerifyOwnerSession(ctx context.Context, ownerID, sessionID string) error
}

type SQLiteStore struct {
	db *sql.DB
}

func NewSQLiteStore(db *sql.DB) (*SQLiteStore, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "attachments database must not be nil")
	}
	return &SQLiteStore{db: db}, nil
}

func (s *SQLiteStore) ListOwnerArtifacts(ctx context.Context, ownerID, sessionID, query string, limit int) ([]ArtifactSummary, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "attachments store is unavailable")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return nil, errorf(ErrorCodeForbidden, "owner_id is required")
	}
	if limit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = DefaultListLimit
	}
	if limit > MaxListLimit {
		limit = MaxListLimit
	}

	var where strings.Builder
	args := []any{ownerID}
	where.WriteString("WHERE s.owner_id = ?")

	sessionID = strings.TrimSpace(sessionID)
	if sessionID != "" {
		where.WriteString(" AND ar.session_id = ?")
		args = append(args, sessionID)
	}

	query = strings.TrimSpace(query)
	if query != "" {
		pattern := "%" + escapeLike(strings.ToLower(query)) + "%"
		where.WriteString(` AND (LOWER(ar.filename) LIKE ? ESCAPE '\' OR LOWER(b.media_type) LIKE ? ESCAPE '\')`)
		args = append(args, pattern, pattern)
	}
	args = append(args, limit)

	sqlQuery := `
		SELECT ar.id, ar.session_id, ar.filename, b.media_type, b.size_bytes, ar.created_at
		FROM artifact_ref ar
		JOIN blob b ON b.digest = ar.blob_digest
		JOIN session s ON s.id = ar.session_id
		` + where.String() + `
		ORDER BY ar.created_at DESC, ar.id DESC
		LIMIT ?`

	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return nil, wrapError(ErrorCodeStorageFailed, "list owner artifacts", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]ArtifactSummary, 0, min(limit, DefaultListLimit))
	for rows.Next() {
		var item ArtifactSummary
		var createdRaw string
		if err := rows.Scan(&item.ArtifactID, &item.SessionID, &item.Filename, &item.MediaType, &item.SizeBytes, &createdRaw); err != nil {
			return nil, wrapError(ErrorCodeStorageFailed, "scan artifact summary", err)
		}
		parsed, err := sqlite.ParseTime(createdRaw)
		if err != nil {
			return nil, wrapError(ErrorCodeStorageFailed, "parse artifact timestamp", err)
		}
		item.CreatedAt = parsed
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapError(ErrorCodeStorageFailed, "iterate owner artifacts", err)
	}
	return items, nil
}

func (s *SQLiteStore) GetOwnerArtifact(ctx context.Context, ownerID, artifactID string) (ArtifactSummary, error) {
	if s == nil || s.db == nil {
		return ArtifactSummary{}, errorf(ErrorCodeUnavailable, "attachments store is unavailable")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return ArtifactSummary{}, errorf(ErrorCodeForbidden, "owner_id is required")
	}
	artifactID = strings.TrimSpace(artifactID)
	if artifactID == "" {
		return ArtifactSummary{}, errorf(ErrorCodeInvalidArgument, "artifact_id is required")
	}

	var item ArtifactSummary
	var rowOwnerID, createdRaw string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT ar.id, ar.session_id, ar.filename, b.media_type, b.size_bytes, ar.created_at, s.owner_id
		FROM artifact_ref ar
		JOIN blob b ON b.digest = ar.blob_digest
		JOIN session s ON s.id = ar.session_id
		WHERE ar.id = ?`, artifactID,
	).Scan(&item.ArtifactID, &item.SessionID, &item.Filename, &item.MediaType, &item.SizeBytes, &createdRaw, &rowOwnerID)
	if errors.Is(err, sql.ErrNoRows) {
		return ArtifactSummary{}, errorf(ErrorCodeNotFound, "attachment not found")
	}
	if err != nil {
		return ArtifactSummary{}, wrapError(ErrorCodeStorageFailed, "read artifact metadata", err)
	}
	if rowOwnerID != ownerID {
		return ArtifactSummary{}, errorf(ErrorCodeForbidden, "attachment does not belong to owner")
	}
	parsed, err := sqlite.ParseTime(createdRaw)
	if err != nil {
		return ArtifactSummary{}, wrapError(ErrorCodeStorageFailed, "parse artifact timestamp", err)
	}
	item.CreatedAt = parsed
	return item, nil
}

func (s *SQLiteStore) VerifyOwnerSession(ctx context.Context, ownerID, sessionID string) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "attachments store is unavailable")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return errorf(ErrorCodeForbidden, "owner_id is required")
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return errorf(ErrorCodeInvalidArgument, "session_id is required")
	}

	var rowOwnerID string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT owner_id FROM session WHERE id = ?`, sessionID).Scan(&rowOwnerID)
	if errors.Is(err, sql.ErrNoRows) {
		return errorf(ErrorCodeNotFound, "session not found")
	}
	if err != nil {
		return wrapError(ErrorCodeStorageFailed, "verify session ownership", err)
	}
	if rowOwnerID != ownerID {
		return errorf(ErrorCodeForbidden, "session does not belong to owner")
	}
	return nil
}

func escapeLike(raw string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(raw)
}
