package memory

import (
	"context"
	"database/sql"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type ArchiveDocument struct {
	ID                 string
	OwnerID            string
	AgentID            string
	SessionID          string
	Kind               string
	SourceFromSequence int64
	SourceToSequence   int64
	Content            string
	TrustLabel         string
	PromptVersion      *string
	ModelProtocol      *string
	ModelName          *string
	Tainted            *int64
	CreatedAt          string
	ExpiresAt          *string
}

func (s *SQLiteStore) ListOwnerDocumentsForArchive(ctx context.Context, ownerID string) ([]ArchiveDocument, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "memory store must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, owner_id, agent_id, session_id, kind,
		       source_from_sequence, source_to_sequence, content, trust_label,
		       prompt_version, model_protocol, model_name, tainted, created_at, expires_at
		FROM memory_document
		WHERE owner_id = ?
		ORDER BY created_at ASC, id ASC
	`, ownerID)
	if err != nil {
		return nil, sqlite.Classify(err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]ArchiveDocument, 0)
	for rows.Next() {
		var rec ArchiveDocument
		var promptVersion, modelProtocol, modelName, expiresAt sql.NullString
		var tainted sql.NullInt64
		if err := rows.Scan(
			&rec.ID, &rec.OwnerID, &rec.AgentID, &rec.SessionID, &rec.Kind,
			&rec.SourceFromSequence, &rec.SourceToSequence, &rec.Content, &rec.TrustLabel,
			&promptVersion, &modelProtocol, &modelName, &tainted, &rec.CreatedAt, &expiresAt,
		); err != nil {
			return nil, sqlite.Classify(err)
		}
		if promptVersion.Valid {
			v := promptVersion.String
			rec.PromptVersion = &v
		}
		if modelProtocol.Valid {
			v := modelProtocol.String
			rec.ModelProtocol = &v
		}
		if modelName.Valid {
			v := modelName.String
			rec.ModelName = &v
		}
		if tainted.Valid {
			v := tainted.Int64
			rec.Tainted = &v
		}
		if expiresAt.Valid {
			v := expiresAt.String
			rec.ExpiresAt = &v
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(err)
	}
	return out, nil
}

func (s *SQLiteStore) ImportArchiveDocument(ctx context.Context, rec *ArchiveDocument) (bool, error) {
	if s == nil || s.db == nil || rec == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "memory store and document must not be nil")
	}
	var promptVersion, modelProtocol, modelName, expiresAt, tainted any
	if rec.PromptVersion != nil {
		promptVersion = *rec.PromptVersion
	}
	if rec.ModelProtocol != nil {
		modelProtocol = *rec.ModelProtocol
	}
	if rec.ModelName != nil {
		modelName = *rec.ModelName
	}
	if rec.ExpiresAt != nil {
		expiresAt = *rec.ExpiresAt
	}
	if rec.Tainted != nil {
		tainted = *rec.Tainted
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT OR IGNORE INTO memory_document (
			id, owner_id, agent_id, session_id, kind,
			source_from_sequence, source_to_sequence, content, trust_label,
			prompt_version, model_protocol, model_name, tainted, created_at, expires_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, rec.OwnerID, rec.AgentID, rec.SessionID, rec.Kind,
		rec.SourceFromSequence, rec.SourceToSequence, rec.Content, rec.TrustLabel,
		promptVersion, modelProtocol, modelName, tainted, rec.CreatedAt, expiresAt)
	if err != nil {
		return false, sqlite.Classify(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(err)
	}
	return n > 0, nil
}

func (s *SQLiteStore) DeleteOwnerDocumentForArchive(ctx context.Context, ownerID, documentID string) (bool, error) {
	if s == nil || s.db == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "memory store must not be nil")
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		DELETE FROM memory_document WHERE owner_id = ? AND id = ?
	`, ownerID, documentID)
	if err != nil {
		return false, sqlite.Classify(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(err)
	}
	return n > 0, nil
}

func (s *SQLiteStore) RebuildFTS(ctx context.Context) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "memory store must not be nil")
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO memory_document_fts(memory_document_fts) VALUES('rebuild')
	`); err != nil {
		return sqlite.Classify(err)
	}
	return nil
}
