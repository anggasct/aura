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

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "schedule",
		SQL:  schemaSQL,
		Steps: []sqlite.Step{
			{Version: taintStepVersion, SQL: taintStepSQL},
			{Version: triggerStepVersion, SQL: triggerStepSQL},
		},
	}
}
