package profile

import (
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const schemaSQL = `
CREATE TABLE profile_fact (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    category TEXT NOT NULL CHECK (category IN ('preference','tool','language','timezone','project','habit')),
    fact_key TEXT NOT NULL,
    fact_value TEXT NOT NULL,
    value_digest TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('candidate','active','rejected','expired','deleted')),
    origin TEXT NOT NULL CHECK (origin IN ('derived','owner')),
    owner_verified INTEGER NOT NULL DEFAULT 0 CHECK (owner_verified IN (0,1)),
    confidence REAL NOT NULL CHECK (confidence >= 0.0 AND confidence <= 1.0),
    confidence_policy_version TEXT NOT NULL,
    conflicts_with_id TEXT REFERENCES profile_fact(id) ON DELETE SET NULL,
    expires_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE(owner_id, category, fact_key, value_digest)
);

CREATE VIRTUAL TABLE profile_fact_fts USING fts5(
    fact_key,
    fact_value,
    content='profile_fact',
    content_rowid='rowid',
    tokenize='unicode61'
);

CREATE TABLE profile_evidence (
    fact_id TEXT NOT NULL REFERENCES profile_fact(id) ON DELETE CASCADE,
    source_event_id TEXT NOT NULL REFERENCES runtime_event(id) ON DELETE RESTRICT,
    source_digest TEXT NOT NULL,
    extractor_provider TEXT,
    extractor_model TEXT,
    extractor_model_version TEXT,
    prompt_version TEXT,
    prompt_digest TEXT,
    observed_at TEXT NOT NULL,
    PRIMARY KEY (fact_id, source_event_id, source_digest)
);

CREATE INDEX profile_fact_lookup_idx ON profile_fact(owner_id, status, category, fact_key, expires_at, confidence DESC, id);

CREATE TRIGGER profile_fact_fts_insert AFTER INSERT ON profile_fact BEGIN INSERT INTO profile_fact_fts(rowid, fact_key, fact_value) VALUES (new.rowid, new.fact_key, new.fact_value); END;

CREATE TRIGGER profile_fact_fts_delete AFTER DELETE ON profile_fact BEGIN INSERT INTO profile_fact_fts(profile_fact_fts, rowid, fact_key, fact_value) VALUES ('delete', old.rowid, old.fact_key, old.fact_value); END;

CREATE TRIGGER profile_fact_fts_update AFTER UPDATE OF fact_key, fact_value ON profile_fact BEGIN INSERT INTO profile_fact_fts(profile_fact_fts, rowid, fact_key, fact_value) VALUES ('delete', old.rowid, old.fact_key, old.fact_value); INSERT INTO profile_fact_fts(rowid, fact_key, fact_value) VALUES (new.rowid, new.fact_key, new.fact_value); END;
`

const agentOriginStepSQL = `
CREATE TABLE profile_fact_keep AS SELECT
    id, owner_id, category, fact_key, fact_value, value_digest, status, origin,
    owner_verified, confidence, confidence_policy_version, conflicts_with_id,
    expires_at, created_at, updated_at
FROM profile_fact;

CREATE TABLE profile_evidence_keep AS SELECT
    fact_id, source_event_id, source_digest, extractor_provider, extractor_model,
    extractor_model_version, prompt_version, prompt_digest, observed_at
FROM profile_evidence;

DROP TABLE profile_evidence;

DROP TABLE profile_fact_fts;

DROP TABLE profile_fact;

CREATE TABLE profile_fact (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    category TEXT NOT NULL CHECK (category IN ('preference','tool','language','timezone','project','habit')),
    fact_key TEXT NOT NULL,
    fact_value TEXT NOT NULL,
    value_digest TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('candidate','active','rejected','expired','deleted')),
    origin TEXT NOT NULL CHECK (origin IN ('derived','owner','agent')),
    owner_verified INTEGER NOT NULL DEFAULT 0 CHECK (owner_verified IN (0,1)),
    confidence REAL NOT NULL CHECK (confidence >= 0.0 AND confidence <= 1.0),
    confidence_policy_version TEXT NOT NULL,
    conflicts_with_id TEXT REFERENCES profile_fact(id) ON DELETE SET NULL,
    expires_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE(owner_id, category, fact_key, value_digest)
);

CREATE VIRTUAL TABLE profile_fact_fts USING fts5(
    fact_key,
    fact_value,
    content='profile_fact',
    content_rowid='rowid',
    tokenize='unicode61'
);

CREATE TABLE profile_evidence (
    fact_id TEXT NOT NULL REFERENCES profile_fact(id) ON DELETE CASCADE,
    source_event_id TEXT NOT NULL REFERENCES runtime_event(id) ON DELETE RESTRICT,
    source_digest TEXT NOT NULL,
    extractor_provider TEXT,
    extractor_model TEXT,
    extractor_model_version TEXT,
    prompt_version TEXT,
    prompt_digest TEXT,
    observed_at TEXT NOT NULL,
    PRIMARY KEY (fact_id, source_event_id, source_digest)
);

CREATE INDEX profile_fact_lookup_idx ON profile_fact(owner_id, status, category, fact_key, expires_at, confidence DESC, id);

CREATE TRIGGER profile_fact_fts_insert AFTER INSERT ON profile_fact BEGIN INSERT INTO profile_fact_fts(rowid, fact_key, fact_value) VALUES (new.rowid, new.fact_key, new.fact_value); END;

CREATE TRIGGER profile_fact_fts_delete AFTER DELETE ON profile_fact BEGIN INSERT INTO profile_fact_fts(profile_fact_fts, rowid, fact_key, fact_value) VALUES ('delete', old.rowid, old.fact_key, old.fact_value); END;

CREATE TRIGGER profile_fact_fts_update AFTER UPDATE OF fact_key, fact_value ON profile_fact BEGIN INSERT INTO profile_fact_fts(profile_fact_fts, rowid, fact_key, fact_value) VALUES ('delete', old.rowid, old.fact_key, old.fact_value); INSERT INTO profile_fact_fts(rowid, fact_key, fact_value) VALUES (new.rowid, new.fact_key, new.fact_value); END;

INSERT INTO profile_fact (
    id, owner_id, category, fact_key, fact_value, value_digest, status, origin,
    owner_verified, confidence, confidence_policy_version, conflicts_with_id,
    expires_at, created_at, updated_at
) SELECT
    id, owner_id, category, fact_key, fact_value, value_digest, status, origin,
    owner_verified, confidence, confidence_policy_version, conflicts_with_id,
    expires_at, created_at, updated_at
FROM profile_fact_keep;

INSERT INTO profile_evidence (
    fact_id, source_event_id, source_digest, extractor_provider, extractor_model,
    extractor_model_version, prompt_version, prompt_digest, observed_at
) SELECT
    fact_id, source_event_id, source_digest, extractor_provider, extractor_model,
    extractor_model_version, prompt_version, prompt_digest, observed_at
FROM profile_evidence_keep;

DROP TABLE profile_evidence_keep;

DROP TABLE profile_fact_keep;
`

const agentOriginStepVersion = 28

const taintSourceStepSQL = `
ALTER TABLE profile_fact ADD COLUMN taint_source TEXT;
`

const taintSourceStepVersion = 35

const embeddingTableStepSQL = `
CREATE TABLE profile_embedding (
    fact_id TEXT PRIMARY KEY REFERENCES profile_fact(id) ON DELETE CASCADE,
    fingerprint TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    vector BLOB NOT NULL,
    created_at TEXT NOT NULL
);

CREATE INDEX profile_embedding_fp_idx ON profile_embedding(fingerprint);

CREATE TRIGGER profile_embedding_cleanup_update AFTER UPDATE OF status, owner_verified, fact_key, fact_value ON profile_fact
WHEN new.status != 'active' OR new.owner_verified != 1 OR new.fact_key != old.fact_key OR new.fact_value != old.fact_value
BEGIN
    DELETE FROM profile_embedding WHERE fact_id = new.id;
END;
`

const embeddingTableStepVersion = 37

const personCategoryStepSQL = `
PRAGMA defer_foreign_keys = ON;

CREATE TABLE profile_fact_keep AS SELECT
    id, owner_id, category, fact_key, fact_value, value_digest, status, origin,
    owner_verified, confidence, confidence_policy_version, conflicts_with_id,
    expires_at, created_at, updated_at, taint_source
FROM profile_fact;

CREATE TABLE profile_evidence_keep AS SELECT
    fact_id, source_event_id, source_digest, extractor_provider, extractor_model,
    extractor_model_version, prompt_version, prompt_digest, observed_at
FROM profile_evidence;

CREATE TABLE profile_embedding_keep AS SELECT
    fact_id, fingerprint, content_sha256, vector, created_at
FROM profile_embedding;

DROP TABLE profile_embedding;

DROP TABLE profile_evidence;

DROP TABLE profile_fact_fts;

DROP TABLE profile_fact;

CREATE TABLE profile_fact (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    category TEXT NOT NULL CHECK (category IN ('preference','tool','language','timezone','project','habit','person')),
    fact_key TEXT NOT NULL,
    fact_value TEXT NOT NULL,
    value_digest TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('candidate','active','rejected','expired','deleted')),
    origin TEXT NOT NULL CHECK (origin IN ('derived','owner','agent')),
    owner_verified INTEGER NOT NULL DEFAULT 0 CHECK (owner_verified IN (0,1)),
    confidence REAL NOT NULL CHECK (confidence >= 0.0 AND confidence <= 1.0),
    confidence_policy_version TEXT NOT NULL,
    conflicts_with_id TEXT REFERENCES profile_fact(id) ON DELETE SET NULL,
    expires_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    taint_source TEXT,
    UNIQUE(owner_id, category, fact_key, value_digest)
);

CREATE VIRTUAL TABLE profile_fact_fts USING fts5(
    fact_key,
    fact_value,
    content='profile_fact',
    content_rowid='rowid',
    tokenize='unicode61'
);

CREATE TABLE profile_evidence (
    fact_id TEXT NOT NULL REFERENCES profile_fact(id) ON DELETE CASCADE,
    source_event_id TEXT NOT NULL REFERENCES runtime_event(id) ON DELETE RESTRICT,
    source_digest TEXT NOT NULL,
    extractor_provider TEXT,
    extractor_model TEXT,
    extractor_model_version TEXT,
    prompt_version TEXT,
    prompt_digest TEXT,
    observed_at TEXT NOT NULL,
    PRIMARY KEY (fact_id, source_event_id, source_digest)
);

CREATE TABLE profile_embedding (
    fact_id TEXT PRIMARY KEY REFERENCES profile_fact(id) ON DELETE CASCADE,
    fingerprint TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    vector BLOB NOT NULL,
    created_at TEXT NOT NULL
);

CREATE INDEX profile_fact_lookup_idx ON profile_fact(owner_id, status, category, fact_key, expires_at, confidence DESC, id);

CREATE INDEX profile_embedding_fp_idx ON profile_embedding(fingerprint);

CREATE TRIGGER profile_fact_fts_insert AFTER INSERT ON profile_fact BEGIN INSERT INTO profile_fact_fts(rowid, fact_key, fact_value) VALUES (new.rowid, new.fact_key, new.fact_value); END;

CREATE TRIGGER profile_fact_fts_delete AFTER DELETE ON profile_fact BEGIN INSERT INTO profile_fact_fts(profile_fact_fts, rowid, fact_key, fact_value) VALUES ('delete', old.rowid, old.fact_key, old.fact_value); END;

CREATE TRIGGER profile_fact_fts_update AFTER UPDATE OF fact_key, fact_value ON profile_fact BEGIN INSERT INTO profile_fact_fts(profile_fact_fts, rowid, fact_key, fact_value) VALUES ('delete', old.rowid, old.fact_key, old.fact_value); INSERT INTO profile_fact_fts(rowid, fact_key, fact_value) VALUES (new.rowid, new.fact_key, new.fact_value); END;

CREATE TRIGGER profile_embedding_cleanup_update AFTER UPDATE OF status, owner_verified, fact_key, fact_value ON profile_fact
WHEN new.status != 'active' OR new.owner_verified != 1 OR new.fact_key != old.fact_key OR new.fact_value != old.fact_value
BEGIN
    DELETE FROM profile_embedding WHERE fact_id = new.id;
END;

INSERT INTO profile_fact (
    id, owner_id, category, fact_key, fact_value, value_digest, status, origin,
    owner_verified, confidence, confidence_policy_version, conflicts_with_id,
    expires_at, created_at, updated_at, taint_source
) SELECT
    id, owner_id, category, fact_key, fact_value, value_digest, status, origin,
    owner_verified, confidence, confidence_policy_version, conflicts_with_id,
    expires_at, created_at, updated_at, taint_source
FROM profile_fact_keep;

INSERT INTO profile_evidence (
    fact_id, source_event_id, source_digest, extractor_provider, extractor_model,
    extractor_model_version, prompt_version, prompt_digest, observed_at
) SELECT
    fact_id, source_event_id, source_digest, extractor_provider, extractor_model,
    extractor_model_version, prompt_version, prompt_digest, observed_at
FROM profile_evidence_keep;

INSERT INTO profile_embedding (
    fact_id, fingerprint, content_sha256, vector, created_at
) SELECT
    fact_id, fingerprint, content_sha256, vector, created_at
FROM profile_embedding_keep;

DROP TABLE profile_embedding_keep;

DROP TABLE profile_evidence_keep;

DROP TABLE profile_fact_keep;
`

const personCategoryStepVersion = 48

const taxonomyCategoriesStepSQL = `
PRAGMA defer_foreign_keys = ON;

CREATE TABLE profile_fact_keep AS SELECT
    id, owner_id, category, fact_key, fact_value, value_digest, status, origin,
    owner_verified, confidence, confidence_policy_version, conflicts_with_id,
    expires_at, created_at, updated_at, taint_source
FROM profile_fact;

CREATE TABLE profile_evidence_keep AS SELECT
    fact_id, source_event_id, source_digest, extractor_provider, extractor_model,
    extractor_model_version, prompt_version, prompt_digest, observed_at
FROM profile_evidence;

CREATE TABLE profile_embedding_keep AS SELECT
    fact_id, fingerprint, content_sha256, vector, created_at
FROM profile_embedding;

DROP TABLE profile_embedding;

DROP TABLE profile_evidence;

DROP TABLE profile_fact_fts;

DROP TABLE profile_fact;

CREATE TABLE profile_fact (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    category TEXT NOT NULL CHECK (length(trim(category)) > 0),
    fact_key TEXT NOT NULL,
    fact_value TEXT NOT NULL,
    value_digest TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('candidate','active','rejected','expired','deleted')),
    origin TEXT NOT NULL CHECK (origin IN ('derived','owner','agent')),
    owner_verified INTEGER NOT NULL DEFAULT 0 CHECK (owner_verified IN (0,1)),
    confidence REAL NOT NULL CHECK (confidence >= 0.0 AND confidence <= 1.0),
    confidence_policy_version TEXT NOT NULL,
    conflicts_with_id TEXT REFERENCES profile_fact(id) ON DELETE SET NULL,
    expires_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    taint_source TEXT,
    UNIQUE(owner_id, category, fact_key, value_digest)
);

CREATE VIRTUAL TABLE profile_fact_fts USING fts5(
    fact_key,
    fact_value,
    content='profile_fact',
    content_rowid='rowid',
    tokenize='unicode61'
);

CREATE TABLE profile_evidence (
    fact_id TEXT NOT NULL REFERENCES profile_fact(id) ON DELETE CASCADE,
    source_event_id TEXT NOT NULL REFERENCES runtime_event(id) ON DELETE RESTRICT,
    source_digest TEXT NOT NULL,
    extractor_provider TEXT,
    extractor_model TEXT,
    extractor_model_version TEXT,
    prompt_version TEXT,
    prompt_digest TEXT,
    observed_at TEXT NOT NULL,
    PRIMARY KEY (fact_id, source_event_id, source_digest)
);

CREATE TABLE profile_embedding (
    fact_id TEXT PRIMARY KEY REFERENCES profile_fact(id) ON DELETE CASCADE,
    fingerprint TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    vector BLOB NOT NULL,
    created_at TEXT NOT NULL
);

CREATE INDEX profile_fact_lookup_idx ON profile_fact(owner_id, status, category, fact_key, expires_at, confidence DESC, id);

CREATE INDEX profile_embedding_fp_idx ON profile_embedding(fingerprint);

CREATE TRIGGER profile_fact_fts_insert AFTER INSERT ON profile_fact BEGIN INSERT INTO profile_fact_fts(rowid, fact_key, fact_value) VALUES (new.rowid, new.fact_key, new.fact_value); END;

CREATE TRIGGER profile_fact_fts_delete AFTER DELETE ON profile_fact BEGIN INSERT INTO profile_fact_fts(profile_fact_fts, rowid, fact_key, fact_value) VALUES ('delete', old.rowid, old.fact_key, old.fact_value); END;

CREATE TRIGGER profile_fact_fts_update AFTER UPDATE OF fact_key, fact_value ON profile_fact BEGIN INSERT INTO profile_fact_fts(profile_fact_fts, rowid, fact_key, fact_value) VALUES ('delete', old.rowid, old.fact_key, old.fact_value); INSERT INTO profile_fact_fts(rowid, fact_key, fact_value) VALUES (new.rowid, new.fact_key, new.fact_value); END;

CREATE TRIGGER profile_embedding_cleanup_update AFTER UPDATE OF status, owner_verified, fact_key, fact_value ON profile_fact
WHEN new.status != 'active' OR new.owner_verified != 1 OR new.fact_key != old.fact_key OR new.fact_value != old.fact_value
BEGIN
    DELETE FROM profile_embedding WHERE fact_id = new.id;
END;

INSERT INTO profile_fact (
    id, owner_id, category, fact_key, fact_value, value_digest, status, origin,
    owner_verified, confidence, confidence_policy_version, conflicts_with_id,
    expires_at, created_at, updated_at, taint_source
) SELECT
    id, owner_id,
    CASE category
        WHEN 'timezone' THEN 'identity'
        WHEN 'language' THEN 'communication'
        WHEN 'tool' THEN 'workflow'
        WHEN 'habit' THEN 'routine'
        ELSE category
    END,
    fact_key, fact_value, value_digest, status, origin,
    owner_verified, confidence, confidence_policy_version, conflicts_with_id,
    expires_at, created_at, updated_at, taint_source
FROM profile_fact_keep;

INSERT INTO profile_evidence (
    fact_id, source_event_id, source_digest, extractor_provider, extractor_model,
    extractor_model_version, prompt_version, prompt_digest, observed_at
) SELECT
    fact_id, source_event_id, source_digest, extractor_provider, extractor_model,
    extractor_model_version, prompt_version, prompt_digest, observed_at
FROM profile_evidence_keep;

INSERT INTO profile_embedding (
    fact_id, fingerprint, content_sha256, vector, created_at
) SELECT
    fact_id, fingerprint, content_sha256, vector, created_at
FROM profile_embedding_keep;

DROP TABLE profile_embedding_keep;

DROP TABLE profile_evidence_keep;

DROP TABLE profile_fact_keep;
`

const taxonomyCategoriesStepVersion = 53

const temporalMemoryStepSQL = `
PRAGMA defer_foreign_keys = ON;

CREATE TABLE profile_fact_keep AS SELECT
    id, owner_id, category, fact_key, fact_value, value_digest, status, origin,
    owner_verified, confidence, confidence_policy_version, conflicts_with_id,
    expires_at, created_at, updated_at, taint_source
FROM profile_fact;

CREATE TABLE profile_evidence_keep AS SELECT
    fact_id, source_event_id, source_digest, extractor_provider, extractor_model,
    extractor_model_version, prompt_version, prompt_digest, observed_at
FROM profile_evidence;

CREATE TABLE profile_embedding_keep AS SELECT
    fact_id, fingerprint, content_sha256, vector, created_at
FROM profile_embedding;

DROP TABLE profile_embedding;

DROP TABLE profile_evidence;

DROP TABLE profile_fact_fts;

DROP TABLE profile_fact;

CREATE TABLE profile_fact (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    agent_id TEXT NOT NULL DEFAULT 'main' CHECK (length(trim(agent_id)) > 0),
    category TEXT NOT NULL CHECK (length(trim(category)) > 0),
    fact_key TEXT NOT NULL,
    fact_value TEXT NOT NULL,
    value_digest TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('candidate','active','superseded','rejected','expired','deleted')),
    origin TEXT NOT NULL CHECK (origin IN ('derived','owner','agent')),
    owner_verified INTEGER NOT NULL DEFAULT 0 CHECK (owner_verified IN (0,1)),
    confidence REAL NOT NULL CHECK (confidence >= 0.0 AND confidence <= 1.0),
    confidence_policy_version TEXT NOT NULL,
    conflicts_with_id TEXT REFERENCES profile_fact(id) ON DELETE SET NULL,
    superseded_by_id TEXT REFERENCES profile_fact(id) ON DELETE SET NULL,
    valid_from TEXT CHECK (valid_from IS NULL OR length(trim(valid_from)) > 0),
    valid_until TEXT CHECK (valid_until IS NULL OR length(trim(valid_until)) > 0),
    faded_at TEXT CHECK (faded_at IS NULL OR length(trim(faded_at)) > 0),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    taint_source TEXT
);

CREATE VIRTUAL TABLE profile_fact_fts USING fts5(
    fact_key,
    fact_value,
    content='profile_fact',
    content_rowid='rowid',
    tokenize='unicode61'
);

CREATE TABLE profile_evidence (
    id TEXT PRIMARY KEY,
    fact_id TEXT NOT NULL REFERENCES profile_fact(id) ON DELETE CASCADE,
    source_event_id TEXT REFERENCES runtime_event(id) ON DELETE RESTRICT,
    source_doc_id TEXT,
    source_digest TEXT NOT NULL,
    extractor_provider TEXT,
    extractor_model TEXT,
    extractor_model_version TEXT,
    prompt_version TEXT,
    prompt_digest TEXT,
    observed_at TEXT NOT NULL,
    CHECK (
        (source_event_id IS NOT NULL AND length(trim(source_event_id)) > 0)
        OR (source_doc_id IS NOT NULL AND length(trim(source_doc_id)) > 0)
    )
);

CREATE TABLE profile_embedding (
    fact_id TEXT PRIMARY KEY REFERENCES profile_fact(id) ON DELETE CASCADE,
    fingerprint TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    vector BLOB NOT NULL,
    created_at TEXT NOT NULL
);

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

CREATE VIRTUAL TABLE profile_entity_fts USING fts5(
    canonical_name,
    aliases_json,
    summary,
    content='profile_entity',
    content_rowid='rowid',
    tokenize='unicode61'
);

CREATE TABLE profile_fact_entity (
    fact_id TEXT NOT NULL REFERENCES profile_fact(id) ON DELETE CASCADE,
    entity_id TEXT NOT NULL REFERENCES profile_entity(id) ON DELETE CASCADE,
    role TEXT NOT NULL DEFAULT 'related' CHECK (role IN ('subject','object','mentioned','related')),
    created_at TEXT NOT NULL,
    PRIMARY KEY (fact_id, entity_id, role)
);

CREATE TABLE profile_forget_tombstone (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    agent_id TEXT NOT NULL DEFAULT 'main' CHECK (length(trim(agent_id)) > 0),
    scope_kind TEXT NOT NULL CHECK (scope_kind IN ('fact','entity','topic','category')),
    category TEXT NOT NULL DEFAULT '',
    fact_key TEXT NOT NULL DEFAULT '',
    value_digest TEXT NOT NULL DEFAULT '',
    entity_key TEXT NOT NULL DEFAULT '',
    topic_query TEXT NOT NULL DEFAULT '',
    source_cutoff_at TEXT NOT NULL CHECK (length(trim(source_cutoff_at)) > 0),
    created_at TEXT NOT NULL
);

CREATE TABLE profile_consolidation_cursor (
    owner_id TEXT NOT NULL,
    agent_id TEXT NOT NULL DEFAULT 'main' CHECK (length(trim(agent_id)) > 0),
    last_doc_created_at TEXT NOT NULL DEFAULT '',
    last_doc_id TEXT NOT NULL DEFAULT '',
    last_run_at TEXT NOT NULL,
    last_outcome TEXT NOT NULL CHECK (last_outcome IN ('ok','budget_paused','failed','noop')),
    merged_count INTEGER NOT NULL DEFAULT 0 CHECK (merged_count >= 0),
    superseded_count INTEGER NOT NULL DEFAULT 0 CHECK (superseded_count >= 0),
    distilled_count INTEGER NOT NULL DEFAULT 0 CHECK (distilled_count >= 0),
    faded_count INTEGER NOT NULL DEFAULT 0 CHECK (faded_count >= 0),
    PRIMARY KEY (owner_id, agent_id)
);

CREATE UNIQUE INDEX profile_fact_live_uidx
    ON profile_fact(owner_id, agent_id, category, fact_key, value_digest)
    WHERE status IN ('candidate','active');

CREATE INDEX profile_fact_lookup_idx
    ON profile_fact(owner_id, agent_id, status, category, fact_key, valid_until, confidence DESC, id);

CREATE INDEX profile_fact_temporal_idx
    ON profile_fact(owner_id, agent_id, status, valid_from, valid_until);

CREATE INDEX profile_fact_superseded_idx
    ON profile_fact(superseded_by_id)
    WHERE superseded_by_id IS NOT NULL;

CREATE UNIQUE INDEX profile_evidence_event_uidx
    ON profile_evidence(fact_id, source_event_id, source_digest)
    WHERE source_event_id IS NOT NULL;

CREATE UNIQUE INDEX profile_evidence_doc_uidx
    ON profile_evidence(fact_id, source_doc_id, source_digest)
    WHERE source_doc_id IS NOT NULL;

CREATE INDEX profile_evidence_fact_observed_idx
    ON profile_evidence(fact_id, observed_at DESC);

CREATE INDEX profile_embedding_fp_idx ON profile_embedding(fingerprint);

CREATE INDEX profile_entity_owner_agent_kind_idx
    ON profile_entity(owner_id, agent_id, kind, canonical_key);

CREATE INDEX profile_fact_entity_entity_idx ON profile_fact_entity(entity_id, fact_id);

CREATE INDEX profile_forget_tombstone_fact_idx
    ON profile_forget_tombstone(owner_id, agent_id, scope_kind, category, fact_key, value_digest);

CREATE INDEX profile_forget_tombstone_entity_idx
    ON profile_forget_tombstone(owner_id, agent_id, scope_kind, entity_key);

CREATE TRIGGER profile_fact_fts_insert AFTER INSERT ON profile_fact BEGIN INSERT INTO profile_fact_fts(rowid, fact_key, fact_value) VALUES (new.rowid, new.fact_key, new.fact_value); END;

CREATE TRIGGER profile_fact_fts_delete AFTER DELETE ON profile_fact BEGIN INSERT INTO profile_fact_fts(profile_fact_fts, rowid, fact_key, fact_value) VALUES ('delete', old.rowid, old.fact_key, old.fact_value); END;

CREATE TRIGGER profile_fact_fts_update AFTER UPDATE OF fact_key, fact_value ON profile_fact BEGIN INSERT INTO profile_fact_fts(profile_fact_fts, rowid, fact_key, fact_value) VALUES ('delete', old.rowid, old.fact_key, old.fact_value); INSERT INTO profile_fact_fts(rowid, fact_key, fact_value) VALUES (new.rowid, new.fact_key, new.fact_value); END;

CREATE TRIGGER profile_embedding_cleanup_update AFTER UPDATE OF status, owner_verified, faded_at, fact_key, fact_value ON profile_fact
WHEN new.status != 'active' OR new.owner_verified != 1 OR new.faded_at IS NOT NULL OR new.fact_key != old.fact_key OR new.fact_value != old.fact_value
BEGIN
    DELETE FROM profile_embedding WHERE fact_id = new.id;
END;

CREATE TRIGGER profile_entity_fts_insert AFTER INSERT ON profile_entity BEGIN INSERT INTO profile_entity_fts(rowid, canonical_name, aliases_json, summary) VALUES (new.rowid, new.canonical_name, new.aliases_json, new.summary); END;

CREATE TRIGGER profile_entity_fts_delete AFTER DELETE ON profile_entity BEGIN INSERT INTO profile_entity_fts(profile_entity_fts, rowid, canonical_name, aliases_json, summary) VALUES ('delete', old.rowid, old.canonical_name, old.aliases_json, old.summary); END;

CREATE TRIGGER profile_entity_fts_update AFTER UPDATE OF canonical_name, aliases_json, summary ON profile_entity BEGIN INSERT INTO profile_entity_fts(profile_entity_fts, rowid, canonical_name, aliases_json, summary) VALUES ('delete', old.rowid, old.canonical_name, old.aliases_json, old.summary); INSERT INTO profile_entity_fts(rowid, canonical_name, aliases_json, summary) VALUES (new.rowid, new.canonical_name, new.aliases_json, new.summary); END;

INSERT INTO profile_fact (
    id, owner_id, agent_id, category, fact_key, fact_value, value_digest, status, origin,
    owner_verified, confidence, confidence_policy_version, conflicts_with_id,
    superseded_by_id, valid_from, valid_until, faded_at, created_at, updated_at, taint_source
) SELECT
    id, owner_id, 'main', category, fact_key, fact_value, value_digest, status, origin,
    owner_verified, confidence, confidence_policy_version, conflicts_with_id,
    NULL, NULL, NULLIF(trim(expires_at), ''), NULL, created_at, updated_at, taint_source
FROM profile_fact_keep;

INSERT INTO profile_evidence (
    id, fact_id, source_event_id, source_doc_id, source_digest, extractor_provider, extractor_model,
    extractor_model_version, prompt_version, prompt_digest, observed_at
) SELECT
    fact_id || ':' || source_event_id || ':' || substr(source_digest, 1, 16),
    fact_id, source_event_id, NULL, source_digest, extractor_provider, extractor_model,
    extractor_model_version, prompt_version, prompt_digest, observed_at
FROM profile_evidence_keep;

INSERT INTO profile_embedding (
    fact_id, fingerprint, content_sha256, vector, created_at
) SELECT
    fact_id, fingerprint, content_sha256, vector, created_at
FROM profile_embedding_keep;

DROP TABLE profile_embedding_keep;

DROP TABLE profile_evidence_keep;

DROP TABLE profile_fact_keep;
`

const temporalMemoryStepVersion = 60

const entityKindExpansionStepVersion = 103

const entityKindExpansionStepSQL = `
DROP TRIGGER IF EXISTS profile_entity_fts_insert;
DROP TRIGGER IF EXISTS profile_entity_fts_delete;
DROP TRIGGER IF EXISTS profile_entity_fts_update;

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

INSERT INTO profile_entity_new (
    id, owner_id, agent_id, kind, canonical_name, canonical_key,
    aliases_json, summary, taint_source, created_at, updated_at
)
SELECT
    id, owner_id, agent_id, kind, canonical_name, canonical_key,
    aliases_json, summary, taint_source, created_at, updated_at
FROM profile_entity;

DROP TABLE profile_entity;
ALTER TABLE profile_entity_new RENAME TO profile_entity;

CREATE INDEX profile_entity_owner_agent_kind_idx
    ON profile_entity(owner_id, agent_id, kind, canonical_key);

CREATE TRIGGER profile_entity_fts_insert AFTER INSERT ON profile_entity BEGIN INSERT INTO profile_entity_fts(rowid, canonical_name, aliases_json, summary) VALUES (new.rowid, new.canonical_name, new.aliases_json, new.summary); END;

CREATE TRIGGER profile_entity_fts_delete AFTER DELETE ON profile_entity BEGIN INSERT INTO profile_entity_fts(profile_entity_fts, rowid, canonical_name, aliases_json, summary) VALUES ('delete', old.rowid, old.canonical_name, old.aliases_json, old.summary); END;

CREATE TRIGGER profile_entity_fts_update AFTER UPDATE OF canonical_name, aliases_json, summary ON profile_entity BEGIN INSERT INTO profile_entity_fts(profile_entity_fts, rowid, canonical_name, aliases_json, summary) VALUES ('delete', old.rowid, old.canonical_name, old.aliases_json, old.summary); INSERT INTO profile_entity_fts(rowid, canonical_name, aliases_json, summary) VALUES (new.rowid, new.canonical_name, new.aliases_json, new.summary); END;

INSERT INTO profile_entity_fts(profile_entity_fts) VALUES ('rebuild');
`

const memoryPageStepVersion = 157

const memoryPageStepSQL = `
ALTER TABLE profile_fact ADD COLUMN sentence      TEXT NOT NULL DEFAULT '';
ALTER TABLE profile_fact ADD COLUMN sentence_lang TEXT NOT NULL DEFAULT '';
ALTER TABLE profile_fact ADD COLUMN last_used_at  TEXT;

CREATE TABLE owner_about (
    owner_id   TEXT PRIMARY KEY,
    body       TEXT NOT NULL DEFAULT '' CHECK (length(body) <= 2000),
    updated_at TEXT NOT NULL
);
`

const scheduledFactsStepVersion = 193

// Values that start later move out of the active ones. They used to close the
// value they were meant to replace as soon as they were stored. Those values
// come back, but only while the plan that closed them, or the plan that took
// its place, still stands: a value the owner has replaced or dropped since must
// not return. The walk goes from the plans back through plans only.
const scheduledFactsStepSQL = `
DROP TRIGGER IF EXISTS profile_fact_fts_insert;
DROP TRIGGER IF EXISTS profile_fact_fts_delete;
DROP TRIGGER IF EXISTS profile_fact_fts_update;
DROP TRIGGER IF EXISTS profile_embedding_cleanup_update;

CREATE TABLE profile_fact_new (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    agent_id TEXT NOT NULL DEFAULT 'main' CHECK (length(trim(agent_id)) > 0),
    category TEXT NOT NULL CHECK (length(trim(category)) > 0),
    fact_key TEXT NOT NULL,
    fact_value TEXT NOT NULL,
    value_digest TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('candidate','active','scheduled','superseded','rejected','expired','deleted')),
    origin TEXT NOT NULL CHECK (origin IN ('derived','owner','agent')),
    owner_verified INTEGER NOT NULL DEFAULT 0 CHECK (owner_verified IN (0,1)),
    confidence REAL NOT NULL CHECK (confidence >= 0.0 AND confidence <= 1.0),
    confidence_policy_version TEXT NOT NULL,
    conflicts_with_id TEXT REFERENCES profile_fact(id) ON DELETE SET NULL,
    superseded_by_id TEXT REFERENCES profile_fact(id) ON DELETE SET NULL,
    valid_from TEXT CHECK (valid_from IS NULL OR length(trim(valid_from)) > 0),
    valid_until TEXT CHECK (valid_until IS NULL OR length(trim(valid_until)) > 0),
    faded_at TEXT CHECK (faded_at IS NULL OR length(trim(faded_at)) > 0),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    taint_source TEXT,
    sentence TEXT NOT NULL DEFAULT '',
    sentence_lang TEXT NOT NULL DEFAULT '',
    last_used_at TEXT,
    CHECK (status <> 'scheduled' OR valid_from IS NOT NULL)
);

INSERT INTO profile_fact_new (
    id, owner_id, agent_id, category, fact_key, fact_value, value_digest, status, origin,
    owner_verified, confidence, confidence_policy_version, conflicts_with_id, superseded_by_id,
    valid_from, valid_until, faded_at, created_at, updated_at, taint_source,
    sentence, sentence_lang, last_used_at
)
SELECT
    id, owner_id, agent_id, category, fact_key, fact_value, value_digest, status, origin,
    owner_verified, confidence, confidence_policy_version, conflicts_with_id, superseded_by_id,
    valid_from, valid_until, faded_at, created_at, updated_at, taint_source,
    sentence, sentence_lang, last_used_at
FROM profile_fact;

DROP TABLE profile_fact;
ALTER TABLE profile_fact_new RENAME TO profile_fact;

UPDATE profile_fact SET status = 'superseded'
WHERE status = 'active' AND strftime('%Y-%m-%dT%H:%M:%fZ', valid_from) > strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
    AND strftime('%Y-%m-%dT%H:%M:%fZ', valid_until) <= strftime('%Y-%m-%dT%H:%M:%fZ', valid_from);

UPDATE profile_fact SET status = 'scheduled'
WHERE status = 'active' AND strftime('%Y-%m-%dT%H:%M:%fZ', valid_from) > strftime('%Y-%m-%dT%H:%M:%fZ', 'now');

CREATE TABLE profile_fact_waiting AS
WITH RECURSIVE waiting(id) AS (
    SELECT id FROM profile_fact WHERE status = 'scheduled'
    UNION
    SELECT f.id FROM profile_fact f
    JOIN waiting w ON f.superseded_by_id = w.id
    JOIN profile_fact p ON p.id = w.id AND strftime('%Y-%m-%dT%H:%M:%fZ', p.valid_from) > strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
    WHERE f.status = 'superseded' AND strftime('%Y-%m-%dT%H:%M:%fZ', f.valid_until) > strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
)
SELECT f.id, f.owner_id, f.agent_id, f.category, f.fact_key, f.value_digest, f.superseded_by_id, f.updated_at,
    strftime('%Y-%m-%dT%H:%M:%fZ', f.valid_from) AS starts
FROM profile_fact f JOIN waiting w ON w.id = f.id
WHERE f.status = 'superseded' AND (f.valid_from IS NULL OR strftime('%Y-%m-%dT%H:%M:%fZ', f.valid_until) > strftime('%Y-%m-%dT%H:%M:%fZ', f.valid_from));

UPDATE profile_fact SET status = 'scheduled', valid_until = NULL, superseded_by_id = NULL
WHERE id IN (
    SELECT w.id FROM profile_fact_waiting w
    WHERE w.starts > strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
        AND NOT EXISTS (
            SELECT 1 FROM profile_fact p
            WHERE p.status = 'scheduled' AND p.owner_id = w.owner_id AND p.agent_id = w.agent_id
                AND p.category = w.category AND p.fact_key = w.fact_key AND p.value_digest = w.value_digest
        )
        AND NOT EXISTS (
            SELECT 1 FROM profile_fact_waiting o
            WHERE o.owner_id = w.owner_id AND o.agent_id = w.agent_id
                AND o.category = w.category AND o.fact_key = w.fact_key AND o.value_digest = w.value_digest
                AND (o.starts > w.starts OR (o.starts = w.starts AND o.id > w.id))
        )
);

UPDATE profile_fact SET status = 'active', valid_until = NULL, superseded_by_id = NULL
WHERE id IN (
    SELECT w.id FROM profile_fact_waiting w
    WHERE (w.starts IS NULL OR w.starts <= strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
        AND NOT EXISTS (
            SELECT 1 FROM profile_fact a
            WHERE a.status IN ('active', 'candidate') AND a.owner_id = w.owner_id AND a.agent_id = w.agent_id
                AND a.category = w.category AND a.fact_key = w.fact_key
                AND (a.status = 'active' OR a.value_digest = w.value_digest)
        )
        AND NOT EXISTS (
            SELECT 1 FROM profile_fact_waiting o
            WHERE (o.starts IS NULL OR o.starts <= strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
                AND (o.superseded_by_id = w.superseded_by_id
                    OR (o.owner_id = w.owner_id AND o.agent_id = w.agent_id AND o.category = w.category AND o.fact_key = w.fact_key))
                AND (strftime('%Y-%m-%dT%H:%M:%fZ', o.updated_at) > strftime('%Y-%m-%dT%H:%M:%fZ', w.updated_at)
                    OR (strftime('%Y-%m-%dT%H:%M:%fZ', o.updated_at) = strftime('%Y-%m-%dT%H:%M:%fZ', w.updated_at) AND o.id > w.id))
        )
);

DROP TABLE profile_fact_waiting;

DELETE FROM profile_embedding WHERE fact_id IN (SELECT id FROM profile_fact WHERE status = 'scheduled');

CREATE UNIQUE INDEX profile_fact_live_uidx
    ON profile_fact(owner_id, agent_id, category, fact_key, value_digest)
    WHERE status IN ('candidate','active');

CREATE UNIQUE INDEX profile_fact_scheduled_uidx
    ON profile_fact(owner_id, agent_id, category, fact_key, value_digest)
    WHERE status = 'scheduled';

CREATE INDEX profile_fact_lookup_idx
    ON profile_fact(owner_id, agent_id, status, category, fact_key, valid_until, confidence DESC, id);

CREATE INDEX profile_fact_temporal_idx
    ON profile_fact(owner_id, agent_id, status, valid_from, valid_until);

CREATE INDEX profile_fact_superseded_idx
    ON profile_fact(superseded_by_id)
    WHERE superseded_by_id IS NOT NULL;

CREATE TRIGGER profile_fact_fts_insert AFTER INSERT ON profile_fact BEGIN INSERT INTO profile_fact_fts(rowid, fact_key, fact_value) VALUES (new.rowid, new.fact_key, new.fact_value); END;

CREATE TRIGGER profile_fact_fts_delete AFTER DELETE ON profile_fact BEGIN INSERT INTO profile_fact_fts(profile_fact_fts, rowid, fact_key, fact_value) VALUES ('delete', old.rowid, old.fact_key, old.fact_value); END;

CREATE TRIGGER profile_fact_fts_update AFTER UPDATE OF fact_key, fact_value ON profile_fact BEGIN INSERT INTO profile_fact_fts(profile_fact_fts, rowid, fact_key, fact_value) VALUES ('delete', old.rowid, old.fact_key, old.fact_value); INSERT INTO profile_fact_fts(rowid, fact_key, fact_value) VALUES (new.rowid, new.fact_key, new.fact_value); END;

CREATE TRIGGER profile_embedding_cleanup_update AFTER UPDATE OF status, owner_verified, faded_at, fact_key, fact_value ON profile_fact
WHEN new.status != 'active' OR new.owner_verified != 1 OR new.faded_at IS NOT NULL OR new.fact_key != old.fact_key OR new.fact_value != old.fact_value
BEGIN
    DELETE FROM profile_embedding WHERE fact_id = new.id;
END;

INSERT INTO profile_fact_fts(profile_fact_fts) VALUES ('rebuild');
`

const temporaryFactsStepVersion = 194

// A value with an end remembers the one it interrupts and the end that one had.
// A forgotten value remembers what it was, for an undo.
const temporaryFactsStepSQL = `
ALTER TABLE profile_fact ADD COLUMN resumes_id TEXT REFERENCES profile_fact(id) ON DELETE SET NULL;
ALTER TABLE profile_fact ADD COLUMN resumes_until TEXT;
ALTER TABLE profile_fact ADD COLUMN forgotten_status TEXT;

CREATE INDEX profile_fact_resumes_idx
    ON profile_fact(resumes_id)
    WHERE resumes_id IS NOT NULL;

CREATE INDEX profile_fact_statement_idx
    ON profile_fact(owner_id, agent_id, category, fact_key, value_digest);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "profile",
		SQL:  schemaSQL,
		Steps: []sqlite.Step{
			{Version: agentOriginStepVersion, SQL: agentOriginStepSQL},
			{Version: taintSourceStepVersion, SQL: taintSourceStepSQL},
			{Version: embeddingTableStepVersion, SQL: embeddingTableStepSQL},
			{Version: personCategoryStepVersion, SQL: personCategoryStepSQL},
			{Version: taxonomyCategoriesStepVersion, SQL: taxonomyCategoriesStepSQL},
			{Version: temporalMemoryStepVersion, SQL: temporalMemoryStepSQL},
			{Version: entityKindExpansionStepVersion, SQL: entityKindExpansionStepSQL, DisableForeignKeys: true},
			{Version: memoryPageStepVersion, SQL: memoryPageStepSQL},
			{Version: scheduledFactsStepVersion, SQL: scheduledFactsStepSQL, DisableForeignKeys: true},
			{Version: temporaryFactsStepVersion, SQL: temporaryFactsStepSQL},
		},
	}
}
