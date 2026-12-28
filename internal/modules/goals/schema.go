package goals

import "github.com/anggasct/aura/internal/platform/sqlite"

const goalsSchemaStepVersion = 64

const goalsAutomationsStepVersion = 182

const schemaStep182SQL = `
CREATE TABLE goal_v182 (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    agent_id TEXT NOT NULL DEFAULT 'main' CHECK (length(trim(agent_id)) > 0),
    title TEXT NOT NULL CHECK (length(trim(title)) > 0),
    intent TEXT NOT NULL CHECK (length(trim(intent)) > 0),
    status TEXT NOT NULL CHECK (status IN (
        'draft', 'pending_approval', 'active', 'watching', 'waiting_answer',
        'paused', 'paused_budget', 'paused_dependency',
        'completed', 'expired', 'cancelled', 'failed'
    )),
    constraints_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(constraints_json)),
    resource_keys_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(resource_keys_json)),
    required_dependencies_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(required_dependencies_json)),
    budget_micros INTEGER NOT NULL CHECK (budget_micros > 0),
    deadline_at TEXT NOT NULL DEFAULT '',
    lead_time_seconds INTEGER NOT NULL DEFAULT 0 CHECK (lead_time_seconds >= 0),
    active_envelope_id TEXT NOT NULL DEFAULT '',
    active_plan_revision INTEGER NOT NULL DEFAULT 0 CHECK (active_plan_revision >= 0),
    origin_session_id TEXT NOT NULL DEFAULT '',
    reply_channel TEXT NOT NULL DEFAULT '',
    reply_account TEXT NOT NULL DEFAULT '',
    reply_channel_id TEXT NOT NULL DEFAULT '',
    reply_thread_id TEXT NOT NULL DEFAULT '',
    tainted_external INTEGER NOT NULL DEFAULT 0 CHECK (tainted_external IN (0, 1)),
    pause_reason TEXT NOT NULL DEFAULT '',
    summary TEXT NOT NULL DEFAULT '',
    deadline_risk_alerted_at TEXT NOT NULL DEFAULT '',
    conflict_alerted_digest TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    completed_at TEXT NOT NULL DEFAULT ''
);

INSERT INTO goal_v182 (
    id, owner_id, agent_id, title, intent, status,
    constraints_json, resource_keys_json, required_dependencies_json,
    budget_micros, deadline_at, lead_time_seconds,
    active_envelope_id, active_plan_revision,
    origin_session_id, reply_channel, reply_account, reply_channel_id, reply_thread_id,
    tainted_external, pause_reason, summary,
    deadline_risk_alerted_at, conflict_alerted_digest,
    created_at, updated_at, completed_at
)
SELECT
    id, owner_id, agent_id, title, intent, status,
    constraints_json, resource_keys_json, required_dependencies_json,
    budget_micros, deadline_at, lead_time_seconds,
    active_envelope_id, active_plan_revision,
    origin_session_id, reply_channel, reply_account, reply_channel_id, reply_thread_id,
    tainted_external, pause_reason, summary,
    deadline_risk_alerted_at, conflict_alerted_digest,
    created_at, updated_at, completed_at
FROM goal;

DROP TABLE goal;
ALTER TABLE goal_v182 RENAME TO goal;

CREATE INDEX goal_owner_status_idx ON goal(owner_id, status, updated_at DESC);
CREATE INDEX goal_deadline_idx ON goal(deadline_at)
    WHERE length(deadline_at) > 0 AND status IN (
        'active', 'watching', 'waiting_answer', 'pending_approval', 'paused', 'paused_budget', 'paused_dependency'
    );

CREATE TABLE goal_event_v182 (
    id TEXT PRIMARY KEY,
    goal_id TEXT NOT NULL REFERENCES goal(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK (kind IN (
        'created','planned','approved','auto_replanned','approval_requested','approval_reminded',
        'run_started','run_succeeded','run_failed','run_cancelled',
        'trigger_armed','trigger_fired',
        'question_asked','question_answered','check_noop','check_step_done',
        'paused','resumed','edited','budget_paused','dependency_paused',
        'conflict_detected','deadline_at_risk','completed','expired','cancelled','failed'
    )),
    summary TEXT NOT NULL,
    detail_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(detail_json)),
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0, 1)),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0)
);

INSERT INTO goal_event_v182 (id, goal_id, kind, summary, detail_json, tainted, created_at)
SELECT id, goal_id, kind, summary, detail_json, tainted, created_at FROM goal_event;

DROP TABLE goal_event;
ALTER TABLE goal_event_v182 RENAME TO goal_event;

CREATE INDEX goal_event_goal_idx ON goal_event(goal_id, created_at DESC, id DESC);

CREATE TABLE goal_question (
    id            TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    goal_id       TEXT NOT NULL REFERENCES goal(id) ON DELETE CASCADE,
    step_id       TEXT NOT NULL DEFAULT '',
    question_json TEXT NOT NULL CHECK (json_valid(question_json)),
    state         TEXT NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'answered', 'closed')),
    answer        TEXT,
    answered_at   TEXT,
    created_at    TEXT NOT NULL CHECK (length(trim(created_at)) > 0)
);
CREATE INDEX goal_question_goal_idx ON goal_question(goal_id, created_at DESC);
CREATE UNIQUE INDEX goal_question_open_uidx ON goal_question(goal_id) WHERE state = 'open';
`

