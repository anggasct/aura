package federation

import "github.com/anggasct/aura/internal/platform/sqlite"

const federationSchemaStepVersion = 87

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
		},
	}
}
