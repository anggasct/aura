package smarthome

import "github.com/anggasct/aura/internal/platform/sqlite"

const (
	schemaStepVersion    = 96
	schemaStep156Version = 156
)

const schemaStep156SQL = `
ALTER TABLE smarthome_entity ADD COLUMN custom_name TEXT NOT NULL DEFAULT '';
ALTER TABLE smarthome_entity ADD COLUMN missing_since TEXT NOT NULL DEFAULT '';
ALTER TABLE smarthome_entity ADD COLUMN available INTEGER NOT NULL DEFAULT 1 CHECK (available IN (0, 1));
ALTER TABLE smarthome_entity ADD COLUMN scene_last_used_at TEXT NOT NULL DEFAULT '';
ALTER TABLE smarthome_entity ADD COLUMN scene_use_count INTEGER NOT NULL DEFAULT 0 CHECK (scene_use_count >= 0);

CREATE TABLE home_connection_meta (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    ha_version TEXT NOT NULL DEFAULT '',
    ha_location_name TEXT NOT NULL DEFAULT '',
    ha_unit_system TEXT NOT NULL DEFAULT '°C',
    owner_unit_override TEXT NOT NULL DEFAULT '' CHECK (owner_unit_override IN ('', 'C', 'F')),
    ha_timezone TEXT NOT NULL DEFAULT '',
    ha_latitude REAL,
    ha_longitude REAL,
    disconnected_at TEXT NOT NULL DEFAULT '',
    last_sync_at TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE TABLE home_rule (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    name TEXT NOT NULL CHECK (length(trim(name)) > 0),
    source_origin TEXT NOT NULL DEFAULT 'unified' CHECK (source_origin IN ('smarthome', 'ambient', 'unified')),
    priority INTEGER NOT NULL DEFAULT 100 CHECK (priority >= 0 AND priority <= 10000),
    stop_on_match INTEGER NOT NULL DEFAULT 0 CHECK (stop_on_match IN (0, 1)),
    trigger_kind TEXT NOT NULL CHECK (trigger_kind IN ('state_changed', 'ambient_event', 'duration_hold', 'solar', 'schedule')),
    trigger_config_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(trigger_config_json)),
    conditions_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(conditions_json)),
    script_skill_ref TEXT NOT NULL DEFAULT '',
    script_rel_path TEXT NOT NULL DEFAULT '',
    script_sha256 TEXT NOT NULL DEFAULT '' CHECK (script_sha256 = '' OR length(script_sha256) = 64),
    actions_json TEXT NOT NULL CHECK (json_valid(actions_json)),
    cooldown_seconds INTEGER NOT NULL DEFAULT 60 CHECK (cooldown_seconds >= 0 AND cooldown_seconds <= 86400),
    debounce_seconds INTEGER NOT NULL DEFAULT 0 CHECK (debounce_seconds >= 0 AND debounce_seconds <= 3600),
    override_cooldown_seconds INTEGER NOT NULL DEFAULT 1800 CHECK (override_cooldown_seconds >= 0 AND override_cooldown_seconds <= 86400),
    urgent_night_ring INTEGER NOT NULL DEFAULT 0 CHECK (urgent_night_ring IN (0, 1)),
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    paused_reason TEXT NOT NULL DEFAULT '',
    last_run_at TEXT NOT NULL DEFAULT '',
    last_outcome TEXT NOT NULL DEFAULT '',
    last_skip_reason TEXT NOT NULL DEFAULT '',
    fire_count INTEGER NOT NULL DEFAULT 0 CHECK (fire_count >= 0),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE INDEX home_rule_eval_idx ON home_rule(enabled, trigger_kind, priority ASC, id ASC);

CREATE TABLE home_rule_pending_timer (
    rule_id TEXT NOT NULL REFERENCES home_rule(id) ON DELETE CASCADE,
    entity_id TEXT NOT NULL CHECK (length(trim(entity_id)) > 0),
    condition_hash TEXT NOT NULL CHECK (length(condition_hash) = 64),
    started_at TEXT NOT NULL CHECK (length(trim(started_at)) > 0),
    due_at TEXT NOT NULL CHECK (length(trim(due_at)) > 0),
    PRIMARY KEY (rule_id, entity_id)
);

CREATE INDEX home_rule_pending_timer_due_idx ON home_rule_pending_timer(due_at ASC);

INSERT INTO home_rule (
    id, owner_id, name, source_origin, priority, stop_on_match,
    trigger_kind, trigger_config_json, conditions_json,
    script_skill_ref, script_rel_path, script_sha256,
    actions_json, cooldown_seconds, debounce_seconds,
    enabled, last_run_at, fire_count, created_at, updated_at
)
SELECT
    id, owner_id, name, 'smarthome', priority, 1,
    'state_changed',
    json_object('entity_filter', json(entity_filter_json), 'event_kind', event_kind),
    predicate_json,
    script_skill_ref, script_rel_path, script_sha256,
    json_array(json_object('action_kind', action_kind, 'action_config', json(action_config_json))),
    cooldown_seconds, debounce_seconds,
    enabled, last_fired_at, fire_count, created_at, updated_at
FROM smarthome_rule;
`

const schemaStep96SQL = `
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
			{Version: schemaStepVersion, SQL: schemaStep96SQL},
			{Version: schemaStep156Version, SQL: schemaStep156SQL},
		},
	}
}
