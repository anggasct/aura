package knowledge

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	MaxSearchCollections = 64
	MaxSearchTerms       = 16
	MaxSearchDepth       = 200
)

type SQLiteIndex struct {
	db *sql.DB
}

var (
	_ Index           = (*SQLiteIndex)(nil)
	_ FilteredIndex   = (*SQLiteIndex)(nil)
	_ StructuredIndex = (*SQLiteIndex)(nil)
)

func NewSQLiteIndex(db *sql.DB) (*SQLiteIndex, error) {
	if db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	return &SQLiteIndex{db: db}, nil
}

func validateSearchCollections(collections []string) error {
	if len(collections) == 0 || len(collections) > MaxSearchCollections {
		return Errorf(ErrorCodeInvalidArgument, "knowledge search needs between 1 and %d collections", MaxSearchCollections)
	}
	for _, collection := range collections {
		if collection == "" {
			return Errorf(ErrorCodeInvalidArgument, "knowledge collection must not be empty")
		}
	}
	return nil
}

func quoteFTSTerm(term string) string {
	return `"` + strings.ReplaceAll(term, `"`, `""`) + `"`
}

func kbScopeFilter(collections []string) string {
	scopes := make([]string, 0, len(collections))
	for _, collection := range collections {
		scopes = append(scopes, quoteFTSTerm(ScopeToken(collection)))
	}
	return "scope:(" + strings.Join(scopes, " OR ") + ")"
}

func kbMatch(collections, terms []string) string {
	quoted := make([]string, 0, len(terms))
	for _, term := range terms {
		quoted = append(quoted, quoteFTSTerm(term))
	}
	return kbScopeFilter(collections) + " AND {content heading}:(" + strings.Join(quoted, " OR ") + ")"
}

func placeholders(count int) string {
	return strings.TrimSuffix(strings.Repeat("?,", count), ",")
}

func stringArgs(values []string) []any {
	args := make([]any, 0, len(values))
	for _, value := range values {
		args = append(args, value)
	}
	return args
}

func (s *SQLiteIndex) ScopeChunks(ctx context.Context, collections []string) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if err := validateSearchCollections(collections); err != nil {
		return 0, err
	}
	var count int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT count(*) FROM kb_source s JOIN kb_chunk c ON c.source_id = s.id WHERE s.collection IN (`+placeholders(len(collections))+`)`,
		stringArgs(collections)...).Scan(&count)
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("count knowledge scope: %w", err))
	}
	return count, nil
}

func (s *SQLiteIndex) TermFrequency(ctx context.Context, collections []string, term string, limit int) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if err := validateSearchCollections(collections); err != nil {
		return 0, err
	}
	if term == "" || limit <= 0 {
		return 0, Errorf(ErrorCodeInvalidArgument, "knowledge term and limit are required")
	}
	var count int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT count(*) FROM (SELECT 1 FROM kb_chunk_fts WHERE kb_chunk_fts MATCH ? LIMIT ?)`,
		kbScopeFilter(collections)+" AND {content heading}:"+quoteFTSTerm(term), limit).Scan(&count)
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("count knowledge term: %w", err))
	}
	return count, nil
}

func (s *SQLiteIndex) Search(ctx context.Context, collections, terms []string, depth int) ([]Hit, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if err := validateSearchCollections(collections); err != nil {
		return nil, err
	}
	if len(terms) == 0 || len(terms) > MaxSearchTerms || depth <= 0 || depth > MaxSearchDepth {
		return nil, Errorf(ErrorCodeInvalidArgument, "knowledge search needs 1 to %d terms and a depth up to %d", MaxSearchTerms, MaxSearchDepth)
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`WITH ranked AS (
		   SELECT rowid AS rid, bm25(kb_chunk_fts, 1.0, 1.0, 0.0) AS score
		   FROM kb_chunk_fts WHERE kb_chunk_fts MATCH ? ORDER BY score LIMIT ?
		 )
		 SELECT k.id, k.source_id, s.collection, s.uri, s.label, coalesce(k.heading, ''), k.ordinal,
		        (SELECT count(*) FROM kb_chunk tc WHERE tc.source_id = k.source_id),
		        s.ingested_at, k.content, r.score,
		        (c.trust = 'trusted' AND s.vouched_sha256 IS NOT NULL AND s.vouched_sha256 <> '' AND s.vouched_sha256 = s.content_sha256)
		 FROM ranked r
		 JOIN kb_chunk k ON k.rowid = r.rid
		 JOIN kb_source s ON s.id = k.source_id
		 JOIN kb_collection c ON c.id = s.collection
		 ORDER BY r.score, k.id`, kbMatch(collections, terms), depth)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("search knowledge: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var hits []Hit
	for rows.Next() {
		var hit Hit
		var vouched int
		if err := rows.Scan(&hit.ChunkID, &hit.SourceID, &hit.Collection, &hit.URI, &hit.Label, &hit.Heading, &hit.Ordinal, &hit.TotalChunks, &hit.IngestedAt, &hit.Content, &hit.Score, &vouched); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan knowledge hit: %w", err))
		}
		hit.Trusted = vouched == 1
		if slices.Contains(collections, hit.Collection) {
			hits = append(hits, hit)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("search knowledge: %w", err))
	}
	return hits, nil
}

