package delegation

import "github.com/anggasct/aura/internal/platform/sqlite"

const (
	SchemaOwnerName         = "delegation"
	delegationSchemaStepVer = 88
	schemaStep88SQL         = `
CREATE TABLE delegation_grant (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    parent_grant_id TEXT REFERENCES delegation_grant(id) ON DELETE CASCADE,
    actor_id TEXT NOT NULL,
    audience TEXT NOT NULL,
    scopes_json TEXT NOT NULL CHECK (json_valid(scopes_json)),
    task_id TEXT NOT NULL,
    depth INTEGER NOT NULL CHECK (depth >= 0 AND depth <= 3),
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0, 1)),
    taint_source TEXT NOT NULL DEFAULT '',
    expires_at TEXT NOT NULL,
    revoked_at TEXT,
    created_at TEXT NOT NULL
);

CREATE INDEX delegation_grant_parent_idx
    ON delegation_grant(parent_grant_id);

CREATE INDEX delegation_grant_owner_exp_idx
    ON delegation_grant(owner_id, expires_at);

CREATE TABLE delegation_token_jti (
    jti TEXT PRIMARY KEY,
    grant_id TEXT NOT NULL REFERENCES delegation_grant(id) ON DELETE CASCADE,
    audience TEXT NOT NULL,
    scopes_json TEXT NOT NULL CHECK (json_valid(scopes_json)),
    max_uses INTEGER NOT NULL DEFAULT 1 CHECK (max_uses >= 1),
    use_count INTEGER NOT NULL DEFAULT 0 CHECK (use_count >= 0 AND use_count <= max_uses),
    expires_at TEXT NOT NULL,
    revoked_at TEXT,
    created_at TEXT NOT NULL
);

CREATE INDEX delegation_token_jti_grant_idx
    ON delegation_token_jti(grant_id);

CREATE INDEX delegation_token_jti_exp_idx
    ON delegation_token_jti(expires_at);

CREATE TABLE action_receipt (
    id TEXT PRIMARY KEY,
    receipt_version TEXT NOT NULL DEFAULT 'aura-receipt.v1',
    owner_id TEXT NOT NULL,
    effect_intent_id TEXT NOT NULL UNIQUE,
    grant_id TEXT NOT NULL DEFAULT '',
    actor_chain_json TEXT NOT NULL CHECK (json_valid(actor_chain_json)),
    request_digest TEXT NOT NULL,
    outcome TEXT NOT NULL,
    settled_at TEXT NOT NULL,
    sig_alg TEXT NOT NULL CHECK (sig_alg IN ('ed25519', 'ecdsa_p256', 'ml_dsa_65')),
    signer_key_id TEXT NOT NULL,
    signer_pubkey_b64 TEXT NOT NULL,
    signature_b64 TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE INDEX action_receipt_owner_settled_idx
    ON action_receipt(owner_id, settled_at DESC);

CREATE INDEX action_receipt_grant_idx
    ON action_receipt(grant_id);
`
)

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: SchemaOwnerName,
		Steps: []sqlite.Step{
			{Version: delegationSchemaStepVer, SQL: schemaStep88SQL},
		},
	}
}
