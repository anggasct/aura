package knowledge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/textsearch"
)

const MaxBatchUploadFiles = 50

type sourceStateRecorder interface {
	RecordSourceState(ctx context.Context, collection, uri, label, folderID, artifactID, state, skipReason string, at time.Time) (string, error)
}

func (w *folderWalkState) recordSkippedSource(ctx context.Context, uri, label, state, reason string) {
	if w == nil || w.service == nil || w.service.store == nil {
		return
	}
	rec, ok := w.service.store.(sourceStateRecorder)
	if !ok {
		return
	}
	_, _ = rec.RecordSourceState(ctx, w.folder.Collection, uri, label, w.folder.ID, "", state, reason, w.service.now().UTC())
}

func (i *SQLiteIndex) IsDefaultOnDemandCollection(ctx context.Context, collection string) (bool, error) {
	if i == nil || i.db == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "knowledge index database must not be nil")
	}
	var isDefault int
	var mode string
	err := sqlite.Conn(ctx, i.db).QueryRowContext(ctx,
		`SELECT is_default, context_mode FROM kb_collection WHERE id = ?`,
		strings.TrimSpace(collection),
	).Scan(&isDefault, &mode)
	if errors.Is(err, sql.ErrNoRows) {
		return collection == DefaultCollectionID, nil
	}
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("check collection context mode: %w", err))
	}
	return isDefault == 1 && mode == ContextModeOnDemand, nil
}

func (s *SQLiteStore) ListSourcesAll(ctx context.Context, collection string) ([]SourceRecord, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT `+selectSourceColumns+` FROM kb_source s WHERE s.collection = ? ORDER BY s.ingested_at DESC, s.uri ASC`, collection)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list all knowledge sources: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []SourceRecord
	for rows.Next() {
		source, err := scanSource(rows)
		if err != nil {
			return nil, fmt.Errorf("scan knowledge source: %w", err)
		}
		out = append(out, source)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate all knowledge sources: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) ListAllCollections(ctx context.Context) ([]CollectionSummary, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT c.id, c.generation, c.created_at, c.trust, c.trusted_at, c.is_default, c.context_mode, coalesce(c.embedding_fingerprint, ''),
		        count(DISTINCT s.id), count(k.id)
		 FROM kb_collection c
		 LEFT JOIN kb_source s ON s.collection = c.id
		 LEFT JOIN kb_chunk k ON k.source_id = s.id
		 GROUP BY c.id, c.generation, c.created_at, c.trust, c.trusted_at, c.is_default, c.context_mode, c.embedding_fingerprint
		 ORDER BY c.is_default DESC, c.id ASC`)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list all knowledge collections: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []CollectionSummary
	for rows.Next() {
		var summary CollectionSummary
		var created string
		var trustedAt sql.NullString
		var isDefault int
		if err := rows.Scan(&summary.ID, &summary.Generation, &created, &summary.Trust, &trustedAt, &isDefault, &summary.ContextMode, &summary.EmbeddingFingerprint, &summary.Sources, &summary.Chunks); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan knowledge collection: %w", err))
		}
		summary.IsDefault = isDefault != 0
		if summary.CreatedAt, err = sqlite.ParseTime(created); err != nil {
			return nil, fmt.Errorf("parse knowledge collection time: %w", err)
		}
		if parsed, ok, err := parseOptionalTime(trustedAt); err != nil {
			return nil, fmt.Errorf("parse knowledge collection trust time: %w", err)
		} else if ok {
			summary.TrustedAt = &parsed
		}
		out = append(out, summary)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate all knowledge collections: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) RecordSourceState(ctx context.Context, collection, uri, label, folderID, artifactID, state, skipReason string, at time.Time) (string, error) {
	if s == nil || s.db == nil {
		return "", fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if collection == "" || uri == "" || label == "" {
		return "", Errorf(ErrorCodeInvalidArgument, "collection, uri, and label are required")
	}
	switch state {
	case SourceStatePending, SourceStateIngesting, SourceStateReady, SourceStateSkipped, SourceStateError:
	default:
		return "", Errorf(ErrorCodeInvalidArgument, "invalid source state")
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	stamp := sqlite.FormatTime(at.UTC())
	var sourceID string
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		if _, err := conn.ExecContext(txCtx,
			`INSERT INTO kb_collection (id, generation, created_at) VALUES (?, 0, ?) ON CONFLICT(id) DO NOTHING`,
			collection, stamp); err != nil {
			return sqlite.Classify(fmt.Errorf("ensure knowledge collection for source state: %w", err))
		}
		var existingID string
		qErr := conn.QueryRowContext(txCtx,
			`SELECT id FROM kb_source WHERE collection = ? AND uri = ?`,
			collection, uri,
		).Scan(&existingID)
		if errors.Is(qErr, sql.ErrNoRows) {
			sourceID = newKBID("kbs_")
			emptySHA := sha256.Sum256([]byte(uri))
			if _, err := conn.ExecContext(txCtx, `
				INSERT INTO kb_source (
					id, collection, kind, uri, label, content_sha256, ingest_version, ingested_at,
					folder_id, state, skip_reason, artifact_id
				) VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?)
			`, sourceID, collection, SourceKindFile, uri, label, hex.EncodeToString(emptySHA[:]), stamp,
				nullText(folderID), state, skipReason, artifactID); err != nil {
				return sqlite.Classify(fmt.Errorf("insert knowledge source state: %w", err))
			}
			return nil
		}
		if qErr != nil {
			return sqlite.Classify(fmt.Errorf("lookup knowledge source state: %w", qErr))
		}
		sourceID = existingID
		if _, err := conn.ExecContext(txCtx, `
			UPDATE kb_source
			SET label = ?, ingested_at = ?, state = ?, skip_reason = ?,
			    artifact_id = CASE WHEN ? <> '' THEN ? ELSE artifact_id END
			WHERE id = ?
		`, label, stamp, state, skipReason, artifactID, artifactID, sourceID); err != nil {
			return sqlite.Classify(fmt.Errorf("update knowledge source state: %w", err))
		}
		return nil
	})
	return sourceID, err
}

