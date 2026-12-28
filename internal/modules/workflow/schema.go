package workflow

import (
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const schemaSQL = `
CREATE TABLE workflow_definition (
    id TEXT NOT NULL,
    version INTEGER NOT NULL CHECK (version > 0),
    goal TEXT NOT NULL,
    source TEXT NOT NULL CHECK (source IN ('defined','composed','generated')),
    spec_json TEXT NOT NULL CHECK (json_valid(spec_json)),
    spec_sha256 TEXT NOT NULL,
    created_at TEXT NOT NULL,
    name TEXT,
    PRIMARY KEY (id, version)
);

CREATE TABLE workflow_proposal (
    id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
    agent_id TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    spec_json TEXT NOT NULL CHECK (json_valid(spec_json)),
    spec_sha256 TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('proposed','approved','rejected','expired')),
    decided_at TEXT,
    run_id TEXT,
    created_at TEXT NOT NULL,
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0,1)),
    plan_text TEXT NOT NULL DEFAULT ''
);

CREATE TABLE workflow_approval (
    definition_id TEXT NOT NULL,
    definition_version INTEGER NOT NULL,
    spec_sha256 TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('installed','proposal','routine')),
    agent_id TEXT,
    approver_id TEXT NOT NULL,
    proposal_id TEXT REFERENCES workflow_proposal(id),
    source_definition_id TEXT,
    source_definition_version INTEGER,
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0,1)),
    approved_at TEXT NOT NULL,
    PRIMARY KEY (definition_id, definition_version),
    FOREIGN KEY (definition_id, definition_version) REFERENCES workflow_definition(id, version) ON DELETE RESTRICT,
    CHECK ((kind = 'proposal') = (proposal_id IS NOT NULL)),
    CHECK ((kind = 'routine') = (source_definition_id IS NOT NULL AND source_definition_version IS NOT NULL))
);

CREATE TABLE workflow_run (
    id TEXT PRIMARY KEY,
    definition_id TEXT NOT NULL,
    definition_version INTEGER NOT NULL,
    durable_key TEXT UNIQUE,
    goal TEXT NOT NULL,
    input_json TEXT NOT NULL CHECK (json_valid(input_json)),
    status TEXT NOT NULL CHECK ( status IN ('queued','running','suspended','succeeded','failed','cancelled') ),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    principal_id TEXT,
    principal_class TEXT CHECK (principal_class IS NULL OR principal_class IN ('owner','trusted','public')),
    agent_id TEXT,
    origin_session_id TEXT,
    reply_account TEXT,
    reply_channel_id TEXT,
    completion_notified_at TEXT,
    completion_attempts INTEGER NOT NULL DEFAULT 0,
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0,1)),
    parent_run_id TEXT REFERENCES workflow_run(id),
    FOREIGN KEY (definition_id, definition_version) REFERENCES workflow_definition(id, version) ON DELETE RESTRICT
);

CREATE TABLE workflow_step_run (
    run_id TEXT NOT NULL REFERENCES workflow_run(id) ON DELETE CASCADE,
    step_id TEXT NOT NULL,
    status TEXT NOT NULL CHECK ( status IN ('pending','ready','running','succeeded','failed','skipped') ),
    attempt INTEGER NOT NULL CHECK (attempt >= 0),
    started_at TEXT,
    ended_at TEXT,
    output_json TEXT CHECK ( output_json IS NULL OR (json_valid(output_json) AND length(output_json) <= 65536) ),
    output_artifact_digest TEXT,
    error_code TEXT,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (run_id, step_id)
);

CREATE TABLE workflow_correlation (
    source TEXT NOT NULL,
    event_type TEXT NOT NULL,
    external_id TEXT NOT NULL,
    run_id TEXT NOT NULL REFERENCES workflow_run(id) ON DELETE CASCADE,
    signal_name TEXT NOT NULL,
    dedupe_key TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (source, event_type, external_id, dedupe_key)
);

CREATE INDEX workflow_proposal_status_idx ON workflow_proposal(status, created_at);

CREATE INDEX workflow_run_status_idx ON workflow_run(status, created_at);

CREATE INDEX workflow_run_principal_idx ON workflow_run(principal_id, created_at);

CREATE INDEX workflow_run_completion_idx ON workflow_run(status, updated_at) WHERE origin_session_id IS NOT NULL AND completion_notified_at IS NULL AND parent_run_id IS NULL;

CREATE INDEX workflow_correlation_run_idx ON workflow_correlation(run_id);

CREATE TRIGGER workflow_proposal_plan_text_immutable BEFORE UPDATE OF plan_text ON workflow_proposal WHEN NEW.plan_text IS NOT OLD.plan_text BEGIN SELECT RAISE(ABORT, 'workflow_proposal.plan_text is immutable'); END;
`

const replyTargetStepSQL = `
ALTER TABLE workflow_run ADD COLUMN reply_channel TEXT CHECK (reply_channel IS NULL OR (reply_channel IN ('discord','telegram') AND reply_account IS NOT NULL AND reply_channel_id IS NOT NULL));
ALTER TABLE workflow_run ADD COLUMN reply_thread_id TEXT CHECK (reply_thread_id IS NULL OR reply_channel IS NOT NULL);
UPDATE workflow_run SET reply_account = NULL, reply_channel_id = NULL WHERE reply_account IS NULL OR reply_channel_id IS NULL;
UPDATE workflow_run SET reply_channel = 'discord' WHERE reply_channel_id IS NOT NULL;
CREATE TRIGGER workflow_run_reply_target_insert BEFORE INSERT ON workflow_run WHEN NEW.reply_channel IS NULL AND (NEW.reply_account IS NOT NULL OR NEW.reply_channel_id IS NOT NULL) BEGIN SELECT RAISE(ABORT, 'workflow_run reply target is partial'); END;
CREATE TRIGGER workflow_run_reply_target_update BEFORE UPDATE OF reply_channel, reply_account, reply_channel_id ON workflow_run WHEN NEW.reply_channel IS NULL AND (NEW.reply_account IS NOT NULL OR NEW.reply_channel_id IS NOT NULL) BEGIN SELECT RAISE(ABORT, 'workflow_run reply target is partial'); END;
ALTER TABLE workflow_proposal ADD COLUMN reply_channel TEXT CHECK (reply_channel IS NULL OR reply_channel IN ('discord','telegram'));
ALTER TABLE workflow_proposal ADD COLUMN reply_account TEXT;
ALTER TABLE workflow_proposal ADD COLUMN reply_channel_id TEXT;
ALTER TABLE workflow_proposal ADD COLUMN reply_thread_id TEXT CHECK ((reply_channel IS NULL) = (reply_account IS NULL) AND (reply_channel IS NULL) = (reply_channel_id IS NULL) AND (reply_thread_id IS NULL OR reply_channel IS NOT NULL));
`

const replyTargetStepVersion = 23

const personaPinsStepSQL = `
ALTER TABLE workflow_approval ADD COLUMN persona_pins TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(persona_pins));
CREATE TRIGGER workflow_approval_persona_pins_immutable
BEFORE UPDATE OF persona_pins ON workflow_approval
BEGIN
    SELECT RAISE(ABORT, 'workflow_approval.persona_pins is immutable');
END;
`

const personaPinsStepVersion = 24

const stepLabelsStepSQL = `
ALTER TABLE workflow_step_run ADD COLUMN tainted INTEGER NOT NULL DEFAULT 1 CHECK (tainted IN (0,1));
ALTER TABLE workflow_step_run ADD COLUMN private INTEGER NOT NULL DEFAULT 1 CHECK (private IN (0,1));
`

const stepLabelsStepVersion = 25

const goalWorkflowStepSQL = `
PRAGMA defer_foreign_keys = ON;

CREATE TABLE workflow_approval_v62 (
    definition_id TEXT NOT NULL,
    definition_version INTEGER NOT NULL,
    spec_sha256 TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('installed','proposal','routine','goal')),
    agent_id TEXT,
    approver_id TEXT NOT NULL,
    proposal_id TEXT REFERENCES workflow_proposal(id),
    source_definition_id TEXT,
    source_definition_version INTEGER,
    goal_id TEXT,
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0,1)),
    persona_pins TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(persona_pins)),
    approved_at TEXT NOT NULL,
    PRIMARY KEY (definition_id, definition_version),
    FOREIGN KEY (definition_id, definition_version) REFERENCES workflow_definition(id, version) ON DELETE RESTRICT,
    CHECK ((kind = 'proposal') = (proposal_id IS NOT NULL)),
    CHECK ((kind = 'routine') = (source_definition_id IS NOT NULL AND source_definition_version IS NOT NULL)),
    CHECK ((kind = 'goal') = (goal_id IS NOT NULL AND length(trim(goal_id)) > 0))
);

INSERT INTO workflow_approval_v62 (
    definition_id, definition_version, spec_sha256, kind, agent_id, approver_id,
    proposal_id, source_definition_id, source_definition_version, goal_id,
    tainted, persona_pins, approved_at
)
SELECT
    definition_id, definition_version, spec_sha256, kind, agent_id, approver_id,
    proposal_id, source_definition_id, source_definition_version, NULL,
    tainted, persona_pins, approved_at
FROM workflow_approval;

DROP TABLE workflow_approval;
ALTER TABLE workflow_approval_v62 RENAME TO workflow_approval;

CREATE TRIGGER workflow_approval_persona_pins_immutable
BEFORE UPDATE OF persona_pins ON workflow_approval
BEGIN
    SELECT RAISE(ABORT, 'workflow_approval.persona_pins is immutable');
END;

ALTER TABLE workflow_run
    ADD COLUMN budget_pool TEXT NOT NULL DEFAULT 'chat'
    CHECK (budget_pool IN ('chat', 'proactive'));

ALTER TABLE workflow_run
    ADD COLUMN budget_scope_key TEXT NOT NULL DEFAULT '';

ALTER TABLE workflow_run
    ADD COLUMN goal_id TEXT NOT NULL DEFAULT '';

ALTER TABLE workflow_run
    ADD COLUMN tool_constraints_json TEXT NOT NULL DEFAULT ''
    CHECK (tool_constraints_json = '' OR json_valid(tool_constraints_json));

ALTER TABLE workflow_run
    ADD COLUMN error_code TEXT NOT NULL DEFAULT '';

CREATE INDEX workflow_run_goal_idx
    ON workflow_run(goal_id, status, updated_at);

CREATE INDEX workflow_run_goal_completion_idx
    ON workflow_run(status, updated_at)
    WHERE length(goal_id) > 0 AND completion_notified_at IS NULL AND parent_run_id IS NULL;
`

const goalWorkflowStepVersion = 62

const selfImproveWorkflowStepVersion = 74

const routineMetaWorkflowStepVersion = 184

const routineMetaWorkflowStepSQL = `
CREATE TABLE workflow_approval_v184 (
    definition_id TEXT NOT NULL,
    definition_version INTEGER NOT NULL,
    spec_sha256 TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('installed','proposal','routine','goal','self_improve','promoted_job')),
    agent_id TEXT,
    approver_id TEXT NOT NULL,
    proposal_id TEXT REFERENCES workflow_proposal(id),
    source_definition_id TEXT,
    source_definition_version INTEGER,
    goal_id TEXT,
    self_improve_proposal_id TEXT NOT NULL DEFAULT '',
    origin_job_id TEXT NOT NULL DEFAULT '',
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0,1)),
    persona_pins TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(persona_pins)),
    approved_at TEXT NOT NULL,
    PRIMARY KEY (definition_id, definition_version),
    FOREIGN KEY (definition_id, definition_version) REFERENCES workflow_definition(id, version) ON DELETE RESTRICT,
    CHECK (kind != 'proposal' OR (proposal_id IS NOT NULL AND source_definition_id IS NULL AND source_definition_version IS NULL AND origin_job_id = '')),
    CHECK ((source_definition_id IS NULL) = (source_definition_version IS NULL)),
    CHECK (proposal_id IS NULL OR source_definition_id IS NULL),
    CHECK (kind != 'routine' OR ((proposal_id IS NOT NULL) != (source_definition_id IS NOT NULL AND source_definition_version IS NOT NULL))),
    CHECK (kind != 'goal' OR (goal_id IS NOT NULL AND length(trim(goal_id)) > 0)),
    CHECK (kind != 'self_improve' OR self_improve_proposal_id != ''),
    CHECK ((kind = 'promoted_job') = (origin_job_id != '')),
    CHECK (kind IN ('proposal', 'routine') OR proposal_id IS NULL),
    CHECK (kind = 'routine' OR (source_definition_id IS NULL AND source_definition_version IS NULL)),
    CHECK (kind = 'goal' OR goal_id IS NULL),
    CHECK (kind = 'self_improve' OR self_improve_proposal_id = '')
);

INSERT INTO workflow_approval_v184 (
    definition_id, definition_version, spec_sha256, kind, agent_id, approver_id,
    proposal_id, source_definition_id, source_definition_version, goal_id,
    self_improve_proposal_id, origin_job_id, tainted, persona_pins, approved_at
)
SELECT
    definition_id, definition_version, spec_sha256, kind, agent_id, approver_id,
    proposal_id, source_definition_id, source_definition_version, goal_id,
    self_improve_proposal_id, '', tainted, persona_pins, approved_at
FROM workflow_approval;

DROP TABLE workflow_approval;
ALTER TABLE workflow_approval_v184 RENAME TO workflow_approval;

CREATE TRIGGER workflow_approval_persona_pins_immutable
BEFORE UPDATE OF persona_pins ON workflow_approval
BEGIN
    SELECT RAISE(ABORT, 'workflow_approval.persona_pins is immutable');
END;

CREATE TABLE workflow_routine_meta (
    definition_id TEXT PRIMARY KEY,
    origin_job_id TEXT NOT NULL DEFAULT '',
    access        TEXT NOT NULL DEFAULT 'look' CHECK (access IN ('look', 'ask')),
    tell          TEXT NOT NULL DEFAULT 'matters' CHECK (tell IN ('always', 'matters')),
    places_json   TEXT NOT NULL DEFAULT '["app"]' CHECK (json_valid(places_json)),
    project_id    TEXT NOT NULL DEFAULT '',
    context       TEXT NOT NULL DEFAULT 'full' CHECK (context IN ('full', 'web_only')),
    tainted       INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0, 1)),
    taint_source  TEXT CHECK ((taint_source IS NOT NULL) = (tainted = 1) AND (taint_source IS NULL OR length(taint_source) BETWEEN 1 AND 120)),
    needs_check   INTEGER NOT NULL DEFAULT 0 CHECK (needs_check IN (0, 1)),
    version       INTEGER NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at    TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at    TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);
CREATE UNIQUE INDEX workflow_routine_meta_origin_job_uidx
    ON workflow_routine_meta(origin_job_id) WHERE origin_job_id != '';

ALTER TABLE workflow_step_run ADD COLUMN acted INTEGER NOT NULL DEFAULT 0 CHECK (acted IN (0, 1));
ALTER TABLE workflow_step_run ADD COLUMN redo_count INTEGER NOT NULL DEFAULT 0 CHECK (redo_count BETWEEN 0 AND 3);
ALTER TABLE workflow_step_run ADD COLUMN comment TEXT NOT NULL DEFAULT '';
`

const selfImproveWorkflowStepSQL = `
ALTER TABLE workflow_definition
    ADD COLUMN retired_at TEXT;

ALTER TABLE workflow_definition
    ADD COLUMN retired_reason TEXT NOT NULL DEFAULT ''
    CHECK (length(retired_reason) <= 512);

CREATE TABLE workflow_approval_v74 (
    definition_id TEXT NOT NULL,
    definition_version INTEGER NOT NULL,
    spec_sha256 TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('installed','proposal','routine','goal','self_improve')),
    agent_id TEXT,
    approver_id TEXT NOT NULL,
    proposal_id TEXT REFERENCES workflow_proposal(id),
    source_definition_id TEXT,
    source_definition_version INTEGER,
    goal_id TEXT,
    self_improve_proposal_id TEXT NOT NULL DEFAULT '',
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0,1)),
    persona_pins TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(persona_pins)),
    approved_at TEXT NOT NULL,
    PRIMARY KEY (definition_id, definition_version),
    FOREIGN KEY (definition_id, definition_version) REFERENCES workflow_definition(id, version) ON DELETE RESTRICT,
    CHECK ((kind = 'proposal') = (proposal_id IS NOT NULL)),
    CHECK ((kind = 'routine') = (source_definition_id IS NOT NULL AND source_definition_version IS NOT NULL)),
    CHECK ((kind = 'goal') = (goal_id IS NOT NULL AND length(trim(goal_id)) > 0)),
    CHECK ((kind = 'self_improve') = (self_improve_proposal_id != ''))
);

INSERT INTO workflow_approval_v74 (
    definition_id, definition_version, spec_sha256, kind, agent_id, approver_id,
    proposal_id, source_definition_id, source_definition_version, goal_id,
    self_improve_proposal_id, tainted, persona_pins, approved_at
)
SELECT
    definition_id, definition_version, spec_sha256, kind, agent_id, approver_id,
    proposal_id, source_definition_id, source_definition_version, goal_id,
    '', tainted, persona_pins, approved_at
FROM workflow_approval;

DROP TABLE workflow_approval;
ALTER TABLE workflow_approval_v74 RENAME TO workflow_approval;

CREATE TRIGGER workflow_approval_persona_pins_immutable
BEFORE UPDATE OF persona_pins ON workflow_approval
BEGIN
    SELECT RAISE(ABORT, 'workflow_approval.persona_pins is immutable');
END;
`

const botVersionOriginStepVersion = 177

const botVersionOriginStepSQL = `
ALTER TABLE workflow_run ADD COLUMN bot_version_id TEXT NOT NULL DEFAULT '';
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "workflow",
		SQL:  schemaSQL,
		Steps: []sqlite.Step{
			{Version: replyTargetStepVersion, SQL: replyTargetStepSQL},
			{Version: personaPinsStepVersion, SQL: personaPinsStepSQL},
			{Version: stepLabelsStepVersion, SQL: stepLabelsStepSQL},
			{Version: goalWorkflowStepVersion, SQL: goalWorkflowStepSQL},
			{Version: selfImproveWorkflowStepVersion, SQL: selfImproveWorkflowStepSQL, DisableForeignKeys: true},
			{Version: botVersionOriginStepVersion, SQL: botVersionOriginStepSQL},
			{Version: routineMetaWorkflowStepVersion, SQL: routineMetaWorkflowStepSQL, DisableForeignKeys: true},
		},
	}
}