func escapeLikePrefix(prefix string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix)
}

func hasLabelPrefix(label, prefix string) bool {
	return strings.HasPrefix(strings.ToLower(label), strings.ToLower(prefix))
}

func (s *SQLiteIndex) SearchFiltered(ctx context.Context, collections []string, labelPrefix string, terms []string, depth int) ([]Hit, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if err := validateSearchCollections(collections); err != nil {
		return nil, err
	}
	if len(terms) == 0 || len(terms) > MaxSearchTerms || depth <= 0 || depth > MaxSearchDepth {
		return nil, Errorf(ErrorCodeInvalidArgument, "knowledge search needs 1 to %d terms and a depth up to %d", MaxSearchTerms, MaxSearchDepth)
	}
	if labelPrefix == "" {
		return s.Search(ctx, collections, terms, depth)
	}
	likePattern := escapeLikePrefix(strings.ToLower(labelPrefix)) + "%"
	args := make([]any, 0, len(collections)+3)
	args = append(args, kbMatch(collections, terms))
	args = append(args, stringArgs(collections)...)
	args = append(args, likePattern, depth)
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT k.id, k.source_id, s.collection, s.uri, s.label, coalesce(k.heading, ''), k.ordinal,
		        (SELECT count(*) FROM kb_chunk tc WHERE tc.source_id = k.source_id),
		        s.ingested_at, k.content, bm25(kb_chunk_fts, 1.0, 1.0, 0.0) AS score,
		        (c.trust = 'trusted' AND s.vouched_sha256 IS NOT NULL AND s.vouched_sha256 <> '' AND s.vouched_sha256 = s.content_sha256)
		 FROM kb_chunk_fts
		 JOIN kb_chunk k ON k.rowid = kb_chunk_fts.rowid
		 JOIN kb_source s ON s.id = k.source_id
		 JOIN kb_collection c ON c.id = s.collection
		 WHERE kb_chunk_fts MATCH ?
		   AND s.collection IN (`+placeholders(len(collections))+`)
		   AND LOWER(s.label) LIKE ? ESCAPE '\'
		 ORDER BY score, k.id
		 LIMIT ?`, args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("search filtered knowledge: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var hits []Hit
	for rows.Next() {
		var hit Hit
		var vouched int
		if err := rows.Scan(&hit.ChunkID, &hit.SourceID, &hit.Collection, &hit.URI, &hit.Label, &hit.Heading, &hit.Ordinal, &hit.TotalChunks, &hit.IngestedAt, &hit.Content, &hit.Score, &vouched); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan filtered knowledge hit: %w", err))
		}
		hit.Trusted = vouched == 1
		if slices.Contains(collections, hit.Collection) && hasLabelPrefix(hit.Label, labelPrefix) {
			hits = append(hits, hit)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("search filtered knowledge: %w", err))
	}
	return hits, nil
}

func (s *SQLiteIndex) ReadNeighbors(ctx context.Context, collections []string, chunkID string, before, after int) ([]Hit, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if err := validateSearchCollections(collections); err != nil {
		return nil, err
	}
	if chunkID == "" || len(chunkID) > MaxReadChunkIDBytes || before < 0 || after < 0 || before > MaxReadWindow || after > MaxReadWindow {
		return nil, Errorf(ErrorCodeInvalidArgument, "knowledge read requires a valid chunk id and neighbor bounds")
	}
	scopePlaceholders := placeholders(len(collections))
	args := make([]any, 0, 3+2*len(collections))
	args = append(args, chunkID)
	args = append(args, stringArgs(collections)...)
	args = append(args, before, after)
	args = append(args, stringArgs(collections)...)
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`WITH anchor AS (
		   SELECT k.source_id, k.ordinal
		   FROM kb_chunk k
		   JOIN kb_source s ON s.id = k.source_id
		   WHERE k.id = ? AND s.collection IN (`+scopePlaceholders+`)
		 )
		 SELECT k.id, k.source_id, s.collection, s.uri, s.label, coalesce(k.heading, ''), k.ordinal,
		        (SELECT count(*) FROM kb_chunk tc WHERE tc.source_id = k.source_id),
		        s.ingested_at, k.content,
		        (c.trust = 'trusted' AND s.vouched_sha256 IS NOT NULL AND s.vouched_sha256 <> '' AND s.vouched_sha256 = s.content_sha256)
		 FROM anchor a
		 JOIN kb_chunk k ON k.source_id = a.source_id
		 JOIN kb_source s ON s.id = k.source_id
		 JOIN kb_collection c ON c.id = s.collection
		 WHERE k.ordinal >= a.ordinal - ? AND k.ordinal <= a.ordinal + ?
		   AND s.collection IN (`+scopePlaceholders+`)
		 ORDER BY k.ordinal ASC`, args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("read knowledge neighbors: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var hits []Hit
	for rows.Next() {
		var hit Hit
		var vouched int
		if err := rows.Scan(&hit.ChunkID, &hit.SourceID, &hit.Collection, &hit.URI, &hit.Label, &hit.Heading, &hit.Ordinal, &hit.TotalChunks, &hit.IngestedAt, &hit.Content, &vouched); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan knowledge neighbor: %w", err))
		}
		hit.Trusted = vouched == 1
		if slices.Contains(collections, hit.Collection) {
			hits = append(hits, hit)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("read knowledge neighbors: %w", err))
	}
	return hits, nil
}

func (s *SQLiteIndex) lookupUniqueSourceID(ctx context.Context, collection, label string) (string, error) {
	srcRows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT id FROM kb_source WHERE collection = ? AND label = ? ORDER BY id ASC LIMIT 2`,
		collection, label)
	if err != nil {
		return "", sqlite.Classify(fmt.Errorf("lookup knowledge source: %w", err))
	}
	defer func() { _ = srcRows.Close() }()
	var sourceIDs []string
	for srcRows.Next() {
		var id string
		if err := srcRows.Scan(&id); err != nil {
			return "", sqlite.Classify(fmt.Errorf("scan knowledge source: %w", err))
		}
		sourceIDs = append(sourceIDs, id)
	}
	if err := srcRows.Err(); err != nil {
		return "", sqlite.Classify(fmt.Errorf("lookup knowledge source: %w", err))
	}
	if len(sourceIDs) == 0 {
		return "", nil
	}
	if len(sourceIDs) > 1 {
		return "", Errorf(ErrorCodeInvalidArgument, "multiple sources share label %q in collection %q; pass a chunk_id from kb_search instead", label, collection)
	}
	return sourceIDs[0], nil
}

