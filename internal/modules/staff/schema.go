package staff

import "github.com/anggasct/aura/internal/platform/sqlite"

const schemaStepVersion = 66
const groupSchemaStepVersion = 146
const generalWorkerTaskStepVersion = 174

const schemaSQL = `
CREATE TABLE staff_clarification (
    token_id TEXT PRIMARY KEY CHECK (length(trim(token_id)) > 0),
    clarification_id TEXT NOT NULL UNIQUE CHECK (length(trim(clarification_id)) > 0),
    run_key TEXT NOT NULL CHECK (length(trim(run_key)) > 0),
    signal_name TEXT NOT NULL CHECK (length(trim(signal_name)) > 0),
    child_id TEXT NOT NULL REFERENCES child_run(id) ON DELETE CASCADE,
    child_session_id TEXT NOT NULL CHECK (length(trim(child_session_id)) > 0),
    specialist_agent_id TEXT NOT NULL CHECK (length(trim(specialist_agent_id)) > 0),
    parent_session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
    parent_turn_id TEXT NOT NULL DEFAULT '',
    parent_agent_id TEXT NOT NULL CHECK (length(trim(parent_agent_id)) > 0),
    parent_origin TEXT NOT NULL DEFAULT '',
    parent_reply_context_json TEXT NOT NULL DEFAULT '',
    parent_wakeup_depth INTEGER NOT NULL DEFAULT 0 CHECK (parent_wakeup_depth >= 0),
    question TEXT NOT NULL CHECK (length(trim(question)) > 0),
    context_summary TEXT NOT NULL DEFAULT '',
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0, 1)),
    state TEXT NOT NULL CHECK (state IN ('pending', 'answered', 'expired', 'cancelled')),
    answer TEXT,
    answered_by TEXT,
    wakeup_attempts INTEGER NOT NULL DEFAULT 0 CHECK (wakeup_attempts >= 0),
    wakeup_claimed_at TEXT,
    wakeup_delivered_at TEXT,
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    expires_at TEXT NOT NULL CHECK (length(trim(expires_at)) > 0),
    resolved_at TEXT,
    CHECK (
        (state = 'answered' AND answer IS NOT NULL AND length(trim(answer)) > 0 AND answered_by IS NOT NULL AND resolved_at IS NOT NULL)
        OR (state IN ('expired', 'cancelled') AND answer IS NULL AND answered_by IS NULL AND resolved_at IS NOT NULL)
        OR (state = 'pending' AND answer IS NULL AND answered_by IS NULL AND resolved_at IS NULL)
    )
);

CREATE UNIQUE INDEX staff_clarification_pending_child_uidx
    ON staff_clarification(child_id) WHERE state = 'pending';

CREATE INDEX staff_clarification_parent_state_idx
    ON staff_clarification(parent_session_id, state, created_at, token_id);

CREATE INDEX staff_clarification_parent_turn_idx
    ON staff_clarification(parent_session_id, parent_turn_id, state);

CREATE INDEX staff_clarification_wakeup_idx
    ON staff_clarification(state, wakeup_delivered_at, wakeup_attempts, created_at);

CREATE INDEX staff_clarification_expires_idx
    ON staff_clarification(state, expires_at);
`

