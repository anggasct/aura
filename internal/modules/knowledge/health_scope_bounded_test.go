package knowledge

import (
	"database/sql"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func seedChunksForCollection(t *testing.T, db *sql.DB, collection, sourceSuffix string, count int) {
	t.Helper()
	ctx := t.Context()
	stamp := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	if _, err := db.ExecContext(ctx, `INSERT INTO kb_collection (id, generation, created_at) VALUES (?, 0, ?) ON CONFLICT(id) DO NOTHING`, collection, stamp); err != nil {
		t.Fatalf("seed collection %s: %v", collection, err)
	}
	sourceID := fmt.Sprintf("kbs_%s_%s", collection, sourceSuffix)
	uri := fmt.Sprintf("/test/%s/%s.md", collection, sourceSuffix)
	if _, err := db.ExecContext(ctx,
		`INSERT INTO kb_source (id, collection, kind, uri, label, content_sha256, ingest_version, ingested_at) VALUES (?, ?, 'file', ?, ?, ?, 1, ?)`,
		sourceID, collection, uri, sourceSuffix+".md", strings.Repeat("0", 64), stamp); err != nil {
		t.Fatalf("seed source %s: %v", sourceID, err)
	}
	for i := range count {
		chunkID := fmt.Sprintf("kbc_%s_%s_%d", collection, sourceSuffix, i)
		if _, err := db.ExecContext(ctx,
			`INSERT INTO kb_chunk (id, source_id, ordinal, heading, content, scope, content_sha256) VALUES (?, ?, ?, 'Heading', ?, ?, ?)`,
			chunkID, sourceID, i, fmt.Sprintf("chunk %d", i), ScopeToken(collection), strings.Repeat("0", 64)); err != nil {
			t.Fatalf("seed chunk %s: %v", chunkID, err)
		}
	}
}

func TestCountCollectionChunksBounded(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	seedChunksForCollection(t, db, "alpha", "s1", 6)
	seedChunksForCollection(t, db, "alpha", "s2", 4)
	seedChunksForCollection(t, db, "beta", "s1", 25)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO kb_collection (id, generation, created_at) VALUES ('empty', 0, ?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("seed empty collection: %v", err)
	}

	cases := []struct {
		name       string
		collection string
		limit      int
		want       int
	}{
		{name: "below limit", collection: "alpha", limit: 15, want: 10},
		{name: "exact limit", collection: "alpha", limit: 10, want: 10},
		{name: "one over limit", collection: "alpha", limit: 9, want: 10},
		{name: "well over limit stops at limit plus one", collection: "beta", limit: 10, want: 11},
		{name: "zero limit stops at one", collection: "beta", limit: 0, want: 1},
		{name: "empty collection with no sources", collection: "empty", limit: 10, want: 0},
		{name: "unknown collection", collection: "missing", limit: 10, want: 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := store.CountCollectionChunksBounded(t.Context(), tc.collection, tc.limit)
			if err != nil {
				t.Fatalf("CountCollectionChunksBounded(%q, %d): %v", tc.collection, tc.limit, err)
			}
			if got != tc.want {
				t.Errorf("CountCollectionChunksBounded(%q, %d) = %d, want %d", tc.collection, tc.limit, got, tc.want)
			}
		})
	}

	t.Run("rejects invalid limits and nil store", func(t *testing.T) {
		for _, limit := range []int{-1, math.MaxInt} {
			if _, err := store.CountCollectionChunksBounded(t.Context(), "alpha", limit); !fault.HasCode(err, ErrorCodeInvalidArgument) {
				t.Errorf("limit %d err = %v, want %s", limit, err, ErrorCodeInvalidArgument)
			}
		}
		var nilStore *SQLiteStore
		if _, err := nilStore.CountCollectionChunksBounded(t.Context(), "alpha", 10); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Errorf("nil store err = %v, want %s", err, ErrorCodeInvalidArgument)
		}
	})

	t.Run("uses covering index on kb_chunk", func(t *testing.T) {
		rows, err := db.QueryContext(t.Context(),
			`EXPLAIN QUERY PLAN
			SELECT count(*) FROM (
				SELECT 1
				FROM kb_source s
				JOIN kb_chunk k ON k.source_id = s.id
				WHERE s.collection = ?
				LIMIT ?
			)`, "alpha", 11)
		if err != nil {
			t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
		}
		defer func() { _ = rows.Close() }()
		var details []string
		for rows.Next() {
			var id, parent, notUsed int
			var detail string
			if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
				t.Fatalf("scan plan: %v", err)
			}
			details = append(details, detail)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("plan rows: %v", err)
		}
		plan := strings.Join(details, "\n")
		if !strings.Contains(plan, "COVERING INDEX kb_chunk_source_idx") {
			t.Errorf("query plan did not use covering index kb_chunk_source_idx:\n%s", plan)
		}
	})
}