func (s *SQLiteIndex) ReadSourceRange(ctx context.Context, collection, label string, startOrdinal, limit int) ([]Hit, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if collection == "" || label == "" || startOrdinal < 0 || startOrdinal > MaxReadStartOrdinal || limit <= 0 || limit > MaxReadRangeLimit {
		return nil, Errorf(ErrorCodeInvalidArgument, "knowledge range read requires valid collection, label, start_ordinal, and limit")
	}
	sourceID, err := s.lookupUniqueSourceID(ctx, collection, label)
	if err != nil || sourceID == "" {
		return nil, err
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT k.id, k.source_id, s.collection, s.uri, s.label, coalesce(k.heading, ''), k.ordinal,
		        (SELECT count(*) FROM kb_chunk tc WHERE tc.source_id = k.source_id),
		        s.ingested_at, k.content,
		        (c.trust = 'trusted' AND s.vouched_sha256 IS NOT NULL AND s.vouched_sha256 <> '' AND s.vouched_sha256 = s.content_sha256)
		 FROM kb_chunk k
		 JOIN kb_source s ON s.id = k.source_id
		 JOIN kb_collection c ON c.id = s.collection
		 WHERE k.source_id = ? AND k.ordinal >= ?
		 ORDER BY k.ordinal ASC
		 LIMIT ?`, sourceID, startOrdinal, limit)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("read knowledge range: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var hits []Hit
	for rows.Next() {
		var hit Hit
		var vouched int
		if err := rows.Scan(&hit.ChunkID, &hit.SourceID, &hit.Collection, &hit.URI, &hit.Label, &hit.Heading, &hit.Ordinal, &hit.TotalChunks, &hit.IngestedAt, &hit.Content, &vouched); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan knowledge range: %w", err))
		}
		hit.Trusted = vouched == 1
		if hit.Collection == collection {
			hits = append(hits, hit)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("read knowledge range: %w", err))
	}
	return hits, nil
}

func (s *SQLiteIndex) ReadSourceRangeFiltered(ctx context.Context, collection, label string, startOrdinal, limit int, heading string) ([]Hit, error) {
	needle := strings.ToLower(strings.TrimSpace(heading))
	if needle == "" {
		return s.ReadSourceRange(ctx, collection, label, startOrdinal, limit)
	}
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if collection == "" || label == "" || startOrdinal < 0 || startOrdinal > MaxReadStartOrdinal || limit <= 0 || limit > MaxReadRangeLimit {
		return nil, Errorf(ErrorCodeInvalidArgument, "knowledge range read requires valid collection, label, start_ordinal, and limit")
	}
	sourceID, err := s.lookupUniqueSourceID(ctx, collection, label)
	if err != nil || sourceID == "" {
		return nil, err
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT k.id, k.source_id, s.collection, s.uri, s.label, coalesce(k.heading, ''), k.ordinal,
		        (SELECT count(*) FROM kb_chunk tc WHERE tc.source_id = k.source_id),
		        s.ingested_at, k.content,
		        (c.trust = 'trusted' AND s.vouched_sha256 IS NOT NULL AND s.vouched_sha256 <> '' AND s.vouched_sha256 = s.content_sha256)
		 FROM kb_chunk k
		 JOIN kb_source s ON s.id = k.source_id
		 JOIN kb_collection c ON c.id = s.collection
		 WHERE k.source_id = ? AND k.ordinal >= ?
		 ORDER BY k.ordinal ASC`, sourceID, startOrdinal)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("read filtered knowledge range: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var hits []Hit
	for rows.Next() {
		var hit Hit
		var vouched int
		if err := rows.Scan(&hit.ChunkID, &hit.SourceID, &hit.Collection, &hit.URI, &hit.Label, &hit.Heading, &hit.Ordinal, &hit.TotalChunks, &hit.IngestedAt, &hit.Content, &vouched); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan filtered knowledge range: %w", err))
		}
		if hit.Collection != collection {
			continue
		}
		if !strings.Contains(strings.ToLower(hit.Heading), needle) {
			continue
		}
		hit.Trusted = vouched == 1
		hits = append(hits, hit)
		if len(hits) > limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("read filtered knowledge range: %w", err))
	}
	return hits, nil
}

