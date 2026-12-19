package consolidation_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/memory"
	"github.com/anggasct/aura/internal/modules/memory/consolidation"
	"github.com/anggasct/aura/internal/platform/sqlite"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

func testProfileEntitySchema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "profile_entity_fixture",
		SQL: `
CREATE TABLE profile_entity (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    agent_id TEXT NOT NULL DEFAULT 'main' CHECK (length(trim(agent_id)) > 0),
    kind TEXT NOT NULL CHECK (kind IN ('person','place','project','thing','organization')),
    canonical_name TEXT NOT NULL CHECK (length(trim(canonical_name)) > 0),
    canonical_key TEXT NOT NULL CHECK (length(trim(canonical_key)) > 0),
    aliases_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(aliases_json)),
    summary TEXT NOT NULL DEFAULT '',
    taint_source TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE(owner_id, agent_id, kind, canonical_key)
);
CREATE TABLE profile_fact_entity (
    fact_id TEXT NOT NULL,
    entity_id TEXT NOT NULL REFERENCES profile_entity(id) ON DELETE CASCADE,
    role TEXT NOT NULL DEFAULT 'related',
    created_at TEXT NOT NULL,
    PRIMARY KEY (fact_id, entity_id, role)
);
`,
		Steps: []sqlite.Step{
			{
				Version:            103,
				DisableForeignKeys: true,
				SQL: `
CREATE TABLE profile_entity_new (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    agent_id TEXT NOT NULL DEFAULT 'main' CHECK (length(trim(agent_id)) > 0),
    kind TEXT NOT NULL CHECK (kind IN ('person','place','project','thing','organization','concept','commitment','preference')),
    canonical_name TEXT NOT NULL CHECK (length(trim(canonical_name)) > 0),
    canonical_key TEXT NOT NULL CHECK (length(trim(canonical_key)) > 0),
    aliases_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(aliases_json)),
    summary TEXT NOT NULL DEFAULT '',
    taint_source TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE(owner_id, agent_id, kind, canonical_key)
);
INSERT INTO profile_entity_new SELECT * FROM profile_entity;
DROP TABLE profile_entity;
ALTER TABLE profile_entity_new RENAME TO profile_entity;
`,
			},
		},
	}
}

type testEntityStore struct {
	db *sql.DB
}

func (s *testEntityStore) UpsertEntity(ctx context.Context, ownerID, agentID string, input *consolidation.EntityInput) (consolidation.Entity, error) {
	key := strings.ToLower(strings.TrimSpace(input.Name))
	id := "ent_" + input.Kind + "_" + key
	now := sqlite.FormatTime(time.Now().UTC())
	aliasesRaw, err := json.Marshal(input.Aliases)
	if err != nil {
		return consolidation.Entity{}, err
	}
	if string(aliasesRaw) == "null" {
		aliasesRaw = []byte("[]")
	}
	var taintArg any
	if strings.TrimSpace(input.TaintSource) != "" {
		taintArg = input.TaintSource
	}
	conn := sqlite.Conn(ctx, s.db)
	if _, err := conn.ExecContext(ctx,
		`INSERT INTO profile_entity (id, owner_id, agent_id, kind, canonical_name, canonical_key, aliases_json, summary, taint_source, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(owner_id, agent_id, kind, canonical_key) DO UPDATE SET
		     canonical_name = excluded.canonical_name,
		     taint_source = COALESCE(profile_entity.taint_source, excluded.taint_source),
		     updated_at = excluded.updated_at`,
		id, ownerID, agentID, input.Kind, input.Name, key, string(aliasesRaw), input.Summary, taintArg, now, now,
	); err != nil {
		return consolidation.Entity{}, err
	}
	var gotID string
	var gotTaint sql.NullString
	if err := conn.QueryRowContext(ctx,
		`SELECT id, taint_source FROM profile_entity WHERE owner_id = ? AND agent_id = ? AND kind = ? AND canonical_key = ?`,
		ownerID, agentID, input.Kind, key,
	).Scan(&gotID, &gotTaint); err != nil {
		return consolidation.Entity{}, err
	}
	return consolidation.Entity{
		ID:            gotID,
		OwnerID:       ownerID,
		AgentID:       agentID,
		Kind:          input.Kind,
		CanonicalName: input.Name,
		CanonicalKey:  key,
		Aliases:       input.Aliases,
		Summary:       input.Summary,
		TaintSource:   gotTaint.String,
	}, nil
}