func (s *SQLiteStore) DeleteSourceByID(ctx context.Context, collection, sourceID string) (RemoveOutcome, error) {
	if s == nil || s.db == nil {
		return RemoveOutcome{}, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	collection = strings.TrimSpace(collection)
	sourceID = strings.TrimSpace(sourceID)
	if collection == "" || sourceID == "" {
		return RemoveOutcome{}, Errorf(ErrorCodeInvalidArgument, "collection and source id are required")
	}
	var outcome RemoveOutcome
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var chunks int
		if err := conn.QueryRowContext(txCtx,
			`SELECT (SELECT count(*) FROM kb_chunk k WHERE k.source_id = s.id)
			 FROM kb_source s WHERE s.collection = ? AND s.id = ?`,
			collection, sourceID,
		).Scan(&chunks); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return Errorf(ErrorCodeSourceNotFound, "knowledge source does not exist")
			}
			return sqlite.Classify(fmt.Errorf("lookup knowledge source by id: %w", err))
		}
		if _, err := conn.ExecContext(txCtx, `DELETE FROM kb_source WHERE id = ? AND collection = ?`, sourceID, collection); err != nil {
			return sqlite.Classify(fmt.Errorf("delete knowledge source by id: %w", err))
		}
		if _, err := conn.ExecContext(txCtx, `UPDATE kb_collection SET generation = generation + 1 WHERE id = ?`, collection); err != nil {
			return sqlite.Classify(fmt.Errorf("bump knowledge collection generation: %w", err))
		}
		outcome = RemoveOutcome{SourceID: sourceID, Chunks: chunks}
		return nil
	})
	return outcome, err
}