func (s *SQLiteIndex) ReadSourceOutline(ctx context.Context, collection, label string, startOrdinal, limit int, heading string) ([]OutlineHit, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if collection == "" || label == "" || startOrdinal < 0 || startOrdinal > MaxReadStartOrdinal || limit < 0 || limit > MaxReadRangeLimit {
		return nil, Errorf(ErrorCodeInvalidArgument, "knowledge outline read requires valid collection, label, start_ordinal, and limit")
	}
	sourceID, err := s.lookupUniqueSourceID(ctx, collection, label)
	if err != nil {
		return nil, err
	}
	if sourceID == "" {
		return []OutlineHit{}, nil
	}
	needle := strings.ToLower(strings.TrimSpace(heading))
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT k.id, k.source_id, s.collection, s.uri, s.label, coalesce(k.heading, ''), k.ordinal,
		        (SELECT count(*) FROM kb_chunk tc WHERE tc.source_id = k.source_id),
		        length(CAST(k.content AS BLOB)),
		        s.ingested_at,
		        (c.trust = 'trusted' AND s.vouched_sha256 IS NOT NULL AND s.vouched_sha256 <> '' AND s.vouched_sha256 = s.content_sha256)
		 FROM kb_chunk k
		 JOIN kb_source s ON s.id = k.source_id
		 JOIN kb_collection c ON c.id = s.collection
		 WHERE k.source_id = ? AND k.ordinal >= ?
		 ORDER BY k.ordinal ASC`, sourceID, startOrdinal)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("read knowledge outline: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var entries []OutlineHit
	for rows.Next() {
		var entry OutlineHit
		var vouched int
		if err := rows.Scan(&entry.ChunkID, &entry.SourceID, &entry.Collection, &entry.URI, &entry.Label, &entry.Heading, &entry.Ordinal, &entry.TotalChunks, &entry.Bytes, &entry.IngestedAt, &vouched); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan knowledge outline: %w", err))
		}
		if entry.Collection != collection {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(entry.Heading), needle) {
			continue
		}
		entry.Trusted = vouched == 1
		entries = append(entries, entry)
		if limit > 0 && len(entries) > limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("read knowledge outline: %w", err))
	}
	return entries, nil
}

func IndexPresent(ctx context.Context, db *sql.DB) (bool, error) {
	if db == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	var tables int
	err := sqlite.Conn(ctx, db).QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE name IN ('kb_collection', 'kb_source', 'kb_chunk', 'kb_chunk_fts')`).Scan(&tables)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("probe knowledge tables: %w", err))
	}
	return tables == 4, nil
}
