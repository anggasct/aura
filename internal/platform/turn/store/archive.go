package turnstore

import (
	"context"
	"database/sql"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type ArchiveSession struct {
	ID           string
	OwnerID      string
	AgentID      string
	Origin       string
	DeliveryMode string
	Title        string
	TitleLocked  bool
	MetadataJSON string
	CreatedAt    string
	UpdatedAt    string
}

type ArchiveEvent struct {
	ID                string
	SessionID         string
	Sequence          int64
	TurnID            string
	InvocationID      string
	Branch            string
	Author            string
	Kind              string
	SchemaVersion     int64
	PayloadJSON       string
	ProviderUsageJSON *string
	CreatedAt         string
}

func (s *TurnStore) ListOwnerSessionsForArchive(ctx context.Context, ownerID string) ([]ArchiveSession, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "turn store must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, owner_id, agent_id, origin, delivery_mode, title, title_locked, metadata_json, created_at, updated_at
		FROM session
		WHERE owner_id = ?
		ORDER BY created_at ASC, id ASC
	`, ownerID)
	if err != nil {
		return nil, sqlite.Classify(err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]ArchiveSession, 0)
	for rows.Next() {
		var rec ArchiveSession
		var titleLocked int64
		if err := rows.Scan(
			&rec.ID, &rec.OwnerID, &rec.AgentID, &rec.Origin, &rec.DeliveryMode,
			&rec.Title, &titleLocked, &rec.MetadataJSON, &rec.CreatedAt, &rec.UpdatedAt,
		); err != nil {
			return nil, sqlite.Classify(err)
		}
		rec.TitleLocked = titleLocked != 0
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(err)
	}
	return out, nil
}

func (s *TurnStore) ListOwnerEventsForArchive(ctx context.Context, ownerID string) ([]ArchiveEvent, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "turn store must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT e.id, e.session_id, e.sequence, e.turn_id, e.invocation_id,
		       e.branch, e.author, e.kind, e.schema_version, e.payload_json,
		       e.provider_usage_json, e.created_at
		FROM runtime_event e
		INNER JOIN session s ON s.id = e.session_id
		WHERE s.owner_id = ?
		ORDER BY e.created_at ASC, e.id ASC
	`, ownerID)
	if err != nil {
		return nil, sqlite.Classify(err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]ArchiveEvent, 0)
	for rows.Next() {
		var rec ArchiveEvent
		var usage sql.NullString
		if err := rows.Scan(
			&rec.ID, &rec.SessionID, &rec.Sequence, &rec.TurnID, &rec.InvocationID,
			&rec.Branch, &rec.Author, &rec.Kind, &rec.SchemaVersion, &rec.PayloadJSON,
			&usage, &rec.CreatedAt,
		); err != nil {
			return nil, sqlite.Classify(err)
		}
		if usage.Valid {
			v := usage.String
			rec.ProviderUsageJSON = &v
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(err)
	}
	return out, nil
}

func (s *TurnStore) ImportArchiveSession(ctx context.Context, rec *ArchiveSession) (bool, error) {
	if s == nil || s.db == nil || rec == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "turn store and session record must not be nil")
	}
	titleLocked := 0
	if rec.TitleLocked {
		titleLocked = 1
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT OR IGNORE INTO session (
			id, owner_id, agent_id, origin, delivery_mode, title, title_locked, metadata_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, rec.OwnerID, rec.AgentID, rec.Origin, rec.DeliveryMode, rec.Title, titleLocked, rec.MetadataJSON, rec.CreatedAt, rec.UpdatedAt)
	if err != nil {
		return false, sqlite.Classify(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(err)
	}
	return n > 0, nil
}

func (s *TurnStore) ImportArchiveEvent(ctx context.Context, rec *ArchiveEvent) (bool, error) {
	if s == nil || s.db == nil || rec == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "turn store and event record must not be nil")
	}
	var usage any
	if rec.ProviderUsageJSON != nil {
		usage = *rec.ProviderUsageJSON
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT OR IGNORE INTO runtime_event (
			id, session_id, sequence, turn_id, invocation_id,
			branch, author, kind, schema_version, payload_json,
			provider_usage_json, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, rec.SessionID, rec.Sequence, rec.TurnID, rec.InvocationID,
		rec.Branch, rec.Author, rec.Kind, rec.SchemaVersion, rec.PayloadJSON,
		usage, rec.CreatedAt)
	if err != nil {
		return false, sqlite.Classify(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(err)
	}
	return n > 0, nil
}

func (s *TurnStore) DeleteOwnerSessionForArchive(ctx context.Context, ownerID, sessionID string) (bool, error) {
	if s == nil || s.db == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "turn store must not be nil")
	}
	conn := sqlite.Conn(ctx, s.db)
	if _, err := conn.ExecContext(ctx, `
		DELETE FROM session_fork
		WHERE source_session_id = ?
		  AND EXISTS (SELECT 1 FROM session WHERE id = ? AND owner_id = ?)
	`, sessionID, sessionID, ownerID); err != nil {
		return false, sqlite.Classify(err)
	}
	res, err := conn.ExecContext(ctx, `
		DELETE FROM session WHERE owner_id = ? AND id = ?
	`, ownerID, sessionID)
	if err != nil {
		return false, sqlite.Classify(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(err)
	}
	return n > 0, nil
}