const groupSchemaSQL = `
CREATE TABLE staff_group (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
    parent_agent_id TEXT NOT NULL,
    parent_origin TEXT NOT NULL DEFAULT '',
    parent_reply_context_json TEXT NOT NULL DEFAULT '',
    idempotency_key TEXT NOT NULL,
    request_digest TEXT NOT NULL,
    title TEXT NOT NULL CHECK (length(trim(title)) > 0),
    state TEXT NOT NULL CHECK (state IN
        ('working','checking','paused_limit','done','partial','failed','cancelled')),
    round INTEGER NOT NULL DEFAULT 1 CHECK (round >= 1),
    round_turn_id TEXT NOT NULL DEFAULT '',
    wakeup_depth INTEGER NOT NULL DEFAULT 0 CHECK (wakeup_depth >= 0),
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0,1)),
    taint_source TEXT NOT NULL DEFAULT '',
    max_cost_micros INTEGER NOT NULL CHECK (max_cost_micros > 0),
    deadline_at TEXT NOT NULL,
    waiting_since TEXT,
    paused_at TEXT,
    check_requested INTEGER NOT NULL DEFAULT 0 CHECK (check_requested IN (0,1)),
    check_state TEXT NOT NULL DEFAULT 'none' CHECK (check_state IN
        ('none','due','starting','running','approved','changes_requested','unavailable','skipped')),
    check_claimed_at TEXT,
    check_count INTEGER NOT NULL DEFAULT 0 CHECK (check_count >= 0),
    check_json TEXT NOT NULL DEFAULT '' CHECK (check_json = '' OR json_valid(check_json)),
    check_private INTEGER NOT NULL DEFAULT 0 CHECK (check_private IN (0,1)),
    waiter_id TEXT NOT NULL DEFAULT '',
    waiter_until TEXT,
    delivered_to TEXT NOT NULL DEFAULT '',
    wakeup_attempts INTEGER NOT NULL DEFAULT 0 CHECK (wakeup_attempts >= 0),
    wakeup_claimed_at TEXT,
    delivered_round INTEGER NOT NULL DEFAULT 0 CHECK (delivered_round >= 0),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    completed_at TEXT,
    UNIQUE (session_id, idempotency_key)
);
CREATE INDEX staff_group_session_idx ON staff_group(session_id, updated_at);
CREATE INDEX staff_group_state_idx ON staff_group(state, updated_at);
CREATE INDEX staff_group_turn_idx ON staff_group(session_id, round_turn_id);

CREATE TABLE staff_group_task (
    group_id TEXT NOT NULL REFERENCES staff_group(id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position BETWEEN 1 AND 8),
    title TEXT NOT NULL CHECK (length(trim(title)) > 0),
    agent_id TEXT NOT NULL,
    request_json TEXT NOT NULL CHECK (json_valid(request_json)),
    after_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(after_json)),
    state TEXT NOT NULL CHECK (state IN
        ('waiting','starting','running','paused','done','failed','cancelled','skipped')),
    attempt INTEGER NOT NULL DEFAULT 1 CHECK (attempt >= 1),
    child_id TEXT NOT NULL DEFAULT '',
    claimed_at TEXT,
    pending_message TEXT NOT NULL DEFAULT '',
    private INTEGER NOT NULL DEFAULT 0 CHECK (private IN (0,1)),
    stale_input INTEGER NOT NULL DEFAULT 0 CHECK (stale_input IN (0,1)),
    error_code TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (group_id, position)
);
CREATE INDEX staff_group_task_state_idx ON staff_group_task(state, claimed_at);

CREATE TABLE staff_group_child (
    child_id TEXT PRIMARY KEY CHECK (length(trim(child_id)) > 0),
    group_id TEXT NOT NULL REFERENCES staff_group(id) ON DELETE CASCADE,
    role TEXT NOT NULL CHECK (role IN ('worker','checker')),
    position INTEGER,
    attempt INTEGER NOT NULL DEFAULT 1 CHECK (attempt >= 1),
    round INTEGER NOT NULL CHECK (round >= 1),
    base_commit TEXT NOT NULL DEFAULT '',
    check_digest TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    CHECK ((role = 'worker' AND position IS NOT NULL) OR (role = 'checker' AND position IS NULL))
);
CREATE INDEX staff_group_child_group_idx ON staff_group_child(group_id, role, position);

ALTER TABLE staff_clarification
    ADD COLUMN owner_only INTEGER NOT NULL DEFAULT 0 CHECK (owner_only IN (0,1));
`

const generalWorkerTaskStepSQL = `
ALTER TABLE staff_group_task
    ADD COLUMN access TEXT NOT NULL DEFAULT 'read'
        CHECK (access IN ('read','write'));

ALTER TABLE staff_group_task
    ADD COLUMN done_when TEXT NOT NULL DEFAULT ''
        CHECK (length(done_when) <= 500);

ALTER TABLE staff_group_task
    ADD COLUMN workspace_mode TEXT NOT NULL DEFAULT ''
        CHECK (workspace_mode IN ('','shared','worktree'));

ALTER TABLE staff_group_task
    ADD COLUMN resolved_work_dir TEXT NOT NULL DEFAULT '';

CREATE INDEX staff_group_task_work_dir_idx
    ON staff_group_task(resolved_work_dir, state)
    WHERE resolved_work_dir <> '';
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "staff",
		Steps: []sqlite.Step{
			{Version: schemaStepVersion, SQL: schemaSQL},
			{Version: groupSchemaStepVersion, SQL: groupSchemaSQL},
			{Version: generalWorkerTaskStepVersion, SQL: generalWorkerTaskStepSQL},
		},
	}
}
