package consolidation

import "github.com/anggasct/aura/internal/platform/sqlite"

const schemaStepVersion = 104

const schemaDDL = `
CREATE TABLE memory_relation (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    agent_id TEXT NOT NULL DEFAULT 'main' CHECK (length(trim(agent_id)) > 0),
    subject_entity_id TEXT NOT NULL REFERENCES profile_entity(id) ON DELETE CASCADE,
    predicate TEXT NOT NULL CHECK (length(trim(predicate)) > 0),
    object_entity_id TEXT REFERENCES profile_entity(id) ON DELETE CASCADE,
    object_literal TEXT NOT NULL DEFAULT '',
    confidence REAL NOT NULL CHECK (confidence >= 0.0 AND confidence <= 1.0),
    tainted INTEGER NOT NULL CHECK (tainted IN (0,1)),
    valid_from TEXT NOT NULL CHECK (length(trim(valid_from)) > 0),
    valid_until TEXT,
    superseded_by TEXT REFERENCES memory_relation(id) ON DELETE SET NULL,
    source_doc_ids_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(source_doc_ids_json)),
    needs_reverify INTEGER NOT NULL DEFAULT 0 CHECK (needs_reverify IN (0,1)),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    CHECK ((object_entity_id IS NOT NULL AND length(trim(object_entity_id)) > 0) OR length(trim(object_literal)) > 0),
    CHECK (superseded_by IS NULL OR superseded_by <> id),
    CHECK (valid_until IS NULL OR valid_until >= valid_from)
);

CREATE TABLE memory_relation_source (
    relation_id TEXT NOT NULL REFERENCES memory_relation(id) ON DELETE CASCADE,
    source_doc_id TEXT NOT NULL CHECK (length(trim(source_doc_id)) > 0),
    PRIMARY KEY (relation_id, source_doc_id)
);

CREATE TABLE memory_playbook (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    agent_id TEXT NOT NULL DEFAULT 'main' CHECK (length(trim(agent_id)) > 0),
    slug TEXT NOT NULL CHECK (length(trim(slug)) > 0),
    title TEXT NOT NULL CHECK (length(trim(title)) > 0),
    trigger_pattern TEXT NOT NULL CHECK (length(trim(trigger_pattern)) > 0),
    steps_json TEXT NOT NULL CHECK (json_valid(steps_json)),
    status TEXT NOT NULL CHECK (status IN ('quarantined','verified','active','retired')),
    tainted INTEGER NOT NULL CHECK (tainted IN (0,1)),
    source_session_ids_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(source_session_ids_json)),
    benchmark_run_id TEXT NOT NULL DEFAULT '',
    verified_by TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    UNIQUE (owner_id, agent_id, slug)
);

CREATE TABLE memory_consolidation_cursor (
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    agent_id TEXT NOT NULL DEFAULT 'main' CHECK (length(trim(agent_id)) > 0),
    last_doc_created_at TEXT NOT NULL DEFAULT '',
    last_doc_id TEXT NOT NULL DEFAULT '',
    generation INTEGER NOT NULL DEFAULT 1 CHECK (generation > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    PRIMARY KEY (owner_id, agent_id)
);

CREATE TABLE memory_consolidation_run (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    agent_id TEXT NOT NULL DEFAULT 'main' CHECK (length(trim(agent_id)) > 0),
    trigger_kind TEXT NOT NULL CHECK (trigger_kind IN ('idle','manual','rebuild')),
    generation INTEGER NOT NULL CHECK (generation > 0),
    status TEXT NOT NULL CHECK (status IN ('running','succeeded','budget_paused','superseded','failed')),
    watermark_doc_created_at TEXT NOT NULL DEFAULT '',
    watermark_doc_id TEXT NOT NULL DEFAULT '',
    docs_scanned INTEGER NOT NULL DEFAULT 0 CHECK (docs_scanned >= 0),
    entities_upserted INTEGER NOT NULL DEFAULT 0 CHECK (entities_upserted >= 0),
    relations_upserted INTEGER NOT NULL DEFAULT 0 CHECK (relations_upserted >= 0),
    contradictions_resolved INTEGER NOT NULL DEFAULT 0 CHECK (contradictions_resolved >= 0),
    playbooks_proposed INTEGER NOT NULL DEFAULT 0 CHECK (playbooks_proposed >= 0),
    tokens_used INTEGER NOT NULL DEFAULT 0 CHECK (tokens_used >= 0),
    cost_micros INTEGER NOT NULL DEFAULT 0 CHECK (cost_micros >= 0),
    started_at TEXT NOT NULL CHECK (length(trim(started_at)) > 0),
    finished_at TEXT,
    error_code TEXT NOT NULL DEFAULT ''
);

CREATE INDEX memory_relation_subject_idx
    ON memory_relation(owner_id, agent_id, subject_entity_id, predicate);

CREATE INDEX memory_relation_source_doc_idx
    ON memory_relation_source(source_doc_id);

CREATE INDEX memory_playbook_owner_status_idx
    ON memory_playbook(owner_id, agent_id, status);

CREATE INDEX memory_consolidation_run_scope_idx
    ON memory_consolidation_run(owner_id, agent_id, started_at DESC, id DESC);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "memory_consolidation",
		Steps: []sqlite.Step{
			{
				Version: schemaStepVersion,
				SQL:     schemaDDL,
			},
		},
	}
}
