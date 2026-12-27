package knowledge

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type CloneSourceSpec struct {
	Collection string
	URI        string
}

type ClonedDocument struct {
	SourceCollection string
	URI              string
	Label            string
	Kind             string
	ContentSHA256    string
	Chunks           int
	EmbeddingsCopied int
}

type CloneOutcome struct {
	Collection       string
	CopiedSources    int
	CopiedChunks     int
	CopiedEmbeddings int
	Documents        []ClonedDocument
}

type Passage struct {
	Collection string
	SourceID   string
	URI        string
	Label      string
	Heading    string
	Ordinal    int
	Content    string
}

func (s *SQLiteStore) CloneCollectionSources(ctx context.Context, dstCollection, prevCollection string, specs []CloneSourceSpec, now time.Time) (CloneOutcome, error) {
	if s == nil || s.db == nil {
		return CloneOutcome{}, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if err := requireCollection(dstCollection); err != nil {
		return CloneOutcome{}, err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	stamp := sqlite.FormatTime(now.UTC())
	out := CloneOutcome{Collection: dstCollection}

	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		restore, sdErr := enableSecureDelete(txCtx, conn)
		if sdErr != nil {
			return sdErr
		}
		defer restore()

		var inheritFP sql.NullString
		if prevCollection != "" {
			_ = conn.QueryRowContext(txCtx, `SELECT embedding_fingerprint FROM kb_collection WHERE id = ?`, prevCollection).Scan(&inheritFP)
		}
		if !inheritFP.Valid {
			for i := range specs {
				if specs[i].Collection == "" {
					continue
				}
				if qErr := conn.QueryRowContext(txCtx, `SELECT embedding_fingerprint FROM kb_collection WHERE id = ?`, specs[i].Collection).Scan(&inheritFP); qErr == nil && inheritFP.Valid {
					break
				}
			}
		}

		if _, err := conn.ExecContext(txCtx, `
			INSERT INTO kb_collection (id, generation, created_at, embedding_fingerprint)
			VALUES (?, 0, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				embedding_fingerprint = COALESCE(excluded.embedding_fingerprint, kb_collection.embedding_fingerprint)`,
			dstCollection, stamp, inheritFP,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("ensure destination collection: %w", err))
		}

		if _, err := conn.ExecContext(txCtx, `DELETE FROM kb_source WHERE collection = ?`, dstCollection); err != nil {
			return sqlite.Classify(fmt.Errorf("clear destination collection sources: %w", err))
		}

		scope := ScopeToken(dstCollection)
		seenURI := make(map[string]struct{}, len(specs))
		for i := range specs {
			spec := specs[i]
			if spec.Collection == "" || spec.URI == "" {
				continue
			}
			if _, dup := seenURI[spec.URI]; dup {
				continue
			}
			seenURI[spec.URI] = struct{}{}

			src, found, lErr := lookupSourceTx(txCtx, conn, spec.Collection, spec.URI)
			if lErr != nil {
				return lErr
			}
			if !found && prevCollection != "" {
				src, found, lErr = lookupSourceTx(txCtx, conn, prevCollection, spec.URI)
				if lErr != nil {
					return lErr
				}
			}
			if !found {
				continue
			}

			donorSourceID := src.ID
			if prevCollection != "" && prevCollection != src.Collection {
				if prevSrc, prevFound, pErr := lookupSourceTx(txCtx, conn, prevCollection, spec.URI); pErr == nil && prevFound && prevSrc.ContentSHA256 == src.ContentSHA256 {
					donorSourceID = prevSrc.ID
				}
			}

			newSourceID := newKBID("kbs_")
			if _, err := conn.ExecContext(txCtx, `
				INSERT INTO kb_source (id, collection, kind, uri, label, content_sha256, ingest_version, ingested_at, state, skip_reason, artifact_id)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'ready', '', ?)`,
				newSourceID, dstCollection, src.Kind, src.URI, src.Label, src.ContentSHA256, src.IngestVersion, stamp, src.ArtifactID,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("clone source into %s: %w", dstCollection, err))
			}

			chunks, cErr := loadSourceChunksWithEmbeddings(txCtx, conn, donorSourceID, src.ID)
			if cErr != nil {
				return cErr
			}
			embCopied := 0
			for j := range chunks {
				ch := &chunks[j]
				res, iErr := conn.ExecContext(txCtx, `
					INSERT INTO kb_chunk (id, source_id, ordinal, heading, content, scope, content_sha256)
					VALUES (?, ?, ?, ?, ?, ?, ?)`,
					newKBID("kbc_"), newSourceID, ch.ordinal, nullText(ch.heading), ch.content, scope, ch.sha256,
				)
				if iErr != nil {
					return sqlite.Classify(fmt.Errorf("clone chunk into %s: %w", dstCollection, iErr))
				}
				newRowID, rErr := res.LastInsertId()
				if rErr != nil {
					return sqlite.Classify(fmt.Errorf("read cloned chunk rowid: %w", rErr))
				}
				if ch.hasEmbedding && len(ch.vector) > 0 {
					if _, eErr := conn.ExecContext(txCtx, `
						INSERT INTO kb_embedding (chunk_rowid, fingerprint, content_sha256, vector)
						VALUES (?, ?, ?, ?)`,
						newRowID, ch.embeddingFingerprint, ch.sha256, ch.vector,
					); eErr != nil {
						return sqlite.Classify(fmt.Errorf("clone chunk embedding into %s: %w", dstCollection, eErr))
					}
					embCopied++
				}
			}

			out.CopiedSources++
			out.CopiedChunks += len(chunks)
			out.CopiedEmbeddings += embCopied
			out.Documents = append(out.Documents, ClonedDocument{
				SourceCollection: spec.Collection,
				URI:              src.URI,
				Label:            src.Label,
				Kind:             src.Kind,
				ContentSHA256:    src.ContentSHA256,
				Chunks:           len(chunks),
				EmbeddingsCopied: embCopied,
			})
		}

		if _, err := conn.ExecContext(txCtx, `UPDATE kb_collection SET generation = generation + 1 WHERE id = ?`, dstCollection); err != nil {
			return sqlite.Classify(fmt.Errorf("advance cloned collection generation: %w", err))
		}
		return nil
	})
	if err != nil {
		return CloneOutcome{}, err
	}
	return out, nil
}

