package smarthome

import "github.com/anggasct/aura/internal/platform/sqlite"

const schemaStepVersion = 93

const schemaStep93SQL = `
CREATE TABLE smarthome_entity (
    entity_id TEXT PRIMARY KEY CHECK (length(trim(entity_id)) > 0),
    domain TEXT NOT NULL CHECK (length(trim(domain)) > 0),
    device_class TEXT NOT NULL DEFAULT '',
    area_id TEXT NOT NULL DEFAULT '',
    area_name TEXT NOT NULL DEFAULT '',
    friendly_name TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'allowed', 'revoked')),
    access_mode TEXT NOT NULL DEFAULT 'none' CHECK (access_mode IN ('none', 'read_only', 'control')),
    hazard_floor TEXT NOT NULL CHECK (hazard_floor IN ('informational', 'reversible_env', 'security_critical', 'physical_irreversible')),
    hazard_class TEXT NOT NULL CHECK (hazard_class IN ('informational', 'reversible_env', 'security_critical', 'physical_irreversible')),
    last_state TEXT NOT NULL DEFAULT '',
    last_attributes_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(last_attributes_json)),
    last_changed_at TEXT NOT NULL DEFAULT '',
    synced_at TEXT NOT NULL CHECK (length(trim(synced_at)) > 0),
    approved_at TEXT NOT NULL DEFAULT '',
    approved_by TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    CHECK (status = 'allowed' OR access_mode = 'none'),
    CHECK (status <> 'allowed' OR access_mode IN ('read_only', 'control'))
);

CREATE INDEX smarthome_entity_status_area_idx
    ON smarthome_entity(status, area_id, domain);

CREATE TABLE smarthome_rule (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    name TEXT NOT NULL CHECK (length(trim(name)) > 0),
    priority INTEGER NOT NULL DEFAULT 100 CHECK (priority >= 0 AND priority <= 10000),
    entity_filter_json TEXT NOT NULL CHECK (json_valid(entity_filter_json)),
    event_kind TEXT NOT NULL DEFAULT 'state_changed' CHECK (length(trim(event_kind)) > 0),
    predicate_json TEXT NOT NULL CHECK (json_valid(predicate_json)),
    script_skill_ref TEXT NOT NULL DEFAULT '',
    script_rel_path TEXT NOT NULL DEFAULT '',
    script_sha256 TEXT NOT NULL DEFAULT '' CHECK (script_sha256 = '' OR length(script_sha256) = 64),
    action_kind TEXT NOT NULL CHECK (action_kind IN ('noop', 'direct_notify', 'direct_actuate', 'escalate_turn')),
    action_config_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(action_config_json)),
    cooldown_seconds INTEGER NOT NULL DEFAULT 60 CHECK (cooldown_seconds >= 0 AND cooldown_seconds <= 86400),
    debounce_seconds INTEGER NOT NULL DEFAULT 0 CHECK (debounce_seconds >= 0 AND debounce_seconds <= 3600),
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    last_fired_at TEXT NOT NULL DEFAULT '',
    fire_count INTEGER NOT NULL DEFAULT 0 CHECK (fire_count >= 0),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE INDEX smarthome_rule_enabled_priority_idx
    ON smarthome_rule(enabled, priority ASC, id ASC);

CREATE TABLE smarthome_event_log (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    node_id TEXT NOT NULL DEFAULT 'smarthome:ha' CHECK (length(trim(node_id)) > 0),
    entity_id TEXT NOT NULL REFERENCES smarthome_entity(entity_id) ON DELETE CASCADE,
    event_kind TEXT NOT NULL CHECK (length(trim(event_kind)) > 0),
    dedupe_key TEXT NOT NULL CHECK (length(trim(dedupe_key)) > 0),
    outcome TEXT NOT NULL CHECK (outcome IN ('dropped', 'noop', 'notified', 'actuated', 'escalated')),
    rule_id TEXT NOT NULL DEFAULT '',
    payload_sha256 TEXT NOT NULL CHECK (length(payload_sha256) = 64),
    occurred_at TEXT NOT NULL CHECK (length(trim(occurred_at)) > 0),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    UNIQUE(node_id, dedupe_key)
);

CREATE INDEX smarthome_event_log_created_idx
    ON smarthome_event_log(created_at DESC, id DESC);

CREATE INDEX smarthome_event_log_entity_idx
    ON smarthome_event_log(entity_id, occurred_at DESC);

CREATE TABLE smarthome_entity_override (
    entity_id TEXT PRIMARY KEY REFERENCES smarthome_entity(entity_id) ON DELETE CASCADE,
    reason TEXT NOT NULL DEFAULT '',
    overridden_by TEXT NOT NULL CHECK (length(trim(overridden_by)) > 0),
    override_until TEXT NOT NULL CHECK (length(trim(override_until)) > 0),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0)
);

CREATE TABLE smarthome_action_receipt (
    idempotency_key TEXT PRIMARY KEY CHECK (length(trim(idempotency_key)) > 0),
    operation_id TEXT NOT NULL CHECK (length(trim(operation_id)) > 0),
    entity_id TEXT NOT NULL CHECK (length(trim(entity_id)) > 0),
    domain TEXT NOT NULL CHECK (length(trim(domain)) > 0),
    service TEXT NOT NULL CHECK (length(trim(service)) > 0),
    pre_call_state TEXT NOT NULL DEFAULT '',
    expected_state TEXT NOT NULL DEFAULT '',
    pre_call_last_changed TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0)
);

CREATE INDEX smarthome_action_receipt_created_idx
    ON smarthome_action_receipt(created_at ASC);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "smarthome",
		Steps: []sqlite.Step{
			{Version: schemaStepVersion, SQL: schemaStep93SQL},
		},
	}
}