func (s *testEntityStore) ListEntities(ctx context.Context, ownerID string, agentIDs []string, kind, query string, limit int) ([]consolidation.Entity, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT id, owner_id, agent_id, kind, canonical_name, canonical_key, summary, taint_source
		 FROM profile_entity WHERE owner_id = ? ORDER BY canonical_name ASC`,
		ownerID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []consolidation.Entity
	for rows.Next() {
		var e consolidation.Entity
		var taint sql.NullString
		if err := rows.Scan(&e.ID, &e.OwnerID, &e.AgentID, &e.Kind, &e.CanonicalName, &e.CanonicalKey, &e.Summary, &taint); err != nil {
			return nil, err
		}
		e.TaintSource = taint.String
		if len(agentIDs) > 0 && !slices.Contains(agentIDs, e.AgentID) {
			continue
		}
		if kind != "" && e.Kind != kind {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(e.CanonicalName), strings.ToLower(query)) {
			continue
		}
		out = append(out, e)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, rows.Err()
}

func openConsolidationTestDB(t *testing.T) *sql.DB {
	t.Helper()
	ctx := t.Context()
	history, err := sqlite.History(
		turnstore.Schema(),
		usage.Schema(),
		memory.Schema(),
		testProfileEntitySchema(),
		consolidation.Schema(),
	)
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	db, err := sqlite.OpenAndMigrate(ctx, filepath.Join(t.TempDir(), "consolidation.db"), sqlite.Options{}, history)
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestConsolidationMigrationsFromV84(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	history, err := sqlite.History(
		turnstore.Schema(),
		usage.Schema(),
		memory.Schema(),
		testProfileEntitySchema(),
		consolidation.Schema(),
	)
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	var baseline []sqlite.Migration
	for _, m := range history {
		if m.Version <= 84 {
			baseline = append(baseline, m)
		}
	}
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "v84-to-v91.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := sqlite.Migrate(ctx, db, baseline); err != nil {
		t.Fatalf("Migrate baseline <=84: %v", err)
	}

	if _, err := db.ExecContext(ctx, `
		INSERT INTO session (id, owner_id, agent_id, origin, created_at, updated_at)
		VALUES ('sess-1', 'owner', 'main', 'cli', '2026-06-15T10:00:00Z', '2026-06-15T10:00:00Z');
		INSERT INTO memory_document (id, owner_id, session_id, kind, source_from_sequence, source_to_sequence, content, trust_label, created_at, agent_id, tainted)
		VALUES ('doc-1', 'owner', 'sess-1', 'event_text', 1, 2, 'Alice leads Aura', 'owner_input', '2026-06-15T10:01:00Z', 'main', 0);
		INSERT INTO profile_entity (id, owner_id, agent_id, kind, canonical_name, canonical_key, aliases_json, summary, created_at, updated_at)
		VALUES ('ent-alice', 'owner', 'main', 'person', 'Alice', 'alice', '[]', 'Engineer', '2026-06-15T10:00:00Z', '2026-06-15T10:00:00Z');
		INSERT INTO profile_fact_entity (fact_id, entity_id, role, created_at)
		VALUES ('fact-1', 'ent-alice', 'subject', '2026-06-15T10:00:00Z');
		INSERT INTO usage_reservation (id, invocation_id, attempt, model_definition_id, window_day, window_month, reserved_cost_micros, state, expires_at, created_at, updated_at, budget_pool, scope_key)
		VALUES ('res-1', 'inv-1', 1, 'aux', '2026-06-15', '2026-06', 100, 'settled', '2026-06-15T11:00:00Z', '2026-06-15T10:00:00Z', '2026-06-15T10:00:00Z', 'chat', '');
		INSERT INTO usage_entry (id, reservation_id, input_tokens, output_tokens, usage_json, cost_micros, accounting, price_version, recorded_at)
		VALUES ('ent-u1', 'res-1', 10, 5, '{}', 100, 'reported', 'v1', '2026-06-15T10:00:00Z');
	`); err != nil {
		t.Fatalf("seed v84 rows: %v", err)
	}

	if err := sqlite.Migrate(ctx, db, history); err != nil {
		t.Fatalf("Migrate v84 -> latest: %v", err)
	}

	for _, check := range []struct {
		query string
		want  int
	}{
		{`SELECT COUNT(*) FROM profile_entity WHERE id = 'ent-alice'`, 1},
		{`SELECT COUNT(*) FROM profile_fact_entity WHERE fact_id = 'fact-1' AND entity_id = 'ent-alice'`, 1},
		{`SELECT COUNT(*) FROM memory_document WHERE id = 'doc-1'`, 1},
		{`SELECT COUNT(*) FROM usage_reservation WHERE id = 'res-1'`, 1},
		{`SELECT COUNT(*) FROM usage_entry WHERE id = 'ent-u1'`, 1},
	} {
		var got int
		if err := db.QueryRowContext(ctx, check.query).Scan(&got); err != nil || got != check.want {
			t.Fatalf("%s = %d (%v), want %d", check.query, got, err, check.want)
		}
	}

	for _, kind := range []string{"concept", "commitment", "preference"} {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO profile_entity (id, owner_id, agent_id, kind, canonical_name, canonical_key, aliases_json, summary, created_at, updated_at)
			VALUES (?, 'owner', 'main', ?, ?, ?, '[]', '', '2026-06-15T10:05:00Z', '2026-06-15T10:05:00Z')
		`, "ent-"+kind, kind, "Name-"+kind, "key-"+kind); err != nil {
			t.Fatalf("insert widened entity kind %q: %v", kind, err)
		}
	}

	if _, err := db.ExecContext(ctx, `
		INSERT INTO memory_relation (id, owner_id, agent_id, subject_entity_id, predicate, object_entity_id, object_literal, confidence, tainted, valid_from, source_doc_ids_json, created_at)
		VALUES ('rel-bad-obj', 'owner', 'main', 'ent-alice', 'knows', NULL, '', 0.8, 0, '2026-06-15T10:05:00Z', '[]', '2026-06-15T10:05:00Z')
	`); err == nil {
		t.Fatal("expected CHECK failure when both object_entity_id and object_literal are empty")
	}

	if _, err := db.ExecContext(ctx, `
		INSERT INTO memory_relation (id, owner_id, agent_id, subject_entity_id, predicate, object_entity_id, object_literal, confidence, tainted, valid_from, valid_until, source_doc_ids_json, created_at)
		VALUES ('rel-bad-time', 'owner', 'main', 'ent-alice', 'works_on', NULL, 'Aura', 0.8, 0, '2026-06-15T10:05:00Z', '2026-06-15T10:00:00Z', '[]', '2026-06-15T10:05:00Z')
	`); err == nil {
		t.Fatal("expected CHECK failure when valid_until < valid_from")
	}

	if _, err := db.ExecContext(ctx, `
		INSERT INTO memory_relation (id, owner_id, agent_id, subject_entity_id, predicate, object_entity_id, object_literal, confidence, tainted, valid_from, source_doc_ids_json, created_at)
		VALUES ('rel-ok', 'owner', 'main', 'ent-alice', 'works_on', 'ent-concept', '', 0.9, 0, '2026-06-15T10:05:00Z', '["doc-1"]', '2026-06-15T10:05:00Z')
	`); err != nil {
		t.Fatalf("insert valid memory_relation: %v", err)
	}

	if _, err := db.ExecContext(ctx, `UPDATE memory_relation SET superseded_by = 'rel-ok' WHERE id = 'rel-ok'`); err == nil {
		t.Fatal("expected CHECK failure for self-supersession (superseded_by = id)")
	}

	if _, err := db.ExecContext(ctx, `INSERT INTO memory_relation_source (relation_id, source_doc_id) VALUES ('rel-ok', 'doc-1')`); err != nil {
		t.Fatalf("insert memory_relation_source: %v", err)
	}

	if _, err := db.ExecContext(ctx, `DELETE FROM profile_entity WHERE id = 'ent-alice'`); err != nil {
		t.Fatalf("delete profile_entity: %v", err)
	}
	var relCount, srcCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM memory_relation WHERE id = 'rel-ok'`).Scan(&relCount); err != nil || relCount != 0 {
		t.Fatalf("expected ON DELETE CASCADE to remove memory_relation, got %d (%v)", relCount, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM memory_relation_source WHERE relation_id = 'rel-ok'`).Scan(&srcCount); err != nil || srcCount != 0 {
		t.Fatalf("expected ON DELETE CASCADE to remove memory_relation_source, got %d (%v)", srcCount, err)
	}
}