type clonedChunkRow struct {
	ordinal              int
	heading              string
	content              string
	sha256               string
	hasEmbedding         bool
	embeddingFingerprint string
	vector               []byte
}

func lookupSourceTx(ctx context.Context, conn sqlite.Querier, collection, uri string) (SourceRecord, bool, error) {
	source, err := scanSource(conn.QueryRowContext(ctx,
		`SELECT `+selectSourceColumns+` FROM kb_source s WHERE s.collection = ? AND s.uri = ?`, collection, uri))
	if errors.Is(err, sql.ErrNoRows) {
		return SourceRecord{}, false, nil
	}
	if err != nil {
		return SourceRecord{}, false, sqlite.Classify(fmt.Errorf("lookup source for clone: %w", err))
	}
	return source, true, nil
}

func loadSourceChunksWithEmbeddings(ctx context.Context, conn sqlite.Querier, primarySourceID, fallbackSourceID string) ([]clonedChunkRow, error) {
	load := func(sourceID string) ([]clonedChunkRow, error) {
		rows, err := conn.QueryContext(ctx, `
			SELECT c.ordinal, coalesce(c.heading, ''), c.content, c.content_sha256,
			       coalesce(e.fingerprint, ''), e.vector
			FROM kb_chunk c
			LEFT JOIN kb_embedding e ON e.chunk_rowid = c.rowid AND e.content_sha256 = c.content_sha256
			WHERE c.source_id = ?
			ORDER BY c.ordinal ASC`, sourceID)
		if err != nil {
			return nil, sqlite.Classify(fmt.Errorf("read chunks for clone: %w", err))
		}
		defer func() { _ = rows.Close() }()
		var out []clonedChunkRow
		for rows.Next() {
			var row clonedChunkRow
			var vec []byte
			if err := rows.Scan(&row.ordinal, &row.heading, &row.content, &row.sha256, &row.embeddingFingerprint, &vec); err != nil {
				return nil, sqlite.Classify(fmt.Errorf("scan chunk for clone: %w", err))
			}
			if row.embeddingFingerprint != "" && len(vec) > 0 {
				row.hasEmbedding = true
				row.vector = vec
			}
			out = append(out, row)
		}
		if err := rows.Err(); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("iterate chunks for clone: %w", err))
		}
		return out, nil
	}
	primary, err := load(primarySourceID)
	if err != nil {
		return nil, err
	}
	if len(primary) > 0 || fallbackSourceID == "" || fallbackSourceID == primarySourceID {
		return primary, nil
	}
	return load(fallbackSourceID)
}

func (s *SQLiteStore) DeleteSourceAcrossCollections(ctx context.Context, collections []string, uri, label string) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	trimmedURI := strings.TrimSpace(uri)
	trimmedLabel := strings.TrimSpace(label)
	if len(collections) == 0 || (trimmedURI == "" && trimmedLabel == "") {
		return 0, nil
	}
	deletedTotal := 0
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		restore, sdErr := enableSecureDelete(txCtx, conn)
		if sdErr != nil {
			return sdErr
		}
		defer restore()
		for _, col := range collections {
			col = strings.TrimSpace(col)
			if col == "" {
				continue
			}
			var res sql.Result
			var dErr error
			switch {
			case trimmedURI != "" && trimmedLabel != "":
				res, dErr = conn.ExecContext(txCtx,
					`DELETE FROM kb_source WHERE collection = ? AND (uri = ? OR label = ?)`,
					col, trimmedURI, trimmedLabel,
				)
			case trimmedURI != "":
				res, dErr = conn.ExecContext(txCtx,
					`DELETE FROM kb_source WHERE collection = ? AND uri = ?`,
					col, trimmedURI,
				)
			default:
				res, dErr = conn.ExecContext(txCtx,
					`DELETE FROM kb_source WHERE collection = ? AND label = ?`,
					col, trimmedLabel,
				)
			}
			if dErr != nil {
				return sqlite.Classify(fmt.Errorf("delete source across collections: %w", dErr))
			}
			n, rErr := res.RowsAffected()
			if rErr != nil {
				return sqlite.Classify(fmt.Errorf("count deleted sources: %w", rErr))
			}
			if n > 0 {
				deletedTotal += int(n)
				if _, uErr := conn.ExecContext(txCtx, `UPDATE kb_collection SET generation = generation + 1 WHERE id = ?`, col); uErr != nil {
					return sqlite.Classify(fmt.Errorf("advance collection generation: %w", uErr))
				}
			}
		}
		return nil
	})
	return deletedTotal, err
}

