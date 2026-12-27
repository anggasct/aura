package federation

import "github.com/anggasct/aura/internal/platform/sqlite"

const (
	federationSchemaStepVersion    = 87
	federationSchemaStep174Version = 181
)

const schemaStep174SQL = `
ALTER TABLE a2a_peer ADD COLUMN verified_origin TEXT NOT NULL DEFAULT '';
ALTER TABLE a2a_peer ADD COLUMN pinned_pubkey_alg TEXT NOT NULL DEFAULT '' CHECK (pinned_pubkey_alg IN ('', 'ed25519', 'ecdsa_p256'));
ALTER TABLE a2a_peer ADD COLUMN pinned_pubkey_b64 TEXT NOT NULL DEFAULT '';

CREATE TABLE a2a_peer_grant (
    id                    TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    owner_id              TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    peer_id               TEXT NOT NULL REFERENCES a2a_peer(id) ON DELETE CASCADE,
    verified_origin       TEXT NOT NULL CHECK (length(trim(verified_origin)) > 0),
    pinned_pubkey_alg     TEXT NOT NULL CHECK (pinned_pubkey_alg IN ('ed25519', 'ecdsa_p256')),
    pinned_pubkey_b64     TEXT NOT NULL CHECK (length(trim(pinned_pubkey_b64)) > 0),
    scopes_json           TEXT NOT NULL CHECK (json_valid(scopes_json)),
    sentence              TEXT NOT NULL CHECK (length(trim(sentence)) BETWEEN 1 AND 500),
    depth                 INTEGER NOT NULL DEFAULT 0 CHECK (depth = 0),
    expires_at            TEXT NOT NULL CHECK (length(trim(expires_at)) > 0),
    revoked_at            TEXT NOT NULL DEFAULT '',
    revoked_by            TEXT NOT NULL DEFAULT '',
    created_at            TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at            TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);
CREATE INDEX a2a_peer_grant_owner_active_idx ON a2a_peer_grant(owner_id, peer_id, revoked_at, expires_at);
`

const schemaStep87SQL = `
CREATE TABLE a2a_peer (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    name TEXT NOT NULL,
    card_url TEXT NOT NULL,
    card_digest TEXT NOT NULL CHECK (card_digest LIKE 'sha256:%' AND length(card_digest) = 71),
    card_json TEXT NOT NULL CHECK (json_valid(card_json)),
    status TEXT NOT NULL CHECK (status IN ('quarantined', 'approved', 'revoked')),
    allowed_scopes_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_scopes_json)),
    auth_type TEXT NOT NULL DEFAULT 'none' CHECK (auth_type IN ('none', 'bearer', 'header')),
    credential_ref TEXT NOT NULL DEFAULT '',
    max_calls_per_hour INTEGER NOT NULL DEFAULT 30 CHECK (max_calls_per_hour >= 1),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE (owner_id, name)
);

CREATE TABLE a2a_task (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    direction TEXT NOT NULL CHECK (direction IN ('inbound', 'outbound')),
    peer_id TEXT REFERENCES a2a_peer(id) ON DELETE SET NULL,
    persona_id TEXT NOT NULL,
    external_task_id TEXT NOT NULL DEFAULT '',
    idempotency_key TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK (state IN ('submitted', 'working', 'input_required', 'completed', 'failed', 'canceled')),
    effect_intent_id TEXT NOT NULL DEFAULT '',
    tainted INTEGER NOT NULL CHECK (tainted IN (0, 1)),
    taint_source TEXT NOT NULL DEFAULT '',
    summary TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX idx_a2a_task_owner_state_updated
    ON a2a_task(owner_id, state, updated_at DESC);

CREATE INDEX idx_a2a_task_peer_external
    ON a2a_task(peer_id, external_task_id)
    WHERE external_task_id <> '';

CREATE UNIQUE INDEX idx_a2a_task_owner_idempotency
    ON a2a_task(owner_id, idempotency_key)
    WHERE idempotency_key <> '';
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "federation",
		Steps: []sqlite.Step{
			{Version: federationSchemaStepVersion, SQL: schemaStep87SQL},
			{Version: federationSchemaStep174Version, SQL: schemaStep174SQL},
		},
	}
}
