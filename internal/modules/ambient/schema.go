package ambient

import "github.com/anggasct/aura/internal/platform/sqlite"

const (
	schemaStepVersion    = 107
	schemaStep155Version = 155
)

const schemaStep155SQL = `
ALTER TABLE ambient_node ADD COLUMN area_id TEXT NOT NULL DEFAULT '';
ALTER TABLE ambient_node ADD COLUMN area_name TEXT NOT NULL DEFAULT '';
ALTER TABLE ambient_node ADD COLUMN custom_name TEXT NOT NULL DEFAULT '';
ALTER TABLE ambient_node ADD COLUMN access_choice TEXT NOT NULL DEFAULT 'not_at_all'
    CHECK (access_choice IN ('not_at_all', 'may_look', 'may_switch', 'asks_me'));
ALTER TABLE ambient_node ADD COLUMN missing_since TEXT NOT NULL DEFAULT '';
ALTER TABLE ambient_node ADD COLUMN max_hazard_class TEXT NOT NULL DEFAULT 'informational'
    CHECK (max_hazard_class IN ('informational', 'reversible_env', 'security_critical', 'physical_irreversible'));
`

const schemaStep107SQL = `
CREATE TABLE ambient_node (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    device_id TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL CHECK (length(trim(name)) > 0),
    node_class TEXT NOT NULL CHECK (node_class IN ('mobile', 'desktop', 'wearable', 'spatial_ar', 'smart_home', 'embodied_robot')),
    pubkey_alg TEXT NOT NULL CHECK (pubkey_alg IN ('ed25519', 'ecdsa_p256', 'ml_dsa_65')),
    pubkey_b64 TEXT NOT NULL CHECK (length(trim(pubkey_b64)) > 0),
    capabilities_sha256 TEXT NOT NULL CHECK (length(capabilities_sha256) = 64),
    capabilities_json TEXT NOT NULL CHECK (json_valid(capabilities_json)),
    status TEXT NOT NULL CHECK (status IN ('pending', 'active', 'revoked')),
    last_seen_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE INDEX ambient_node_owner_status_idx
    ON ambient_node(owner_id, status);

CREATE TABLE ambient_rule (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    name TEXT NOT NULL CHECK (length(trim(name)) > 0),
    node_filter_json TEXT NOT NULL CHECK (json_valid(node_filter_json)),
    event_kind TEXT NOT NULL CHECK (length(trim(event_kind)) > 0),
    predicate_json TEXT NOT NULL CHECK (json_valid(predicate_json)),
    script_skill_ref TEXT NOT NULL DEFAULT '',
    action_kind TEXT NOT NULL CHECK (action_kind IN ('noop', 'direct_notify', 'direct_actuate', 'escalate_turn')),
    action_config_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(action_config_json)),
    cooldown_seconds INTEGER NOT NULL DEFAULT 60 CHECK (cooldown_seconds >= 0),
    last_fired_at TEXT NOT NULL DEFAULT '',
    enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE INDEX ambient_rule_owner_event_idx
    ON ambient_rule(owner_id, event_kind, enabled);

CREATE TABLE ambient_event_log (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    node_id TEXT NOT NULL REFERENCES ambient_node(id) ON DELETE CASCADE,
    event_kind TEXT NOT NULL CHECK (length(trim(event_kind)) > 0),
    dedupe_key TEXT NOT NULL CHECK (length(trim(dedupe_key)) > 0),
    occurred_at TEXT NOT NULL CHECK (length(trim(occurred_at)) > 0),
    outcome TEXT NOT NULL CHECK (outcome IN ('dropped', 'noop', 'notified', 'actuated', 'escalated')),
    payload_sha256 TEXT NOT NULL CHECK (length(payload_sha256) = 64),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    UNIQUE (node_id, dedupe_key)
);

CREATE INDEX ambient_event_log_created_idx
    ON ambient_event_log(created_at);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "ambient",
		Steps: []sqlite.Step{
			{Version: schemaStepVersion, SQL: schemaStep107SQL},
			{Version: schemaStep155Version, SQL: schemaStep155SQL},
		},
	}
}
