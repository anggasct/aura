package memory

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/textsearch"
)

func (s *Service) isSessionLearnEnabled(ctx context.Context, sessionID string) bool {
	if s == nil || s.learnChecker == nil || strings.TrimSpace(sessionID) == "" {
		return true
	}
	enabled, err := s.learnChecker.IsSessionLearnEnabled(ctx, sessionID)
	if err != nil {
		if s.logger != nil {
			s.logger.WarnContext(ctx, "memory session learn lookup failed", "component", "memory", "error", err)
		}
		return false
	}
	return enabled
}

func (s *Service) UpdateRecallWindow(ttl time.Duration) error {
	if s == nil {
		return fault.New(ErrorCodeInvalidArgument, "memory service must not be nil")
	}
	if !ValidRecallWindow(ttl) {
		return fault.New(ErrorCodeInvalidArgument, "recall window must be 720h, 8760h, or 0s")
	}
	s.eventTTL.Store(int64(ttl))
	s.summaryTTL.Store(int64(ttl))
	return nil
}

func (s *Service) RecallWindow() time.Duration {
	if s == nil {
		return RecallWindow1Year
	}
	return time.Duration(s.eventTTL.Load())
}

func (s *SQLiteStore) PreviewRecallWindowPurge(ctx context.Context, ownerID string, ttl time.Duration, now time.Time) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return 0, fault.New(ErrorCodeInvalidArgument, "owner must not be empty")
	}
	if ttl < 0 {
		return 0, fault.New(ErrorCodeInvalidArgument, "recall window must not be negative")
	}
	if ttl == 0 {
		return 0, nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	cutoff := sqlite.FormatTime(now.UTC().Add(-ttl))
	var count int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM memory_document
		WHERE owner_id = ?
		  AND strftime('%Y-%m-%dT%H:%M:%fZ', created_at) <= strftime('%Y-%m-%dT%H:%M:%fZ', ?)
	`, ownerID, cutoff).Scan(&count)
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("preview recall window purge: %w", err))
	}
	return count, nil
}

type RecallWindowApplyResult struct {
	Updated int
	Purged  int
}

func (s *SQLiteStore) ApplyRecallWindow(ctx context.Context, ownerID string, ttl time.Duration, now time.Time, purgeExpired bool) (RecallWindowApplyResult, error) {
	if s == nil || s.db == nil {
		return RecallWindowApplyResult{}, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return RecallWindowApplyResult{}, fault.New(ErrorCodeInvalidArgument, "owner must not be empty")
	}
	if !ValidRecallWindow(ttl) {
		return RecallWindowApplyResult{}, fault.New(ErrorCodeInvalidArgument, "recall window must be 720h, 8760h, or 0s")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowUTC := now.UTC()
	var res RecallWindowApplyResult
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		if ttl == 0 {
			r, err := conn.ExecContext(txCtx, `UPDATE memory_document SET expires_at = NULL WHERE owner_id = ?`, ownerID)
			if err != nil {
				return sqlite.Classify(fmt.Errorf("clear memory_document expires_at: %w", err))
			}
			if n, nErr := r.RowsAffected(); nErr == nil {
				res.Updated = int(n)
			}
			return nil
		}

		type docRow struct {
			id        string
			createdAt time.Time
		}
		var docs []docRow
		if err := func() error {
			rows, err := conn.QueryContext(txCtx, `SELECT id, created_at FROM memory_document WHERE owner_id = ?`, ownerID)
			if err != nil {
				return sqlite.Classify(fmt.Errorf("list memory documents for recall window update: %w", err))
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var id, createdRaw string
				if sErr := rows.Scan(&id, &createdRaw); sErr != nil {
					return sqlite.Classify(fmt.Errorf("scan memory document created_at: %w", sErr))
				}
				ts, pErr := sqlite.ParseTime(createdRaw)
				if pErr != nil {
					return fmt.Errorf("parse memory document created_at: %w", pErr)
				}
				docs = append(docs, docRow{id: id, createdAt: ts.UTC()})
			}
			if err := rows.Err(); err != nil {
				return sqlite.Classify(fmt.Errorf("iterate memory documents for recall window update: %w", err))
			}
			return nil
		}(); err != nil {
			return err
		}

		var purgeIDs []string
		for i := range docs {
			exp := docs[i].createdAt.Add(ttl)
			if purgeExpired && !exp.After(nowUTC) {
				purgeIDs = append(purgeIDs, docs[i].id)
				continue
			}
			if _, err := conn.ExecContext(txCtx,
				`UPDATE memory_document SET expires_at = ? WHERE id = ?`,
				sqlite.FormatTime(exp), docs[i].id,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("update memory_document expires_at: %w", err))
			}
			res.Updated++
		}
		if len(purgeIDs) > 0 {
			for start := 0; start < len(purgeIDs); start += 250 {
				end := min(start+250, len(purgeIDs))
				batch := purgeIDs[start:end]
				placeholders := strings.Repeat("?,", len(batch))
				placeholders = placeholders[:len(placeholders)-1]
				args := make([]any, len(batch))
				for i, id := range batch {
					args[i] = id
				}
				delRes, delErr := conn.ExecContext(txCtx, `DELETE FROM memory_document WHERE id IN (`+placeholders+`)`, args...)
				if delErr != nil {
					return sqlite.Classify(fmt.Errorf("purge expired memory documents on recall window shrink: %w", delErr))
				}
				if n, nErr := delRes.RowsAffected(); nErr == nil {
					res.Purged += int(n)
				}
			}
		}
		return nil
	})
	return res, err
}

func (s *SQLiteStore) SearchOwnerDocumentsSafe(ctx context.Context, ownerID, rawQuery string, limit int, now time.Time) ([]StoredDocument, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "owner must not be empty")
	}
	parsed, ok := textsearch.BuildSafeFTS5Query(rawQuery)
	if !ok {
		return nil, fault.New(ErrorCodeInvalidArgument, "search query must be between 2 and 200 characters")
	}
	if limit <= 0 || limit > 50 {
		limit = 5
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	formattedNow := sqlite.FormatTime(now.UTC())
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT d.id, d.owner_id, d.session_id, d.kind, d.source_from_sequence, d.source_to_sequence,
		       d.content, d.trust_label, d.tainted, COALESCE(d.prompt_version, ''), COALESCE(d.model_protocol, ''),
		       COALESCE(d.model_name, ''), d.agent_id, d.created_at, d.expires_at
		FROM memory_document_fts
		JOIN memory_document d ON d.rowid = memory_document_fts.rowid
		WHERE memory_document_fts MATCH ?
		  AND d.owner_id = ?
		  AND (d.expires_at IS NULL OR strftime('%Y-%m-%dT%H:%M:%fZ', d.expires_at) > strftime('%Y-%m-%dT%H:%M:%fZ', ?))
		ORDER BY bm25(memory_document_fts), d.created_at DESC, d.id DESC
		LIMIT ?
	`, parsed.MatchExpr, ownerID, formattedNow, limit)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("search owner memory documents: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []StoredDocument
	for rows.Next() {
		doc, sErr := scanMemoryDocumentRow(rows)
		if sErr != nil {
			return nil, sErr
		}
		out = append(out, doc)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate owner memory documents: %w", err))
	}
	return out, nil
}

