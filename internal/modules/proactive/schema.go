package proactive

import "github.com/anggasct/aura/internal/platform/sqlite"

const schemaStepVersion = 59

const schemaStep59SQL = `
CREATE TABLE proactive_state (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    enabled INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    interval_seconds INTEGER NOT NULL DEFAULT 1800 CHECK (interval_seconds >= 60 AND interval_seconds <= 86400),
    timezone TEXT NOT NULL DEFAULT 'UTC' CHECK (length(trim(timezone)) > 0),
    destination_alias TEXT NOT NULL DEFAULT '',
    morning_brief_time TEXT NOT NULL DEFAULT '',
    evening_brief_time TEXT NOT NULL DEFAULT '',
    brief_topics_json TEXT NOT NULL DEFAULT '[]',
    enabled_sources_json TEXT NOT NULL DEFAULT '["approvals","workflows","schedule","email"]',
    urgent_rules_json TEXT NOT NULL DEFAULT '[]',
    last_check_at TEXT NOT NULL DEFAULT '',
    last_morning_brief_day TEXT NOT NULL DEFAULT '',
    last_evening_brief_day TEXT NOT NULL DEFAULT '',
    budget_paused_window TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE TABLE proactive_trigger (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL CHECK (length(trim(name)) > 0),
    kind TEXT NOT NULL CHECK (kind IN ('conditional', 'one_off', 'recurring')),
    state TEXT NOT NULL CHECK (state IN ('active', 'paused', 'fired', 'expired', 'deleted')),
    source TEXT NOT NULL CHECK (length(trim(source)) > 0),
    condition_json TEXT NOT NULL,
    priority TEXT NOT NULL DEFAULT 'info' CHECK (priority IN ('info', 'warning', 'urgent')),
    schedule_expr TEXT NOT NULL DEFAULT '',
    fire_at TEXT NOT NULL DEFAULT '',
    expires_at TEXT NOT NULL DEFAULT '',
    cooldown_seconds INTEGER NOT NULL DEFAULT 0 CHECK (cooldown_seconds >= 0),
    last_evaluated_at TEXT NOT NULL DEFAULT '',
    last_fired_at TEXT NOT NULL DEFAULT '',
    fire_count INTEGER NOT NULL DEFAULT 0 CHECK (fire_count >= 0),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE INDEX proactive_trigger_state_idx ON proactive_trigger(state, source);

CREATE TABLE proactive_finding (
    fingerprint TEXT PRIMARY KEY,
    source TEXT NOT NULL,
    external_id TEXT NOT NULL,
    category TEXT NOT NULL,
    priority TEXT NOT NULL CHECK (priority IN ('info', 'warning', 'urgent')),
    title TEXT NOT NULL,
    summary TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('reported', 'suppressed', 'resolved')),
    first_seen_at TEXT NOT NULL,
    last_seen_at TEXT NOT NULL,
    reported_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX proactive_finding_seen_idx ON proactive_finding(last_seen_at);

CREATE TABLE proactive_suppression (
    id TEXT PRIMARY KEY,
    source TEXT NOT NULL DEFAULT '',
    category TEXT NOT NULL DEFAULT '',
    pattern TEXT NOT NULL CHECK (length(trim(pattern)) > 0),
    match_type TEXT NOT NULL DEFAULT 'contains' CHECK (match_type IN ('fingerprint', 'contains', 'exact')),
    reason TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0)
);

CREATE TABLE proactive_source_health (
    source TEXT PRIMARY KEY,
    consecutive_failures INTEGER NOT NULL DEFAULT 0 CHECK (consecutive_failures >= 0),
    last_error_code TEXT NOT NULL DEFAULT '',
    last_success_at TEXT NOT NULL DEFAULT '',
    last_failure_at TEXT NOT NULL DEFAULT '',
    alerted_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE proactive_check_log (
    id TEXT PRIMARY KEY,
    kind TEXT NOT NULL CHECK (kind IN ('periodic', 'morning_brief', 'evening_brief', 'trigger_eval', 'manual')),
    started_at TEXT NOT NULL,
    finished_at TEXT NOT NULL,
    outcome TEXT NOT NULL CHECK (outcome IN ('silent', 'notified', 'budget_paused', 'failed')),
    sources_json TEXT NOT NULL,
    findings_count INTEGER NOT NULL DEFAULT 0 CHECK (findings_count >= 0),
    notified_count INTEGER NOT NULL DEFAULT 0 CHECK (notified_count >= 0),
    reason TEXT NOT NULL,
    broadcast_id TEXT NOT NULL DEFAULT ''
);

CREATE INDEX proactive_check_log_started_idx ON proactive_check_log(started_at DESC, id DESC);
`

const goalsHandoffStepVersion = 63