func (s *SQLiteStore) DropVersionCollection(ctx context.Context, collection string) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if err := requireCollection(collection); err != nil {
		return 0, err
	}
	deletedSources := 0
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		restore, sdErr := enableSecureDelete(txCtx, conn)
		if sdErr != nil {
			return sdErr
		}
		defer restore()
		res, dErr := conn.ExecContext(txCtx, `DELETE FROM kb_source WHERE collection = ?`, collection)
		if dErr != nil {
			return sqlite.Classify(fmt.Errorf("delete collection sources: %w", dErr))
		}
		n, rErr := res.RowsAffected()
		if rErr != nil {
			return sqlite.Classify(fmt.Errorf("count deleted collection sources: %w", rErr))
		}
		deletedSources = int(n)
		if _, cErr := conn.ExecContext(txCtx, `DELETE FROM kb_collection WHERE id = ?`, collection); cErr != nil {
			return sqlite.Classify(fmt.Errorf("delete collection: %w", cErr))
		}
		return nil
	})
	return deletedSources, err
}

func (s *SQLiteStore) ReadCollectionPassages(ctx context.Context, collection string, limit int) ([]Passage, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if err := requireCollection(collection); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 64
	}
	return s.ReadCollectionPassagesPage(ctx, collection, "", -1, limit)
}

func (s *SQLiteStore) ReadCollectionPassagesPage(ctx context.Context, collection, afterURI string, afterOrdinal, limit int) ([]Passage, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if err := requireCollection(collection); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 256
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT s.collection, s.id, s.uri, s.label, coalesce(c.heading, ''), c.ordinal, c.content
		FROM kb_chunk c
		JOIN kb_source s ON s.id = c.source_id
		WHERE s.collection = ?
		  AND coalesce(s.state, 'ready') = 'ready'
		  AND (s.uri > ? OR (s.uri = ? AND c.ordinal > ?))
		ORDER BY s.uri ASC, c.ordinal ASC
		LIMIT ?`, collection, afterURI, afterURI, afterOrdinal, limit)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("read collection passages page: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []Passage
	for rows.Next() {
		var p Passage
		if err := rows.Scan(&p.Collection, &p.SourceID, &p.URI, &p.Label, &p.Heading, &p.Ordinal, &p.Content); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan collection passage: %w", err))
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate collection passages: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) ReadSourcePassages(ctx context.Context, collection, uri string) ([]Passage, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if err := requireCollection(collection); err != nil {
		return nil, err
	}
	trimmedURI := strings.TrimSpace(uri)
	if trimmedURI == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "source uri must not be empty")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT s.collection, s.id, s.uri, s.label, coalesce(c.heading, ''), c.ordinal, c.content
		FROM kb_chunk c
		JOIN kb_source s ON s.id = c.source_id
		WHERE s.collection = ? AND s.uri = ? AND coalesce(s.state, 'ready') = 'ready'
		ORDER BY c.ordinal ASC`, collection, trimmedURI)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("read source passages: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []Passage
	for rows.Next() {
		var p Passage
		if err := rows.Scan(&p.Collection, &p.SourceID, &p.URI, &p.Label, &p.Heading, &p.Ordinal, &p.Content); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan source passage: %w", err))
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate source passages: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) UpsertInlineTextDocument(ctx context.Context, collection, uri, label, text string, now time.Time) (WriteResult, error) {
	if s == nil || s.db == nil {
		return WriteResult{}, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if err := requireCollection(collection); err != nil {
		return WriteResult{}, err
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return WriteResult{}, Errorf(ErrorCodeSourceUnsupported, "document text must not be empty")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	chunks, exceeded := SplitChunks(label, trimmed, MaxChunksPerSource)
	if exceeded {
		return WriteResult{}, Errorf(ErrorCodeCapExceeded, "document exceeds chunk cap")
	}
	if len(chunks) == 0 {
		return WriteResult{}, Errorf(ErrorCodeSourceUnsupported, "document has no indexable content")
	}
	sum := sha256.Sum256([]byte(trimmed))
	return s.ReplaceSource(ctx, &SourceWrite{
		Collection:    collection,
		Kind:          SourceKindFile,
		URI:           uri,
		Label:         label,
		ContentSHA256: hex.EncodeToString(sum[:]),
		IngestVersion: IngestVersion,
		IngestedAt:    now.UTC(),
		Chunks:        chunks,
		CollectionCap: MaxChunksPerCollection,
		TotalCap:      MaxChunksTotal,
		State:         SourceStateReady,
	})
}
