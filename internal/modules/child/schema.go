package child

import (
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const schemaSQL = `
CREATE TABLE child_run (
    id TEXT PRIMARY KEY,
    idempotency_key TEXT NOT NULL,
    parent_session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
    parent_turn_id TEXT NOT NULL,
    parent_invocation_id TEXT NOT NULL,
    child_session_id TEXT NOT NULL UNIQUE REFERENCES session(id) ON DELETE CASCADE,
    durable_key TEXT NOT NULL,
    context_digest TEXT NOT NULL,
    grants_json TEXT NOT NULL,
    budget_json TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('queued','running','succeeded','failed','cancelled','deadline_exceeded','interrupted')),
    deadline TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    result_status TEXT,
    result_output TEXT,
    result_artifacts_json TEXT NOT NULL DEFAULT '[]',
    tokens_used INTEGER NOT NULL DEFAULT 0,
    cost_micros INTEGER NOT NULL DEFAULT 0,
    completed_at TEXT,
    result_provenance TEXT,
    result_child_id TEXT,
    result_session_id TEXT,
    result_context_digest TEXT,
    result_durable_key TEXT,
    result_source_range TEXT,
    result_model TEXT,
    result_prompt_version TEXT,
    result_trust TEXT,
    UNIQUE(parent_invocation_id, idempotency_key)
);

CREATE INDEX child_parent_state_idx ON child_run(parent_session_id, state, created_at, id);
`

const childMultiStepVersion = 41
const childSuppressWakeupVersion = 51
const childAttributionVersion = 65
const childWorktreeVersion = 79
const childDiagnosticsVersion = 99
const childHarvestVersion = 101
const childTeamWorkVersion = 145

const childTeamWorkSQL = `
ALTER TABLE child_run ADD COLUMN private INTEGER NOT NULL DEFAULT 0 CHECK (private IN (0,1));
ALTER TABLE child_run ADD COLUMN group_bound INTEGER NOT NULL DEFAULT 0 CHECK (group_bound IN (0,1));
`

const childDiagnosticsSQL = `
ALTER TABLE child_run ADD COLUMN error_code TEXT NOT NULL DEFAULT '';
ALTER TABLE child_run ADD COLUMN error_message TEXT NOT NULL DEFAULT '';
ALTER TABLE child_run ADD COLUMN failed_tool TEXT NOT NULL DEFAULT '';
`

const childHarvestSQL = `
ALTER TABLE child_run
    ADD COLUMN harvest_state TEXT NOT NULL DEFAULT ''
    CHECK (harvest_state IN ('', 'merged', 'discarded'));
ALTER TABLE child_run
    ADD COLUMN harvest_strategy TEXT NOT NULL DEFAULT ''
    CHECK (harvest_strategy IN ('', 'ff', 'squash', 'merge', 'cherry-pick'));
ALTER TABLE child_run
    ADD COLUMN harvest_commit TEXT NOT NULL DEFAULT ''
    CHECK (harvest_commit = '' OR length(harvest_commit) = 40);
ALTER TABLE child_run
    ADD COLUMN harvested_at TEXT NOT NULL DEFAULT '';
`

const childWorktreeSQL = `
ALTER TABLE child_run ADD COLUMN workspace_root TEXT NOT NULL DEFAULT '';
ALTER TABLE child_run ADD COLUMN worktree_branch TEXT NOT NULL DEFAULT '';
ALTER TABLE child_run ADD COLUMN worktree_repo TEXT NOT NULL DEFAULT '';
ALTER TABLE child_run ADD COLUMN worktree_base_commit TEXT NOT NULL DEFAULT '';
`

const childAttributionSQL = `
ALTER TABLE child_run ADD COLUMN task_summary TEXT NOT NULL DEFAULT '';
ALTER TABLE child_run ADD COLUMN parent_agent_id TEXT NOT NULL DEFAULT '';
`

const childSuppressWakeupSQL = `
ALTER TABLE child_run ADD COLUMN suppress_completion_wakeup INTEGER NOT NULL DEFAULT 0 CHECK (suppress_completion_wakeup IN (0,1));
`

const childMultiStepSQL = `
ALTER TABLE child_run ADD COLUMN background INTEGER NOT NULL DEFAULT 0 CHECK (background IN (0,1));
ALTER TABLE child_run ADD COLUMN agent_id TEXT NOT NULL DEFAULT '';
ALTER TABLE child_run ADD COLUMN parent_origin TEXT NOT NULL DEFAULT '';
ALTER TABLE child_run ADD COLUMN parent_reply_context_json TEXT NOT NULL DEFAULT '';
ALTER TABLE child_run ADD COLUMN parent_wakeup_depth INTEGER NOT NULL DEFAULT 0 CHECK (parent_wakeup_depth >= 0);
ALTER TABLE child_run ADD COLUMN parent_tainted INTEGER NOT NULL DEFAULT 0 CHECK (parent_tainted IN (0,1));
ALTER TABLE child_run ADD COLUMN parent_taint_source TEXT;
ALTER TABLE child_run ADD COLUMN generation INTEGER NOT NULL DEFAULT 1 CHECK (generation >= 1);

CREATE TABLE child_message (
    id TEXT PRIMARY KEY,
    child_id TEXT NOT NULL REFERENCES child_run(id) ON DELETE CASCADE,
    idempotency_key TEXT NOT NULL,
    request_digest TEXT NOT NULL,
    target_generation INTEGER NOT NULL CHECK (target_generation >= 1),
    body TEXT NOT NULL,
    interrupt INTEGER NOT NULL DEFAULT 0 CHECK (interrupt IN (0,1)),
    parent_tainted INTEGER NOT NULL DEFAULT 0 CHECK (parent_tainted IN (0,1)),
    parent_taint_source TEXT,
    state TEXT NOT NULL CHECK (state IN ('queued','delivered','superseded')),
    created_at TEXT NOT NULL,
    delivered_at TEXT,
    UNIQUE(child_id, idempotency_key)
);

CREATE INDEX child_message_pending_idx ON child_message(child_id, state, created_at, id);

CREATE TABLE child_completion_outbox (
    child_id TEXT NOT NULL REFERENCES child_run(id) ON DELETE CASCADE,
    generation INTEGER NOT NULL CHECK (generation >= 1),
    parent_session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
    parent_agent_id TEXT NOT NULL,
    parent_origin TEXT NOT NULL DEFAULT '',
    parent_reply_context_json TEXT NOT NULL DEFAULT '',
    parent_wakeup_depth INTEGER NOT NULL DEFAULT 0 CHECK (parent_wakeup_depth >= 0),
    child_state TEXT NOT NULL,
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0,1)),
    summary TEXT NOT NULL DEFAULT '',
    attempts INTEGER NOT NULL DEFAULT 0,
    claimed_at TEXT,
    delivered_at TEXT,
    created_at TEXT NOT NULL,
    PRIMARY KEY (child_id, generation)
);

CREATE INDEX child_completion_outbox_pending_idx ON child_completion_outbox(delivered_at, attempts, created_at);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "child",
		SQL:  schemaSQL,
		Steps: []sqlite.Step{
			{Version: childMultiStepVersion, SQL: childMultiStepSQL},
			{Version: childSuppressWakeupVersion, SQL: childSuppressWakeupSQL},
			{Version: childAttributionVersion, SQL: childAttributionSQL},
			{Version: childWorktreeVersion, SQL: childWorktreeSQL},
			{Version: childDiagnosticsVersion, SQL: childDiagnosticsSQL},
			{Version: childHarvestVersion, SQL: childHarvestSQL},
			{Version: childTeamWorkVersion, SQL: childTeamWorkSQL},
		},
	}
}