const schemaStep63SQL = `
ALTER TABLE proactive_trigger
    ADD COLUMN consumer_ref TEXT NOT NULL DEFAULT '';

ALTER TABLE proactive_trigger
    ADD COLUMN delivery_mode TEXT NOT NULL DEFAULT 'notify'
    CHECK (delivery_mode IN ('notify', 'handoff'));

ALTER TABLE proactive_trigger
    ADD COLUMN last_state_key TEXT NOT NULL DEFAULT '';

CREATE INDEX proactive_trigger_consumer_idx
    ON proactive_trigger(consumer_ref, state);

CREATE TABLE proactive_trigger_handoff (
    id TEXT PRIMARY KEY,
    trigger_id TEXT NOT NULL REFERENCES proactive_trigger(id) ON DELETE CASCADE,
    consumer_ref TEXT NOT NULL CHECK (length(trim(consumer_ref)) > 0),
    fire_count INTEGER NOT NULL CHECK (fire_count > 0),
    fired_at TEXT NOT NULL CHECK (length(trim(fired_at)) > 0),
    untrusted INTEGER NOT NULL DEFAULT 0 CHECK (untrusted IN (0, 1)),
    payload_json TEXT NOT NULL CHECK (json_valid(payload_json)),
    acked_at TEXT NOT NULL DEFAULT '',
    UNIQUE(trigger_id, fire_count)
);

CREATE INDEX proactive_trigger_handoff_pending_idx
    ON proactive_trigger_handoff(consumer_ref, fired_at ASC, id ASC)
    WHERE acked_at = '';

UPDATE proactive_state
SET enabled_sources_json = json_insert(enabled_sources_json, '$[#]', 'goals')
WHERE id = 1
  AND NOT EXISTS (
      SELECT 1 FROM json_each(proactive_state.enabled_sources_json) WHERE value = 'goals'
  );
`

const personalSourceStepVersion = 67

const schemaStep67SQL = `
UPDATE proactive_state
SET enabled_sources_json = json_insert(enabled_sources_json, '$[#]', 'personal')
WHERE id = 1
  AND NOT EXISTS (
      SELECT 1 FROM json_each(proactive_state.enabled_sources_json) WHERE value = 'personal'
  );
`

const nodesSourceStepVersion = 95

const schemaStep95SQL = `
UPDATE proactive_state
SET enabled_sources_json = json_insert(enabled_sources_json, '$[#]', 'nodes')
WHERE id = 1
  AND NOT EXISTS (
      SELECT 1 FROM json_each(proactive_state.enabled_sources_json) WHERE value = 'nodes'
  );
`

const smartHomeSourceStepVersion = 97

const schemaStep97SQL = `
UPDATE proactive_state
SET enabled_sources_json = json_insert(enabled_sources_json, '$[#]', 'smart_home')
WHERE id = 1
  AND NOT EXISTS (
      SELECT 1 FROM json_each(proactive_state.enabled_sources_json) WHERE value = 'smart_home'
  );
`

const purchasesSourceStepVersion = 121

const schemaStep121SQL = `
UPDATE proactive_state
SET enabled_sources_json = json_insert(enabled_sources_json, '$[#]', 'purchases')
WHERE id = 1
  AND NOT EXISTS (
      SELECT 1 FROM json_each(proactive_state.enabled_sources_json) WHERE value = 'purchases'
  );
`

const inheritedTimezoneStepVersion = 141

const triggerWhenStepVersion = 183

const schemaStep183SQL = `
ALTER TABLE proactive_trigger
    ADD COLUMN when_json TEXT NOT NULL DEFAULT '' CHECK (when_json = '' OR json_valid(when_json));
`

const schemaStep141SQL = `
CREATE TABLE proactive_state_v141 (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    enabled INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    interval_seconds INTEGER NOT NULL DEFAULT 1800 CHECK (interval_seconds >= 60 AND interval_seconds <= 86400),
    timezone TEXT NOT NULL DEFAULT '',
    destination_alias TEXT NOT NULL DEFAULT '',
    morning_brief_time TEXT NOT NULL DEFAULT '',
    evening_brief_time TEXT NOT NULL DEFAULT '',
    brief_topics_json TEXT NOT NULL DEFAULT '[]',
    enabled_sources_json TEXT NOT NULL DEFAULT '["approvals","workflows","schedule","email"]',
    urgent_rules_json TEXT NOT NULL DEFAULT '[]',
    last_check_at TEXT NOT NULL DEFAULT '',
    last_morning_brief_day TEXT NOT NULL DEFAULT '',
    last_evening_brief_day TEXT NOT NULL DEFAULT '',
    budget_paused_window TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

INSERT INTO proactive_state_v141 (
    id, enabled, interval_seconds, timezone, destination_alias,
    morning_brief_time, evening_brief_time, brief_topics_json,
    enabled_sources_json, urgent_rules_json, last_check_at,
    last_morning_brief_day, last_evening_brief_day, budget_paused_window, updated_at
)
SELECT
    id, enabled, interval_seconds, timezone, destination_alias,
    morning_brief_time, evening_brief_time, brief_topics_json,
    enabled_sources_json, urgent_rules_json, last_check_at,
    last_morning_brief_day, last_evening_brief_day, budget_paused_window, updated_at
FROM proactive_state;

DROP TABLE proactive_state;
ALTER TABLE proactive_state_v141 RENAME TO proactive_state;
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "proactive",
		Steps: []sqlite.Step{
			{Version: schemaStepVersion, SQL: schemaStep59SQL},
			{Version: goalsHandoffStepVersion, SQL: schemaStep63SQL},
			{Version: personalSourceStepVersion, SQL: schemaStep67SQL},
			{Version: nodesSourceStepVersion, SQL: schemaStep95SQL},
			{Version: smartHomeSourceStepVersion, SQL: schemaStep97SQL},
			{Version: purchasesSourceStepVersion, SQL: schemaStep121SQL},
			{Version: inheritedTimezoneStepVersion, SQL: schemaStep141SQL, DisableForeignKeys: true},
			{Version: triggerWhenStepVersion, SQL: schemaStep183SQL},
		},
	}
}