func (s *SQLiteStore) DeleteCollection(ctx context.Context, collection string) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	collection = strings.TrimSpace(collection)
	if collection == "" {
		return 0, Errorf(ErrorCodeInvalidArgument, "collection is required")
	}
	deletedSources := 0
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var isDefault int
		err := conn.QueryRowContext(txCtx, `SELECT is_default FROM kb_collection WHERE id = ?`, collection).Scan(&isDefault)
		if errors.Is(err, sql.ErrNoRows) {
			return Errorf(ErrorCodeSourceNotFound, "knowledge collection does not exist")
		}
		if err != nil {
			return sqlite.Classify(fmt.Errorf("lookup knowledge collection for delete: %w", err))
		}
		res, err := conn.ExecContext(txCtx, `DELETE FROM kb_source WHERE collection = ?`, collection)
		if err != nil {
			return sqlite.Classify(fmt.Errorf("delete knowledge collection sources: %w", err))
		}
		if n, nErr := res.RowsAffected(); nErr == nil {
			deletedSources = int(n)
		}
		if _, err := conn.ExecContext(txCtx, `DELETE FROM kb_folder WHERE collection = ?`, collection); err != nil {
			return sqlite.Classify(fmt.Errorf("delete knowledge collection folders: %w", err))
		}
		if isDefault == 0 {
			if _, err := conn.ExecContext(txCtx, `DELETE FROM kb_collection WHERE id = ?`, collection); err != nil {
				return sqlite.Classify(fmt.Errorf("delete knowledge collection: %w", err))
			}
		} else {
			if _, err := conn.ExecContext(txCtx,
				`UPDATE kb_collection SET trust = ?, trusted_at = NULL, embedding_fingerprint = NULL, generation = generation + 1 WHERE id = ?`,
				TrustUntrusted, collection,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("reset default knowledge collection: %w", err))
			}
		}
		return nil
	})
	return deletedSources, err
}

func (s *SQLiteStore) SearchChunksSafe(ctx context.Context, rawQuery string, limit int) ([]Hit, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	parsed, ok := textsearch.BuildSafeFTS5Query(rawQuery)
	if !ok {
		return nil, Errorf(ErrorCodeInvalidArgument, "search query must be between 2 and 200 characters")
	}
	if limit <= 0 || limit > 50 {
		limit = 5
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT k.id, k.source_id, s.collection, s.label, coalesce(k.heading, ''),
		       k.ordinal, (SELECT count(*) FROM kb_chunk tc WHERE tc.source_id = k.source_id),
		       s.ingested_at, k.content, bm25(kb_chunk_fts),
		       CASE WHEN c.trust = 'trusted' AND s.vouched_sha256 IS NOT NULL AND s.vouched_sha256 = s.content_sha256 THEN 1 ELSE 0 END
		FROM kb_chunk_fts
		JOIN kb_chunk k ON k.rowid = kb_chunk_fts.rowid
		JOIN kb_source s ON s.id = k.source_id
		JOIN kb_collection c ON c.id = s.collection
		WHERE kb_chunk_fts MATCH ? AND coalesce(s.state, 'ready') = 'ready'
		ORDER BY bm25(kb_chunk_fts), s.ingested_at DESC, k.id ASC
		LIMIT ?
	`, parsed.MatchExpr, limit)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("search kb_chunk_fts: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []Hit
	for rows.Next() {
		var h Hit
		var trusted int
		if sErr := rows.Scan(
			&h.ChunkID, &h.SourceID, &h.Collection, &h.Label, &h.Heading,
			&h.Ordinal, &h.TotalChunks, &h.IngestedAt, &h.Content, &h.Score, &trusted,
		); sErr != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan kb chunk search hit: %w", sErr))
		}
		h.Trusted = trusted != 0
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate kb chunk search hits: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) GetChunksByIDs(ctx context.Context, ids []string) ([]Hit, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if len(ids) == 0 {
		return nil, nil
	}
	placeholders := strings.Repeat("?,", len(ids))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT k.id, k.source_id, s.collection, s.label, coalesce(k.heading, ''),
		       k.ordinal, (SELECT count(*) FROM kb_chunk tc WHERE tc.source_id = k.source_id),
		       s.ingested_at, k.content,
		       CASE WHEN c.trust = 'trusted' AND s.vouched_sha256 IS NOT NULL AND s.vouched_sha256 = s.content_sha256 THEN 1 ELSE 0 END
		FROM kb_chunk k
		JOIN kb_source s ON s.id = k.source_id
		JOIN kb_collection c ON c.id = s.collection
		WHERE k.id IN (`+placeholders+`)
	`, args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("get kb chunks by ids: %w", err))
	}
	defer func() { _ = rows.Close() }()
	byID := make(map[string]Hit, len(ids))
	for rows.Next() {
		var h Hit
		var trusted int
		if sErr := rows.Scan(
			&h.ChunkID, &h.SourceID, &h.Collection, &h.Label, &h.Heading,
			&h.Ordinal, &h.TotalChunks, &h.IngestedAt, &h.Content, &trusted,
		); sErr != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan kb chunk by id: %w", sErr))
		}
		h.Trusted = trusted != 0
		byID[h.ChunkID] = h
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate kb chunks by ids: %w", err))
	}
	out := make([]Hit, 0, len(byID))
	for _, id := range ids {
		if h, ok := byID[id]; ok {
			out = append(out, h)
		}
	}
	return out, nil
}

