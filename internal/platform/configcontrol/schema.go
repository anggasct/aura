package configcontrol

import "github.com/anggasct/aura/internal/platform/sqlite"

const (
	SchemaOwnerName  = "configcontrol"
	schemaStepVer    = 106
	schemaStep138Ver = 138
	schemaStep162Ver = 162
	schemaStep165Ver = 165
	schemaStep106SQL = `
CREATE TABLE config_revision (
    revision INTEGER PRIMARY KEY AUTOINCREMENT,
    parent_revision INTEGER NOT NULL DEFAULT 0 CHECK (parent_revision >= 0),
    mesh_scope TEXT NOT NULL DEFAULT 'global' CHECK (mesh_scope IN ('global', 'node_local')),
    patch_json TEXT NOT NULL CHECK (json_valid(patch_json)),
    snapshot_json TEXT NOT NULL CHECK (json_valid(snapshot_json)),
    snapshot_sha256 TEXT NOT NULL,
    tier_applied INTEGER NOT NULL CHECK (tier_applied IN (1, 2)),
    restart_required INTEGER NOT NULL DEFAULT 0 CHECK (restart_required IN (0, 1)),
    biometric_verified INTEGER NOT NULL DEFAULT 0 CHECK (biometric_verified IN (0, 1)),
    reason TEXT NOT NULL DEFAULT '',
    actor_principal_id TEXT NOT NULL,
    actor_device_id TEXT NOT NULL DEFAULT '',
    rollback_from_revision INTEGER NOT NULL DEFAULT 0 CHECK (rollback_from_revision >= 0),
    hlc_ts TEXT NOT NULL DEFAULT '',
    owner_sig_alg TEXT NOT NULL DEFAULT '' CHECK (owner_sig_alg IN ('', 'ed25519', 'ecdsa_p256', 'ml_dsa_65')),
    owner_sig_b64 TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE INDEX idx_config_revision_scope_created
    ON config_revision(mesh_scope, created_at DESC);

CREATE TABLE config_active (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    active_revision INTEGER NOT NULL DEFAULT 0 REFERENCES config_revision(revision),
    global_revision INTEGER NOT NULL DEFAULT 0 CHECK (global_revision >= 0),
    node_local_revision INTEGER NOT NULL DEFAULT 0 CHECK (node_local_revision >= 0),
    pending_restart INTEGER NOT NULL DEFAULT 0 CHECK (pending_restart IN (0, 1)),
    pending_restart_fields_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(pending_restart_fields_json)),
    updated_at TEXT NOT NULL
);

CREATE TABLE secret_vault (
    name TEXT PRIMARY KEY,
    wrapped_dek BLOB NOT NULL,
    dek_nonce BLOB NOT NULL,
    ciphertext BLOB NOT NULL,
    value_nonce BLOB NOT NULL,
    key_version INTEGER NOT NULL DEFAULT 1 CHECK (key_version >= 1),
    fingerprint TEXT NOT NULL,
    mesh_scope TEXT NOT NULL DEFAULT 'global' CHECK (mesh_scope IN ('global', 'node_local')),
    updated_at TEXT NOT NULL,
    updated_by TEXT NOT NULL
);

CREATE TABLE app_config_challenge (
    nonce TEXT PRIMARY KEY,
    device_id TEXT NOT NULL,
    owner_id TEXT NOT NULL,
    action_kind TEXT NOT NULL CHECK (action_kind IN ('config_apply', 'config_rollback', 'config_import', 'secret_write', 'secret_delete', 'system_restart')),
    base_revision INTEGER NOT NULL CHECK (base_revision >= 0),
    payload_sha256 TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    consumed_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE INDEX idx_app_config_challenge_device_expires
    ON app_config_challenge(device_id, expires_at);

CREATE TABLE app_webauthn_credential (
    credential_id_b64 TEXT PRIMARY KEY,
    device_id TEXT NOT NULL REFERENCES app_device(id) ON DELETE CASCADE,
    owner_id TEXT NOT NULL,
    public_key_cose BLOB NOT NULL,
    aaguid TEXT NOT NULL DEFAULT '',
    sign_count INTEGER NOT NULL DEFAULT 0 CHECK (sign_count >= 0),
    transports_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(transports_json)),
    created_at TEXT NOT NULL,
    last_used_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX idx_app_webauthn_credential_device
    ON app_webauthn_credential(device_id);

CREATE TABLE app_setup_token (
    token_sha256 TEXT PRIMARY KEY,
    expires_at TEXT NOT NULL,
    consumed_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);
`
	schemaStep138SQL = `
CREATE TABLE app_system_update_challenge (
    nonce TEXT PRIMARY KEY,
    device_id TEXT NOT NULL,
    owner_id TEXT NOT NULL,
    action TEXT NOT NULL CHECK (action IN ('apply', 'rollback')),
    target_version TEXT NOT NULL,
    target_sha256 TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    consumed_at TEXT,
    created_at TEXT NOT NULL
);

CREATE INDEX idx_app_system_update_challenge_expires
    ON app_system_update_challenge (expires_at);
`
	schemaStep162SQL = `
CREATE TABLE app_config_challenge_v162 (
    nonce TEXT PRIMARY KEY,
    device_id TEXT NOT NULL,
    owner_id TEXT NOT NULL,
    action_kind TEXT NOT NULL CHECK (action_kind IN (
        'config_apply', 'config_rollback', 'config_import',
        'secret_write', 'secret_delete', 'system_restart',
        'backup_go_back', 'backup_place', 'backup_save',
        'update_auto', 'improve_level'
    )),
    base_revision INTEGER NOT NULL CHECK (base_revision >= 0),
    payload_sha256 TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    consumed_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

INSERT INTO app_config_challenge_v162 (nonce, device_id, owner_id, action_kind, base_revision, payload_sha256, expires_at, consumed_at, created_at)
SELECT nonce, device_id, owner_id, action_kind, base_revision, payload_sha256, expires_at, consumed_at, created_at
FROM app_config_challenge;

DROP TABLE app_config_challenge;

ALTER TABLE app_config_challenge_v162 RENAME TO app_config_challenge;

CREATE INDEX idx_app_config_challenge_device_expires
    ON app_config_challenge(device_id, expires_at);
`
	schemaStep165SQL = `
ALTER TABLE secret_vault ADD COLUMN last_used_day TEXT NOT NULL DEFAULT '';

CREATE TABLE app_config_challenge_v165 (
    nonce TEXT PRIMARY KEY,
    device_id TEXT NOT NULL,
    owner_id TEXT NOT NULL,
    action_kind TEXT NOT NULL CHECK (action_kind IN (
        'config_apply', 'config_rollback', 'config_import',
        'secret_write', 'secret_delete', 'system_restart',
        'backup_go_back', 'backup_place', 'backup_save',
        'update_auto', 'improve_level',
        'config_undo', 'api_key_manage', 'data_copy',
        'data_import', 'data_erase', 'webauthn_delete'
    )),
    base_revision INTEGER NOT NULL CHECK (base_revision >= 0),
    payload_sha256 TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    consumed_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

INSERT INTO app_config_challenge_v165 (nonce, device_id, owner_id, action_kind, base_revision, payload_sha256, expires_at, consumed_at, created_at)
SELECT nonce, device_id, owner_id, action_kind, base_revision, payload_sha256, expires_at, consumed_at, created_at
FROM app_config_challenge;

DROP TABLE app_config_challenge;

ALTER TABLE app_config_challenge_v165 RENAME TO app_config_challenge;

CREATE INDEX idx_app_config_challenge_device_expires
    ON app_config_challenge(device_id, expires_at);
`
)

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: SchemaOwnerName,
		Steps: []sqlite.Step{
			{Version: schemaStepVer, SQL: schemaStep106SQL},
			{Version: schemaStep138Ver, SQL: schemaStep138SQL},
			{Version: schemaStep162Ver, SQL: schemaStep162SQL, DisableForeignKeys: true},
			{Version: schemaStep165Ver, SQL: schemaStep165SQL, DisableForeignKeys: true},
		},
	}
}
