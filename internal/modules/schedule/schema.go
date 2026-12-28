package schedule

import (
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const schemaSQL = `
CREATE TABLE scheduled_job (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    cron_expression TEXT NOT NULL,
    timezone TEXT NOT NULL,
    prompt TEXT NOT NULL,
    origin_channel TEXT NOT NULL,
    origin_destination TEXT NOT NULL,
    overlap_policy TEXT NOT NULL CHECK (overlap_policy IN ('skip','queue_one')),
    catch_up_grace_seconds INTEGER NOT NULL CHECK (catch_up_grace_seconds >= 0),
    state TEXT NOT NULL CHECK (state IN ('active','paused','deleted')),
    version INTEGER NOT NULL CHECK (version > 0),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    workflow_id TEXT,
    workflow_input_json TEXT CHECK (workflow_input_json IS NULL OR json_valid(workflow_input_json))
);

CREATE TABLE scheduled_occurrence (
    id TEXT PRIMARY KEY,
    job_id TEXT NOT NULL REFERENCES scheduled_job(id) ON DELETE CASCADE,
    job_version INTEGER NOT NULL,
    scheduled_for_utc TEXT NOT NULL,
    state TEXT NOT NULL CHECK ( state IN ('fired','completed','failed', 'expired','skipped_overlap','cancelled') ),
    turn_id TEXT UNIQUE,
    result_event_id TEXT REFERENCES runtime_event(id) ON DELETE SET NULL,
    safe_error_code TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE (job_id, scheduled_for_utc)
);

CREATE INDEX scheduled_occurrence_job_idx ON scheduled_occurrence(job_id, scheduled_for_utc);
`

const taintStepVersion = 29

const taintStepSQL = `
ALTER TABLE scheduled_job ADD COLUMN context TEXT NOT NULL DEFAULT 'full' CHECK (context IN ('full','web_only') AND (context = 'full' OR workflow_id IS NULL));

ALTER TABLE scheduled_job ADD COLUMN tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0,1));

ALTER TABLE scheduled_job ADD COLUMN taint_source TEXT CHECK ((taint_source IS NOT NULL) = (tainted = 1) AND (taint_source IS NULL OR length(taint_source) BETWEEN 1 AND 120));

UPDATE scheduled_job SET tainted = 1, taint_source = '` + legacyTaintLabel + `'
WHERE id IN (
    SELECT json_extract(result_json, '$.id') FROM operation_receipt
    WHERE operation_id = 'cron.add' AND surface = 'agent' AND json_type(result_json, '$.id') = 'text'
    UNION
    SELECT json_extract(event.payload_json, part.fullkey || '.functionResponse.response.id')
    FROM (
        SELECT payload_json FROM runtime_event
        WHERE kind = 'adk_event' AND json_valid(payload_json) AND instr(payload_json, 'aura_cron_add') > 0
    ) AS event, json_each(event.payload_json, '$.content.parts') AS part
    WHERE json_extract(event.payload_json, part.fullkey || '.functionResponse.name') = 'aura_cron_add'
      AND json_type(event.payload_json, part.fullkey || '.functionResponse.response.id') = 'text'
      AND json_type(event.payload_json, part.fullkey || '.functionResponse.response.error') IS NULL
);
`

const triggerStepVersion = 54

const triggerStepSQL = `
ALTER TABLE scheduled_job ADD COLUMN trigger_skill_id TEXT NOT NULL DEFAULT '';
ALTER TABLE scheduled_job ADD COLUMN trigger_script TEXT NOT NULL DEFAULT '';
ALTER TABLE scheduled_job ADD COLUMN trigger_script_sha256 TEXT NOT NULL DEFAULT '' CHECK (trigger_script_sha256 = '' OR length(trigger_script_sha256) = 64);
ALTER TABLE scheduled_job ADD COLUMN trigger_mode TEXT NOT NULL DEFAULT '' CHECK (trigger_mode IN ('','llm_turn','direct_broadcast'));
ALTER TABLE scheduled_job ADD COLUMN trigger_timeout_seconds INTEGER NOT NULL DEFAULT 0 CHECK (trigger_timeout_seconds >= 0 AND trigger_timeout_seconds <= 60);
ALTER TABLE scheduled_job ADD COLUMN trigger_alert_on_failure INTEGER NOT NULL DEFAULT 1 CHECK (trigger_alert_on_failure IN (0, 1));

PRAGMA defer_foreign_keys = ON;

CREATE TABLE scheduled_occurrence_new (
    id TEXT PRIMARY KEY,
    job_id TEXT NOT NULL REFERENCES scheduled_job(id) ON DELETE CASCADE,
    job_version INTEGER NOT NULL,
    scheduled_for_utc TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('fired','completed','failed','expired','skipped_overlap','cancelled','noop','script_failed')),
    turn_id TEXT UNIQUE,
    result_event_id TEXT REFERENCES runtime_event(id) ON DELETE SET NULL,
    safe_error_code TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE (job_id, scheduled_for_utc)
);

INSERT INTO scheduled_occurrence_new (
    id, job_id, job_version, scheduled_for_utc, state, turn_id,
    result_event_id, safe_error_code, created_at, updated_at
)
SELECT id, job_id, job_version, scheduled_for_utc, state, turn_id,
       result_event_id, safe_error_code, created_at, updated_at
FROM scheduled_occurrence;

DROP TABLE scheduled_occurrence;
ALTER TABLE scheduled_occurrence_new RENAME TO scheduled_occurrence;
CREATE INDEX scheduled_occurrence_job_idx ON scheduled_occurrence(job_id, scheduled_for_utc);
`

const automationsStepVersion = 172

const automationsStepSQL = `
CREATE TABLE scheduled_job_new (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    cron_expression TEXT NOT NULL,
    timezone TEXT NOT NULL DEFAULT '',
    prompt TEXT NOT NULL DEFAULT '',
    origin_channel TEXT NOT NULL,
    origin_destination TEXT NOT NULL,
    overlap_policy TEXT NOT NULL CHECK (overlap_policy IN ('skip', 'queue_one')),
    catch_up_grace_seconds INTEGER NOT NULL CHECK (catch_up_grace_seconds >= 0),
    state TEXT NOT NULL CHECK (state IN ('active', 'paused', 'deleted', 'needs_check', 'done')),
    version INTEGER NOT NULL CHECK (version > 0),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    workflow_id TEXT,
    workflow_input_json TEXT CHECK (workflow_input_json IS NULL OR json_valid(workflow_input_json)),
    context TEXT NOT NULL DEFAULT 'full' CHECK (context IN ('full', 'web_only') AND (context = 'full' OR workflow_id IS NULL)),
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0, 1)),
    taint_source TEXT CHECK ((taint_source IS NOT NULL) = (tainted = 1) AND (taint_source IS NULL OR length(taint_source) BETWEEN 1 AND 120)),
    trigger_skill_id TEXT NOT NULL DEFAULT '',
    trigger_script TEXT NOT NULL DEFAULT '',
    trigger_script_sha256 TEXT NOT NULL DEFAULT '' CHECK (trigger_script_sha256 = '' OR length(trigger_script_sha256) = 64),
    trigger_mode TEXT NOT NULL DEFAULT '' CHECK (trigger_mode IN ('', 'llm_turn', 'direct_broadcast')),
    trigger_timeout_seconds INTEGER NOT NULL DEFAULT 0 CHECK (trigger_timeout_seconds >= 0 AND trigger_timeout_seconds <= 60),
    trigger_alert_on_failure INTEGER NOT NULL DEFAULT 1 CHECK (trigger_alert_on_failure IN (0, 1)),
    when_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(when_json)),
    access TEXT NOT NULL DEFAULT 'look' CHECK (access IN ('look', 'ask')),
    tell TEXT NOT NULL DEFAULT 'matters' CHECK (tell IN ('always', 'matters')),
    places_json TEXT NOT NULL DEFAULT '["app"]' CHECK (json_valid(places_json)),
    max_cost_micros INTEGER CHECK (max_cost_micros IS NULL OR max_cost_micros > 0),
    mode TEXT NOT NULL DEFAULT 'run' CHECK (mode IN ('run', 'remind')),
    ring INTEGER NOT NULL DEFAULT 0 CHECK (ring IN (0, 1)),
    private INTEGER NOT NULL DEFAULT 0 CHECK (private IN (0, 1)),
    CHECK (mode = 'run' OR (
        workflow_id IS NULL
        AND trigger_skill_id = ''
        AND trigger_script = ''
        AND length(trim(prompt)) > 0
        AND length(prompt) <= 300
    ))
);

INSERT INTO scheduled_job_new (
    id, name, cron_expression, timezone, prompt, origin_channel, origin_destination,
    overlap_policy, catch_up_grace_seconds, state, version, created_at, updated_at,
    workflow_id, workflow_input_json, context, tainted, taint_source,
    trigger_skill_id, trigger_script, trigger_script_sha256, trigger_mode,
    trigger_timeout_seconds, trigger_alert_on_failure,
    when_json, access, tell, places_json, max_cost_micros, mode, ring, private
)
SELECT
    id, name, cron_expression, timezone, prompt, origin_channel, origin_destination,
    overlap_policy, catch_up_grace_seconds,
    CASE WHEN state = 'active' AND tainted = 1 THEN 'needs_check' ELSE state END,
    version, created_at, updated_at,
    workflow_id, workflow_input_json, context, tainted, taint_source,
    trigger_skill_id, trigger_script, trigger_script_sha256, trigger_mode,
    trigger_timeout_seconds, trigger_alert_on_failure,
    json_object('kind', 'cron', 'expr', cron_expression),
    'ask',
    'always',
    CASE
        WHEN origin_channel = 'app' OR trim(origin_destination) = '' THEN '["app"]'
        ELSE json_array(origin_destination)
    END,
    NULL,
    'run',
    0,
    0
FROM scheduled_job;

DROP TABLE scheduled_job;
ALTER TABLE scheduled_job_new RENAME TO scheduled_job;

CREATE TABLE scheduled_occurrence_new (
    id TEXT PRIMARY KEY,
    job_id TEXT NOT NULL REFERENCES scheduled_job(id) ON DELETE CASCADE,
    job_version INTEGER NOT NULL,
    scheduled_for_utc TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN (
        'fired', 'completed', 'failed', 'expired',
        'skipped_overlap', 'cancelled', 'noop', 'script_failed',
        'missed', 'skipped_limit', 'reminded'
    )),
    turn_id TEXT UNIQUE,
    result_event_id TEXT REFERENCES runtime_event(id) ON DELETE SET NULL,
    safe_error_code TEXT,
    told INTEGER NOT NULL DEFAULT 1 CHECK (told IN (0, 1)),
    summary TEXT NOT NULL DEFAULT '',
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0, 1)),
    cost_micros INTEGER NOT NULL DEFAULT 0 CHECK (cost_micros >= 0),
    duration_ms INTEGER NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
    snooze_count INTEGER NOT NULL DEFAULT 0 CHECK (snooze_count BETWEEN 0 AND 12),
    snooze_until TEXT NOT NULL DEFAULT '',
    answer TEXT NOT NULL DEFAULT '' CHECK (answer IN ('', 'done', 'later')),
    answered_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE (job_id, scheduled_for_utc)
);

INSERT INTO scheduled_occurrence_new (
    id, job_id, job_version, scheduled_for_utc, state, turn_id,
    result_event_id, safe_error_code, told, summary, tainted,
    cost_micros, duration_ms, snooze_count, snooze_until, answer, answered_at,
    created_at, updated_at
)
SELECT
    id, job_id, job_version, scheduled_for_utc, state, turn_id,
    result_event_id, safe_error_code, 1, '', 0,
    0, 0, 0, '', '', '',
    created_at, updated_at
FROM scheduled_occurrence;

DROP TABLE scheduled_occurrence;
ALTER TABLE scheduled_occurrence_new RENAME TO scheduled_occurrence;
CREATE INDEX scheduled_occurrence_job_idx ON scheduled_occurrence(job_id, scheduled_for_utc);

CREATE TABLE scheduled_reminder_delivery (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    occurrence_id TEXT NOT NULL REFERENCES scheduled_occurrence(id) ON DELETE CASCADE,
    channel TEXT NOT NULL CHECK (length(trim(channel)) > 0),
    account TEXT NOT NULL DEFAULT '',
    destination TEXT NOT NULL CHECK (length(trim(destination)) > 0),
    message_ref TEXT NOT NULL CHECK (length(trim(message_ref)) > 0),
    cleared_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0)
);
CREATE INDEX scheduled_reminder_delivery_occ_idx ON scheduled_reminder_delivery(occurrence_id);

CREATE TABLE automation_test (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    spec_json TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('running', 'completed', 'failed', 'cancelled')),
    result_json TEXT NOT NULL DEFAULT '{}',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX idx_automation_test_owner_created ON automation_test (owner_id, created_at);
CREATE UNIQUE INDEX idx_automation_test_running_owner ON automation_test (owner_id) WHERE state = 'running';
`

const savedViewLinkStepVersion = 186

const savedViewLinkStepSQL = `
CREATE TABLE scheduled_job_new (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    cron_expression TEXT NOT NULL,
    timezone TEXT NOT NULL DEFAULT '',
    prompt TEXT NOT NULL DEFAULT '',
    origin_channel TEXT NOT NULL,
    origin_destination TEXT NOT NULL,
    overlap_policy TEXT NOT NULL CHECK (overlap_policy IN ('skip', 'queue_one')),
    catch_up_grace_seconds INTEGER NOT NULL CHECK (catch_up_grace_seconds >= 0),
    state TEXT NOT NULL CHECK (state IN ('active', 'paused', 'deleted', 'needs_check', 'done')),
    version INTEGER NOT NULL CHECK (version > 0),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    workflow_id TEXT,
    workflow_input_json TEXT CHECK (workflow_input_json IS NULL OR json_valid(workflow_input_json)),
    context TEXT NOT NULL DEFAULT 'full' CHECK (context IN ('full', 'web_only') AND (context = 'full' OR workflow_id IS NULL)),
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0, 1)),
    taint_source TEXT CHECK ((taint_source IS NOT NULL) = (tainted = 1) AND (taint_source IS NULL OR length(taint_source) BETWEEN 1 AND 120)),
    trigger_skill_id TEXT NOT NULL DEFAULT '',
    trigger_script TEXT NOT NULL DEFAULT '',
    trigger_script_sha256 TEXT NOT NULL DEFAULT '' CHECK (trigger_script_sha256 = '' OR length(trigger_script_sha256) = 64),
    trigger_mode TEXT NOT NULL DEFAULT '' CHECK (trigger_mode IN ('', 'llm_turn', 'direct_broadcast')),
    trigger_timeout_seconds INTEGER NOT NULL DEFAULT 0 CHECK (trigger_timeout_seconds >= 0 AND trigger_timeout_seconds <= 60),
    trigger_alert_on_failure INTEGER NOT NULL DEFAULT 1 CHECK (trigger_alert_on_failure IN (0, 1)),
    when_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(when_json)),
    access TEXT NOT NULL DEFAULT 'look' CHECK (access IN ('look', 'ask')),
    tell TEXT NOT NULL DEFAULT 'matters' CHECK (tell IN ('always', 'matters')),
    places_json TEXT NOT NULL DEFAULT '["app"]' CHECK (json_valid(places_json)),
    max_cost_micros INTEGER CHECK (max_cost_micros IS NULL OR max_cost_micros > 0),
    mode TEXT NOT NULL DEFAULT 'run' CHECK (mode IN ('run', 'remind')),
    ring INTEGER NOT NULL DEFAULT 0 CHECK (ring IN (0, 1)),
    private INTEGER NOT NULL DEFAULT 0 CHECK (private IN (0, 1)),
    saved_view_id TEXT,
    CHECK (saved_view_id IS NULL OR access = 'look'),
    CHECK (mode = 'run' OR (
        workflow_id IS NULL
        AND trigger_skill_id = ''
        AND trigger_script = ''
        AND length(trim(prompt)) > 0
        AND length(prompt) <= 300
    ))
);

INSERT INTO scheduled_job_new (
    id, name, cron_expression, timezone, prompt, origin_channel, origin_destination,
    overlap_policy, catch_up_grace_seconds, state, version, created_at, updated_at,
    workflow_id, workflow_input_json, context, tainted, taint_source,
    trigger_skill_id, trigger_script, trigger_script_sha256, trigger_mode,
    trigger_timeout_seconds, trigger_alert_on_failure,
    when_json, access, tell, places_json, max_cost_micros, mode, ring, private, saved_view_id
)
SELECT
    id, name, cron_expression, timezone, prompt, origin_channel, origin_destination,
    overlap_policy, catch_up_grace_seconds, state, version, created_at, updated_at,
    workflow_id, workflow_input_json, context, tainted, taint_source,
    trigger_skill_id, trigger_script, trigger_script_sha256, trigger_mode,
    trigger_timeout_seconds, trigger_alert_on_failure,
    when_json, access, tell, places_json, max_cost_micros, mode, ring, private, NULL
FROM scheduled_job;

DROP TABLE scheduled_job;
ALTER TABLE scheduled_job_new RENAME TO scheduled_job;

CREATE UNIQUE INDEX idx_scheduled_job_saved_view_active
    ON scheduled_job(saved_view_id)
    WHERE saved_view_id IS NOT NULL AND state <> 'deleted';
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "schedule",
		SQL:  schemaSQL,
		Steps: []sqlite.Step{
			{Version: taintStepVersion, SQL: taintStepSQL},
			{Version: triggerStepVersion, SQL: triggerStepSQL},
			{Version: automationsStepVersion, SQL: automationsStepSQL, DisableForeignKeys: true},
			{Version: savedViewLinkStepVersion, SQL: savedViewLinkStepSQL, DisableForeignKeys: true},
		},
	}
}
