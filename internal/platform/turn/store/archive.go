package turnstore

import (
	"context"
	"database/sql"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type ArchiveSessionFork struct {
	ID                string
	SourceSessionID   string
	ChildSessionID    string
	SourceSequence    int64
	SourceEventDigest string
	IdempotencyKey    *string
	CreatedAt         string
}

type ArchiveSession struct {
	ID           string
	OwnerID      string
	AgentID      string
	Origin       string
	DeliveryMode string
	Title        string
	TitleLocked  bool
	ProjectID    string
	MetadataJSON string
	CreatedAt    string
	UpdatedAt    string
	Forks        []ArchiveSessionFork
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
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT id, owner_id, agent_id, origin, delivery_mode, title, title_locked, project_id, metadata_json, created_at, updated_at
		FROM session
		WHERE owner_id = ?
		ORDER BY created_at ASC, id ASC
	`, ownerID)
	if err != nil {
		return nil, sqlite.Classify(err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]ArchiveSession, 0)
	byID := make(map[string]int)
	for rows.Next() {
		var rec ArchiveSession
		var titleLocked int64
		var projectID sql.NullString
		if err := rows.Scan(
			&rec.ID, &rec.OwnerID, &rec.AgentID, &rec.Origin, &rec.DeliveryMode,
			&rec.Title, &titleLocked, &projectID, &rec.MetadataJSON, &rec.CreatedAt, &rec.UpdatedAt,
		); err != nil {
			return nil, sqlite.Classify(err)
		}
		rec.TitleLocked = titleLocked != 0
		if projectID.Valid {
			rec.ProjectID = projectID.String
		}
		byID[rec.ID] = len(out)
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(err)
	}

	forkRows, err := conn.QueryContext(ctx, `
		SELECT sf.id, sf.source_session_id, sf.child_session_id, sf.source_sequence,
		       sf.source_event_digest, sf.idempotency_key, sf.created_at
		FROM session_fork sf
		INNER JOIN session s ON s.id = sf.source_session_id
		WHERE s.owner_id = ?
		ORDER BY sf.created_at ASC, sf.id ASC
	`, ownerID)
	if err != nil {
		return nil, sqlite.Classify(err)
	}
	defer func() { _ = forkRows.Close() }()

	for forkRows.Next() {
		var fk ArchiveSessionFork
		var idem sql.NullString
		if err := forkRows.Scan(
			&fk.ID, &fk.SourceSessionID, &fk.ChildSessionID, &fk.SourceSequence,
			&fk.SourceEventDigest, &idem, &fk.CreatedAt,
		); err != nil {
			return nil, sqlite.Classify(err)
		}
		if idem.Valid {
			v := idem.String
			fk.IdempotencyKey = &v
		}
		if idx, ok := byID[fk.SourceSessionID]; ok {
			out[idx].Forks = append(out[idx].Forks, fk)
		}
	}
	if err := forkRows.Err(); err != nil {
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
		ORDER BY e.session_id ASC, e.sequence ASC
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
	var projectArg any
	if trimmed := strings.TrimSpace(rec.ProjectID); trimmed != "" {
		projectArg = trimmed
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT OR IGNORE INTO session (
			id, owner_id, agent_id, origin, delivery_mode, title, title_locked, project_id, metadata_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, rec.OwnerID, rec.AgentID, rec.Origin, rec.DeliveryMode, rec.Title, titleLocked, projectArg, rec.MetadataJSON, rec.CreatedAt, rec.UpdatedAt)
	if err != nil {
		return false, sqlite.Classify(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(err)
	}
	return n > 0, nil
}

func (s *TurnStore) ImportArchiveSessionFork(ctx context.Context, rec *ArchiveSessionFork) (bool, error) {
	if s == nil || s.db == nil || rec == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "turn store and session fork record must not be nil")
	}
	var idem any
	if rec.IdempotencyKey != nil {
		idem = *rec.IdempotencyKey
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT OR IGNORE INTO session_fork (
			id, source_session_id, child_session_id, source_sequence,
			source_event_digest, idempotency_key, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, rec.SourceSessionID, rec.ChildSessionID, rec.SourceSequence,
		rec.SourceEventDigest, idem, rec.CreatedAt)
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
	if n > 0 && rec.Kind == EventKindMessage {
		at, _ := sqlite.ParseTime(rec.CreatedAt)
		if err := touchSessionPreview(ctx, sqlite.Conn(ctx, s.db), rec.SessionID, []byte(rec.PayloadJSON), at); err != nil {
			return false, err
		}
	}
	return n > 0, nil
}

func (s *TurnStore) ListChildForkIDsForArchive(ctx context.Context, ownerID, sessionID string) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "turn store must not be nil")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT sf.child_session_id
		FROM session_fork sf
		INNER JOIN session s ON s.id = sf.source_session_id
		WHERE sf.source_session_id = ? AND s.owner_id = ?
		ORDER BY sf.created_at ASC, sf.child_session_id ASC
	`, sessionID, ownerID)
	if err != nil {
		return nil, sqlite.Classify(err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, sqlite.Classify(err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(err)
	}
	return out, nil
}

func (s *TurnStore) DeleteOwnerSessionForArchive(ctx context.Context, ownerID, sessionID string) (bool, error) {
	if s == nil || s.db == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "turn store must not be nil")
	}
	hooks := s.snapshotSessionDeleteHooks()
	var deleted bool
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		if _, err := conn.ExecContext(txCtx, `
			DELETE FROM session_fork
			WHERE source_session_id = ?
			  AND EXISTS (SELECT 1 FROM session WHERE id = ? AND owner_id = ?)
		`, sessionID, sessionID, ownerID); err != nil {
			return sqlite.Classify(err)
		}
		res, err := conn.ExecContext(txCtx, `
			DELETE FROM session WHERE owner_id = ? AND id = ?
		`, ownerID, sessionID)
		if err != nil {
			return sqlite.Classify(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return sqlite.Classify(err)
		}
		if n > 0 {
			deleted = true
			for _, hook := range hooks {
				if err := hook(txCtx, ownerID, []string{sessionID}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return deleted, err
}