func scanMemoryDocumentRow(rows *sql.Rows) (StoredDocument, error) {
	var doc StoredDocument
	var tainted sql.NullInt64
	var createdRaw string
	var expiresRaw sql.NullString
	if err := rows.Scan(
		&doc.ID, &doc.OwnerID, &doc.SessionID, &doc.Kind, &doc.FromSequence, &doc.ToSequence,
		&doc.Content, &doc.TrustLabel, &tainted, &doc.PromptVersion, &doc.ModelProtocol,
		&doc.ModelName, &doc.AgentID, &createdRaw, &expiresRaw,
	); err != nil {
		return StoredDocument{}, sqlite.Classify(fmt.Errorf("scan memory document: %w", err))
	}
	if tainted.Valid {
		v := tainted.Int64 != 0
		doc.Tainted = &v
	}
	ts, err := sqlite.ParseTime(createdRaw)
	if err != nil {
		return StoredDocument{}, fmt.Errorf("parse memory document created_at: %w", err)
	}
	doc.CreatedAt = ts.UTC()
	if expiresRaw.Valid && strings.TrimSpace(expiresRaw.String) != "" {
		exp, pErr := sqlite.ParseTime(expiresRaw.String)
		if pErr != nil {
			return StoredDocument{}, fmt.Errorf("parse memory document expires_at: %w", pErr)
		}
		expUTC := exp.UTC()
		doc.ExpiresAt = &expUTC
	}
	return doc, nil
}