func IsSupportedUploadType(filename, contentType string) (string, bool) {
	ext := strings.ToLower(strings.TrimSpace(path.Ext(filename)))
	switch ext {
	case ".md", ".markdown", ".txt", ".html", ".htm", ".pdf", ".docx", ".csv":
		return "", true
	}
	ct := strings.ToLower(strings.TrimSpace(contentType))
	switch ct {
	case "text/markdown", "text/plain", "text/html", "application/pdf",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document", "text/csv":
		return "", true
	}
	if ext == "" {
		return "unsupported file type; upload Markdown, text, HTML, PDF, Word (.docx), or CSV", false
	}
	return fmt.Sprintf("unsupported file type %s; upload Markdown, text, HTML, PDF, Word (.docx), or CSV", ext), false
}

func (s *Service) IngestUploadedArtifact(ctx context.Context, collection, artifactID, filename string, data []byte) (SourceRecord, error) {
	if err := requireCollection(collection); err != nil {
		return SourceRecord{}, err
	}
	uri := "artifact://" + strings.TrimSpace(artifactID) + "/" + path.Base(strings.TrimSpace(filename))
	label := path.Base(strings.TrimSpace(filename))
	if label == "" || label == "." || label == "/" {
		label = artifactID
	}
	now := s.now().UTC()
	rec, hasRecorder := s.store.(sourceStateRecorder)
	if hasRecorder {
		_, _ = rec.RecordSourceState(ctx, collection, uri, label, "", artifactID, SourceStateIngesting, "", now)
	}
	prepared, err := s.PrepareStream(ctx, collection, &Stream{
		URI:    uri,
		Name:   label,
		Label:  label,
		Size:   int64(len(data)),
		Reader: bytes.NewReader(data),
	})
	if err != nil {
		code := reasonCode(err)
		state := SourceStateError
		if fault.HasCode(err, ErrorCodeSourceUnsupported) || fault.HasCode(err, ErrorCodeSecretInvalid) || fault.HasCode(err, ErrorCodeSourceTooLarge) || fault.HasCode(err, ErrorCodeSourceNotUTF8) || fault.HasCode(err, ErrorCodeSourceNotRegular) {
			state = SourceStateSkipped
		}
		if hasRecorder {
			srcID, rErr := rec.RecordSourceState(ctx, collection, uri, label, "", artifactID, state, code, s.now().UTC())
			if rErr == nil {
				return SourceRecord{
					ID:         srcID,
					Collection: collection,
					Kind:       SourceKindFile,
					URI:        uri,
					Label:      label,
					State:      state,
					SkipReason: code,
					ArtifactID: artifactID,
					IngestedAt: s.now().UTC(),
				}, nil
			}
		}
		return SourceRecord{}, err
	}
	prepared.artifactID = artifactID
	written, err := s.Write(ctx, ActionAdd, prepared)
	if err != nil {
		if hasRecorder {
			_, _ = rec.RecordSourceState(ctx, collection, uri, label, "", artifactID, SourceStateError, reasonCode(err), s.now().UTC())
		}
		return SourceRecord{}, err
	}
	src, found, gErr := s.store.GetSource(ctx, collection, uri)
	if gErr == nil && found {
		return src, nil
	}
	return SourceRecord{
		ID:         written.SourceID,
		Collection: collection,
		Kind:       SourceKindFile,
		URI:        uri,
		Label:      label,
		Chunks:     written.Chunks,
		State:      SourceStateReady,
		ArtifactID: artifactID,
		IngestedAt: s.now().UTC(),
	}, nil
}

func (s *Service) EmbeddingSettingsSnapshot() *EmbeddingSettings {
	if s == nil {
		return nil
	}
	return s.embedding
}