func TestPopulatedCollectionsIgnoresEmptyCollections(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	seedChunksForCollection(t, db, "alpha", "s1", 2)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO kb_collection (id, generation, created_at) VALUES ('empty', 0, ?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("seed empty collection: %v", err)
	}
	known, err := store.PopulatedCollections(t.Context())
	if err != nil {
		t.Fatalf("PopulatedCollections: %v", err)
	}
	if _, ok := known["alpha"]; !ok {
		t.Errorf("known = %v, want alpha present", known)
	}
	if _, ok := known["empty"]; ok {
		t.Errorf("known = %v, want empty absent", known)
	}
}

func TestScopeReaderBoundedBoundaryAndUnknownCollections(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "knowledge.db")
	migrations, err := sqlite.History(Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	sqlitetest.SeedMigrations(t, dbPath, migrations)
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	seedChunksForCollection(t, db, "c6", "s1", 6)
	seedChunksForCollection(t, db, "c4", "s1", 4)
	seedChunksForCollection(t, db, "c5", "s1", 5)
	seedChunksForCollection(t, db, "huge", "s1", 25)
	seedChunksForCollection(t, db, "unconfigured", "s1", 30)

	const limit = 10
	scopes := []PersonaScope{
		{Persona: "exact", Class: "owner", Collections: []string{"c6", "c4"}},
		{Persona: "over-sum", Class: "owner", Collections: []string{"c6", "c5"}},
		{Persona: "over-with-unknown", Class: "owner", Collections: []string{"huge", "c4", "missing"}},
		{Persona: "shared-ok", Class: "public", Collections: []string{"c4"}},
	}
	findings := ScopeChecker{
		Scopes: scopeReader(scopes, dbPath, nil, limit),
		Limit:  limit,
	}.Check(t.Context())

	byID := map[string]health.Finding{}
	for _, f := range findings {
		byID[f.ID] = f
	}
	if len(findings) != 3 {
		t.Fatalf("findings = %+v, want 3 findings (over-sum oversized, over-with-unknown oversized, over-with-unknown unknown)", findings)
	}
	if f, ok := byID["knowledge/knowledge_scope_oversized/over-sum/owner"]; !ok || f.Status != health.StatusDegraded {
		t.Errorf("over-sum oversized finding = %+v (found=%v)", f, ok)
	}
	if f, ok := byID["knowledge/knowledge_scope_oversized/over-with-unknown/owner"]; !ok || f.Status != health.StatusDegraded {
		t.Errorf("over-with-unknown oversized finding = %+v (found=%v)", f, ok)
	}
	if f, ok := byID["knowledge/knowledge_collection_unknown/over-with-unknown/owner"]; !ok || !strings.Contains(f.Detail, "missing") {
		t.Errorf("over-with-unknown unknown finding = %+v (found=%v)", f, ok)
	}
}

func TestHealthChecksWithDBReusesLiveDBWithoutReopeningPath(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "knowledge.db")
	migrations, err := sqlite.History(Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	sqlitetest.SeedMigrations(t, dbPath, migrations)
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	seedChunksForCollection(t, db, "docs", "s1", 3)

	unopenablePath := filepath.Join(t.TempDir(), "does-not-exist", "aura.db")
	scopes := []PersonaScope{{Persona: "main", Class: "owner", Collections: []string{"docs"}}}
	checks := HealthChecksWithDB(nil, scopes, unopenablePath, db, time.Second)
	if len(checks) != 2 {
		t.Fatalf("len(checks) = %d, want 2", len(checks))
	}
	for _, chk := range checks {
		findings := chk.Checker.Check(t.Context())
		if len(findings) != 1 || findings[0].Status != health.StatusUp {
			t.Fatalf("check %s findings = %+v, want single up finding via live DB", chk.ID, findings)
		}
	}
	if err := db.PingContext(t.Context()); err != nil {
		t.Fatalf("live db was closed or broken by health checks: %v", err)
	}
}
