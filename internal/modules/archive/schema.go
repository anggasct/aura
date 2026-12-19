package archive

import "github.com/anggasct/aura/internal/platform/sqlite"

const archiveSchemaStepVersion = 85

const schemaStep85SQL = `
CREATE TABLE archive_tombstone (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    target_kind TEXT NOT NULL CHECK (target_kind IN ('session','memory_document','profile_fact','artifact','entity','playbook')),
    target_id TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    prev_tombstone_sha256 TEXT NOT NULL,
    entry_sha256 TEXT NOT NULL UNIQUE,
    sig_alg TEXT NOT NULL,
    signer_key_id TEXT NOT NULL,
    signature_b64 TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE TABLE archive_audit_log (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    action TEXT NOT NULL CHECK (action IN ('export','verify','import','rewrap','forget','rebuild_indices')),
    archive_id TEXT NOT NULL DEFAULT '',
    manifest_sha256 TEXT NOT NULL DEFAULT '',
    crypto_suite TEXT NOT NULL DEFAULT '',
    record_count INTEGER NOT NULL DEFAULT 0,
    artifact_count INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
);

CREATE INDEX archive_tombstone_owner_created_idx ON archive_tombstone(owner_id, created_at, id);
CREATE INDEX archive_tombstone_target_idx ON archive_tombstone(owner_id, target_kind, target_id);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "archive",
		Steps: []sqlite.Step{
			{Version: archiveSchemaStepVersion, SQL: schemaStep85SQL},
		},
	}
}