func (s *SQLiteStore) CountMatchingDocuments(ctx context.Context, ownerID, rawQuery string) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	parsed, ok := textsearch.BuildSafeFTS5Query(rawQuery)
	if !ok {
		return 0, nil
	}
	var count int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM memory_document_fts
		JOIN memory_document d ON d.rowid = memory_document_fts.rowid
		WHERE memory_document_fts MATCH ? AND d.owner_id = ?
	`, parsed.MatchExpr, strings.TrimSpace(ownerID)).Scan(&count)
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("count matching memory documents: %w", err))
	}
	return count, nil
}

func (s *SQLiteStore) DeleteMatchingDocuments(ctx context.Context, ownerID, rawQuery string) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	parsed, ok := textsearch.BuildSafeFTS5Query(rawQuery)
	if !ok {
		return nil, nil
	}
	var deletedIDs []string
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		if err := func() error {
			rows, err := conn.QueryContext(txCtx, `
				SELECT d.id
				FROM memory_document_fts
				JOIN memory_document d ON d.rowid = memory_document_fts.rowid
				WHERE memory_document_fts MATCH ? AND d.owner_id = ?
			`, parsed.MatchExpr, ownerID)
			if err != nil {
				return sqlite.Classify(fmt.Errorf("list matching memory documents for delete: %w", err))
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var id string
				if sErr := rows.Scan(&id); sErr != nil {
					return sqlite.Classify(fmt.Errorf("scan matching memory document id: %w", sErr))
				}
				deletedIDs = append(deletedIDs, id)
			}
			if err := rows.Err(); err != nil {
				return sqlite.Classify(fmt.Errorf("iterate matching memory document ids: %w", err))
			}
			return nil
		}(); err != nil {
			return err
		}
		if len(deletedIDs) == 0 {
			return nil
		}
		placeholders := strings.Repeat("?,", len(deletedIDs))
		placeholders = placeholders[:len(placeholders)-1]
		args := make([]any, 0, len(deletedIDs)+1)
		args = append(args, ownerID)
		for _, id := range deletedIDs {
			args = append(args, id)
		}
		if _, err := conn.ExecContext(txCtx,
			`DELETE FROM memory_document WHERE owner_id = ? AND id IN (`+placeholders+`)`,
			args...,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("delete matching memory documents: %w", err))
		}
		return nil
	})
	return deletedIDs, err
}

func (s *SQLiteStore) HardEraseOwnerDocuments(ctx context.Context, ownerID string) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return 0, fault.New(ErrorCodeInvalidArgument, "owner must not be empty")
	}
	deleted := 0
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		if _, err := conn.ExecContext(txCtx,
			`DELETE FROM memory_embedding WHERE document_id IN (SELECT id FROM memory_document WHERE owner_id = ?)`,
			ownerID,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("erase memory embeddings: %w", err))
		}
		res, err := conn.ExecContext(txCtx, `DELETE FROM memory_document WHERE owner_id = ?`, ownerID)
		if err != nil {
			return sqlite.Classify(fmt.Errorf("erase memory documents: %w", err))
		}
		if n, nErr := res.RowsAffected(); nErr == nil {
			deleted = int(n)
		}
		if _, err := conn.ExecContext(txCtx, `INSERT INTO memory_document_fts(memory_document_fts) VALUES ('rebuild')`); err != nil {
			return sqlite.Classify(fmt.Errorf("rebuild memory_document_fts: %w", err))
		}
		return nil
	})
	return deleted, err
}

func (s *SQLiteStore) GetDocumentsByIDs(ctx context.Context, ownerID string, ids []string) ([]StoredDocument, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if len(ids) == 0 {
		return nil, nil
	}
	placeholders := strings.Repeat("?,", len(ids))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, 0, len(ids)+1)
	args = append(args, strings.TrimSpace(ownerID))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, owner_id, session_id, kind, source_from_sequence, source_to_sequence,
		       content, trust_label, tainted, COALESCE(prompt_version, ''), COALESCE(model_protocol, ''),
		       COALESCE(model_name, ''), agent_id, created_at, expires_at
		FROM memory_document
		WHERE owner_id = ? AND id IN (`+placeholders+`)
	`, args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("get memory documents by ids: %w", err))
	}
	defer func() { _ = rows.Close() }()
	byID := make(map[string]StoredDocument, len(ids))
	for rows.Next() {
		doc, sErr := scanMemoryDocumentRow(rows)
		if sErr != nil {
			return nil, sErr
		}
		byID[doc.ID] = doc
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate memory documents by ids: %w", err))
	}
	out := make([]StoredDocument, 0, len(byID))
	for _, id := range ids {
		if d, ok := byID[id]; ok {
			out = append(out, d)
		}
	}
	return out, nil
}
