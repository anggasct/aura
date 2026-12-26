package knowledge

import (
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const schemaSQL = `
CREATE TABLE kb_collection (
    id TEXT PRIMARY KEY,
    generation INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    embedding_fingerprint TEXT
);

CREATE TABLE kb_source (
    rowid INTEGER PRIMARY KEY,
    id TEXT UNIQUE NOT NULL,
    collection TEXT NOT NULL REFERENCES kb_collection(id),
    kind TEXT NOT NULL CHECK (kind IN ('file','url')),
    uri TEXT NOT NULL,
    label TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    ingest_version INTEGER NOT NULL,
    ingested_at TEXT NOT NULL,
    UNIQUE (collection, uri)
);

CREATE TABLE kb_chunk (
    rowid INTEGER PRIMARY KEY,
    id TEXT UNIQUE NOT NULL,
    source_id TEXT NOT NULL REFERENCES kb_source(id) ON DELETE CASCADE,
    ordinal INTEGER NOT NULL,
    heading TEXT,
    content TEXT NOT NULL,
    scope TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    UNIQUE (source_id, ordinal)
);

CREATE VIRTUAL TABLE kb_chunk_fts USING fts5(
    content,
    heading,
    scope,
    content='kb_chunk',
    content_rowid='rowid',
    tokenize='porter unicode61 remove_diacritics 2'
);

CREATE TABLE kb_embedding (
    chunk_rowid INTEGER PRIMARY KEY REFERENCES kb_chunk(rowid) ON DELETE CASCADE,
    fingerprint TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    vector BLOB NOT NULL
);

CREATE INDEX kb_chunk_source_idx ON kb_chunk(source_id);

CREATE TRIGGER kb_chunk_fts_insert AFTER INSERT ON kb_chunk BEGIN INSERT INTO kb_chunk_fts(rowid, content, heading, scope) VALUES (new.rowid, new.content, new.heading, new.scope); END;

CREATE TRIGGER kb_chunk_fts_delete AFTER DELETE ON kb_chunk BEGIN INSERT INTO kb_chunk_fts(kb_chunk_fts, rowid, content, heading, scope) VALUES ('delete', old.rowid, old.content, old.heading, old.scope); END;

CREATE TRIGGER kb_chunk_fts_update AFTER UPDATE OF content, heading, scope ON kb_chunk BEGIN INSERT INTO kb_chunk_fts(kb_chunk_fts, rowid, content, heading, scope) VALUES ('delete', old.rowid, old.content, old.heading, old.scope); INSERT INTO kb_chunk_fts(rowid, content, heading, scope) VALUES (new.rowid, new.content, new.heading, new.scope); END;

INSERT INTO kb_chunk_fts(kb_chunk_fts, rank) VALUES ('secure-delete', 1);
`

const trustStepVersion = 33

const trustStepSQL = `
ALTER TABLE kb_collection ADD COLUMN trust TEXT NOT NULL DEFAULT 'untrusted' CHECK (trust IN ('untrusted','trusted'));

ALTER TABLE kb_collection ADD COLUMN trusted_at TEXT;

ALTER TABLE kb_source ADD COLUMN vouched_sha256 TEXT;

ALTER TABLE kb_source ADD COLUMN vouched_at TEXT;
`

const folderSyncStepVersion = 38

const defaultCollectionStepVersion = 160

const defaultCollectionStepSQL = `
ALTER TABLE kb_collection ADD COLUMN is_default   INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1));
ALTER TABLE kb_collection ADD COLUMN context_mode TEXT NOT NULL DEFAULT 'on_demand' CHECK (context_mode IN ('always','on_demand'));
CREATE UNIQUE INDEX kb_collection_default_uidx ON kb_collection(is_default) WHERE is_default = 1;

ALTER TABLE kb_source ADD COLUMN state       TEXT NOT NULL DEFAULT 'ready' CHECK (state IN ('pending','ingesting','ready','skipped','error'));
ALTER TABLE kb_source ADD COLUMN skip_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE kb_source ADD COLUMN artifact_id TEXT NOT NULL DEFAULT '';

INSERT OR IGNORE INTO kb_collection (id, generation, created_at, trust, is_default, context_mode)
VALUES ('my-documents', 0, '1970-01-01T00:00:00Z', 'untrusted', 1, 'on_demand');
`

const folderSyncStepSQL = `
CREATE TABLE kb_folder (
    id TEXT PRIMARY KEY,
    collection TEXT NOT NULL REFERENCES kb_collection(id) ON DELETE CASCADE,
    root_path TEXT NOT NULL,
    sync_interval_seconds INTEGER NOT NULL DEFAULT 0 CHECK (sync_interval_seconds >= 0),
    max_files INTEGER NOT NULL DEFAULT 500 CHECK (max_files >= 1 AND max_files <= 5000),
    created_at TEXT NOT NULL,
    last_synced_at TEXT,
    last_error TEXT,
    UNIQUE (collection, root_path)
);

CREATE INDEX kb_folder_collection_idx ON kb_folder(collection);

ALTER TABLE kb_source ADD COLUMN http_etag TEXT;

ALTER TABLE kb_source ADD COLUMN http_last_modified TEXT;

ALTER TABLE kb_source ADD COLUMN folder_id TEXT REFERENCES kb_folder(id) ON DELETE SET NULL;

CREATE INDEX kb_source_folder_idx ON kb_source(folder_id);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "knowledge",
		SQL:  schemaSQL,
		Steps: []sqlite.Step{
			{Version: trustStepVersion, SQL: trustStepSQL},
			{Version: folderSyncStepVersion, SQL: folderSyncStepSQL},
			{Version: defaultCollectionStepVersion, SQL: defaultCollectionStepSQL},
		},
	}
}