const schemaStep64SQL = `
CREATE TABLE goal (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    agent_id TEXT NOT NULL DEFAULT 'main' CHECK (length(trim(agent_id)) > 0),
    title TEXT NOT NULL CHECK (length(trim(title)) > 0),
    intent TEXT NOT NULL CHECK (length(trim(intent)) > 0),
    status TEXT NOT NULL CHECK (status IN (
        'draft', 'pending_approval', 'active', 'watching',
        'paused', 'paused_budget', 'paused_dependency',
        'completed', 'expired', 'cancelled', 'failed'
    )),
    constraints_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(constraints_json)),
    resource_keys_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(resource_keys_json)),
    required_dependencies_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(required_dependencies_json)),
    budget_micros INTEGER NOT NULL CHECK (budget_micros > 0),
    deadline_at TEXT NOT NULL DEFAULT '',
    lead_time_seconds INTEGER NOT NULL DEFAULT 0 CHECK (lead_time_seconds >= 0),
    active_envelope_id TEXT NOT NULL DEFAULT '',
    active_plan_revision INTEGER NOT NULL DEFAULT 0 CHECK (active_plan_revision >= 0),
    origin_session_id TEXT NOT NULL DEFAULT '',
    reply_channel TEXT NOT NULL DEFAULT '',
    reply_account TEXT NOT NULL DEFAULT '',
    reply_channel_id TEXT NOT NULL DEFAULT '',
    reply_thread_id TEXT NOT NULL DEFAULT '',
    tainted_external INTEGER NOT NULL DEFAULT 0 CHECK (tainted_external IN (0, 1)),
    pause_reason TEXT NOT NULL DEFAULT '',
    summary TEXT NOT NULL DEFAULT '',
    deadline_risk_alerted_at TEXT NOT NULL DEFAULT '',
    conflict_alerted_digest TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    completed_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX goal_owner_status_idx ON goal(owner_id, status, updated_at DESC);
CREATE INDEX goal_deadline_idx ON goal(deadline_at)
    WHERE length(deadline_at) > 0 AND status IN ('active','watching','pending_approval','paused','paused_budget','paused_dependency');

CREATE TABLE goal_envelope (
    id TEXT PRIMARY KEY,
    goal_id TEXT NOT NULL REFERENCES goal(id) ON DELETE CASCADE,
    revision INTEGER NOT NULL CHECK (revision > 0),
    allowed_tools_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_tools_json)),
    allowed_recipients_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_recipients_json)),
    allowed_domains_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_domains_json)),
    max_budget_micros INTEGER NOT NULL CHECK (max_budget_micros > 0),
    max_runs INTEGER NOT NULL DEFAULT 1 CHECK (max_runs >= 1 AND max_runs <= 100),
    max_steps_per_run INTEGER NOT NULL DEFAULT 10 CHECK (max_steps_per_run >= 1 AND max_steps_per_run <= 50),
    digest TEXT NOT NULL CHECK (length(trim(digest)) > 0),
    approved_by TEXT NOT NULL CHECK (length(trim(approved_by)) > 0),
    approved_at TEXT NOT NULL CHECK (length(trim(approved_at)) > 0),
    expires_at TEXT NOT NULL DEFAULT '',
    revoked_at TEXT NOT NULL DEFAULT '',
    UNIQUE(goal_id, revision)
);

CREATE TABLE goal_plan (
    id TEXT PRIMARY KEY,
    goal_id TEXT NOT NULL REFERENCES goal(id) ON DELETE CASCADE,
    revision INTEGER NOT NULL CHECK (revision > 0),
    status TEXT NOT NULL CHECK (status IN ('draft','pending_approval','approved','active','superseded','completed','failed','cancelled')),
    summary TEXT NOT NULL CHECK (length(trim(summary)) > 0),
    steps_json TEXT NOT NULL CHECK (json_valid(steps_json)),
    workflows_json TEXT NOT NULL CHECK (json_valid(workflows_json)),
    watchers_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(watchers_json)),
    proposed_envelope_json TEXT NOT NULL CHECK (json_valid(proposed_envelope_json)),
    rendered_plan TEXT NOT NULL CHECK (length(trim(rendered_plan)) > 0),
    plan_digest TEXT NOT NULL CHECK (length(trim(plan_digest)) > 0),
    expansion_reasons_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(expansion_reasons_json)),
    tainted_source INTEGER NOT NULL DEFAULT 0 CHECK (tainted_source IN (0, 1)),
    approval_requested_at TEXT NOT NULL DEFAULT '',
    approval_reminded_at TEXT NOT NULL DEFAULT '',
    approved_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    UNIQUE(goal_id, revision)
);

CREATE INDEX goal_plan_pending_idx ON goal_plan(status, approval_requested_at) WHERE status = 'pending_approval';

CREATE TABLE goal_run (
    id TEXT PRIMARY KEY,
    goal_id TEXT NOT NULL REFERENCES goal(id) ON DELETE CASCADE,
    plan_revision INTEGER NOT NULL CHECK (plan_revision > 0),
    slot_name TEXT NOT NULL CHECK (length(trim(slot_name)) > 0),
    durable_key TEXT NOT NULL UNIQUE CHECK (length(trim(durable_key)) > 0),
    workflow_run_id TEXT NOT NULL DEFAULT '',
    workflow_def_id TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK (status IN ('pending','running','succeeded','failed','cancelled')),
    error_code TEXT NOT NULL DEFAULT '',
    result_summary TEXT NOT NULL DEFAULT '',
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0, 1)),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    UNIQUE(goal_id, plan_revision, slot_name)
);

CREATE INDEX goal_run_workflow_idx ON goal_run(workflow_run_id);

CREATE TABLE goal_trigger (
    id TEXT PRIMARY KEY,
    goal_id TEXT NOT NULL REFERENCES goal(id) ON DELETE CASCADE,
    plan_revision INTEGER NOT NULL CHECK (plan_revision > 0),
    watcher_key TEXT NOT NULL CHECK (length(trim(watcher_key)) > 0),
    proactive_trigger_id TEXT NOT NULL UNIQUE CHECK (length(trim(proactive_trigger_id)) > 0),
    state TEXT NOT NULL CHECK (state IN ('active','paused','fired','deleted')),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE INDEX goal_trigger_goal_idx ON goal_trigger(goal_id, state);

CREATE TABLE goal_event (
    id TEXT PRIMARY KEY,
    goal_id TEXT NOT NULL REFERENCES goal(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK (kind IN (
        'created','planned','approved','auto_replanned','approval_requested','approval_reminded',
        'run_started','run_succeeded','run_failed','run_cancelled',
        'trigger_armed','trigger_fired',
        'paused','resumed','edited','budget_paused','dependency_paused',
        'conflict_detected','deadline_at_risk','completed','expired','cancelled','failed'
    )),
    summary TEXT NOT NULL,
    detail_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(detail_json)),
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0, 1)),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0)
);

CREATE INDEX goal_event_goal_idx ON goal_event(goal_id, created_at DESC, id DESC);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "goals",
		Steps: []sqlite.Step{
			{Version: goalsSchemaStepVersion, SQL: schemaStep64SQL},
			{Version: goalsAutomationsStepVersion, SQL: schemaStep182SQL, DisableForeignKeys: true},
		},
	}
}
