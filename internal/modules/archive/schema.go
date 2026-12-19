package archive

import "github.com/anggasct/aura/internal/platform/sqlite"

const archiveSchemaStepVersion = 102

const schemaStep102SQL = `
CREATE TABLE archive_tombstone (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    seq INTEGER NOT NULL CHECK (seq > 0),
    target_kind TEXT NOT NULL CHECK (target_kind IN ('session','memory_document','profile_fact','artifact','entity','playbook')),
    target_id TEXT NOT NULL CHECK (length(trim(target_id)) > 0),
    reason TEXT NOT NULL DEFAULT '',
    prev_tombstone_sha256 TEXT NOT NULL CHECK (length(prev_tombstone_sha256) = 64),
    entry_sha256 TEXT NOT NULL UNIQUE CHECK (length(entry_sha256) = 64),
    sig_alg TEXT NOT NULL CHECK (length(trim(sig_alg)) > 0),
    signer_key_id TEXT NOT NULL CHECK (length(trim(signer_key_id)) > 0),
    signature_b64 TEXT NOT NULL CHECK (length(trim(signature_b64)) > 0),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    UNIQUE (owner_id, seq),
    UNIQUE (owner_id, prev_tombstone_sha256)
);

CREATE TABLE archive_audit_log (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    action TEXT NOT NULL CHECK (action IN ('export','verify','import','rewrap','forget','rebuild_indices')),
    archive_id TEXT NOT NULL DEFAULT '',
    manifest_sha256 TEXT NOT NULL DEFAULT '',
    crypto_suite TEXT NOT NULL DEFAULT '',
    record_count INTEGER NOT NULL DEFAULT 0 CHECK (record_count >= 0),
    artifact_count INTEGER NOT NULL DEFAULT 0 CHECK (artifact_count >= 0),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0)
);

CREATE INDEX archive_tombstone_owner_seq_idx ON archive_tombstone(owner_id, seq);
CREATE INDEX archive_tombstone_owner_created_idx ON archive_tombstone(owner_id, created_at, id);
CREATE INDEX archive_tombstone_target_idx ON archive_tombstone(owner_id, target_kind, target_id);
CREATE INDEX archive_audit_log_owner_created_idx ON archive_audit_log(owner_id, created_at DESC, id DESC);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "archive",
		Steps: []sqlite.Step{
			{Version: archiveSchemaStepVersion, SQL: schemaStep102SQL},
		},
	}
}
