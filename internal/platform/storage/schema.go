package storage

import (
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	schemaStep161Ver = 161
	schemaStep187Ver = 187
	schemaSQL        = `
CREATE TABLE blob (
    digest TEXT PRIMARY KEY,
    size_bytes INTEGER NOT NULL CHECK (size_bytes >= 0),
    media_type TEXT NOT NULL,
    relative_path TEXT NOT NULL UNIQUE,
    created_at TEXT NOT NULL
);

CREATE TABLE artifact_ref (
    id TEXT PRIMARY KEY,
    blob_digest TEXT NOT NULL REFERENCES blob(digest) ON DELETE RESTRICT,
    session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
    event_id TEXT REFERENCES runtime_event(id) ON DELETE SET NULL,
    filename TEXT NOT NULL,
    metadata_json TEXT NOT NULL DEFAULT '{}',
    created_at TEXT NOT NULL
);

CREATE INDEX artifact_ref_session_idx ON artifact_ref(session_id, created_at, id);
`
	schemaStep161SQL = `
CREATE TABLE storage_meta (
    key TEXT PRIMARY KEY CHECK (length(trim(key)) > 0),
    value TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

INSERT OR IGNORE INTO storage_meta (key, value, updated_at)
VALUES ('data_epoch', '1', strftime('%Y-%m-%dT%H:%M:%fZ', 'now'));

CREATE TABLE erased_blob (
    digest TEXT PRIMARY KEY CHECK (length(digest) = 64),
    reason TEXT NOT NULL CHECK (reason IN (
        'principal_erase', 'archive_forget', 'voice_retention',
        'meeting_purge', 'bot_document_delete', 'memory_delete', 'owner_erase_all'
    )),
    erased_at TEXT NOT NULL
);

CREATE TABLE backup_place (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    kind TEXT NOT NULL CHECK (kind IN ('device', 'folder')),
    device_id TEXT NOT NULL DEFAULT '',
    folder_path TEXT NOT NULL DEFAULT '',
    x25519_pub_b64 TEXT NOT NULL CHECK (length(trim(x25519_pub_b64)) > 0),
    kdf_salt_b64 TEXT NOT NULL CHECK (length(trim(kdf_salt_b64)) > 0),
    kdf_params_json TEXT NOT NULL CHECK (json_valid(kdf_params_json)),
    blob_name_key_enc BLOB NOT NULL,
    last_set_id TEXT NOT NULL DEFAULT '',
    last_synced_at TEXT NOT NULL DEFAULT '',
    last_seen_at TEXT NOT NULL DEFAULT '',
    last_words_verified_at TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL DEFAULT 'ready' CHECK (state IN ('pending_confirm', 'ready', 'away', 'error')),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    CHECK ((kind = 'device' AND device_id <> '' AND folder_path = '') OR (kind = 'folder' AND folder_path <> '' AND device_id = ''))
);
`
	schemaStep187SQL = `
CREATE TABLE artifact_ref_new (
    id TEXT PRIMARY KEY,
    blob_digest TEXT NOT NULL REFERENCES blob(digest) ON DELETE RESTRICT,
    session_id TEXT REFERENCES session(id) ON DELETE SET NULL,
    event_id TEXT REFERENCES runtime_event(id) ON DELETE SET NULL,
    filename TEXT NOT NULL,
    metadata_json TEXT NOT NULL DEFAULT '{}',
    created_at TEXT NOT NULL
);
INSERT INTO artifact_ref_new (id, blob_digest, session_id, event_id, filename, metadata_json, created_at)
SELECT id, blob_digest, NULLIF(session_id, ''), event_id, filename, metadata_json, created_at FROM artifact_ref;
DROP TABLE artifact_ref;
ALTER TABLE artifact_ref_new RENAME TO artifact_ref;
CREATE INDEX artifact_ref_session_idx ON artifact_ref(session_id, created_at, id);
`
)

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "storage",
		SQL:  schemaSQL,
		Steps: []sqlite.Step{
			{Version: schemaStep161Ver, SQL: schemaStep161SQL},
			{Version: schemaStep187Ver, SQL: schemaStep187SQL, DisableForeignKeys: true},
		},
	}
}
