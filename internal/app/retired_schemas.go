package app

import "github.com/anggasct/aura/internal/platform/sqlite"

// The schemas in this file belong to modules that no longer exist. Released steps
// never change, so a database of any age still migrates; the last step of each
// owner drops its tables.

const (
	retiredCommandCenterVersion         = 52
	retiredCommandCenterWorktreeVersion = 80
	retiredCommandCenterDropVersion     = 195
)

const retiredCommandCenterSQL = `
CREATE TABLE command_run (
    id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
    parent_turn_id TEXT NOT NULL,
    parent_agent_id TEXT NOT NULL,
    parent_origin TEXT NOT NULL DEFAULT '',
    parent_reply_context_json TEXT NOT NULL DEFAULT '',
    parent_wakeup_depth INTEGER NOT NULL DEFAULT 0 CHECK (parent_wakeup_depth >= 0),
    title TEXT NOT NULL,
    focus TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK (state IN (
        'running','awaiting_clarification','awaiting_approval','verifying',
        'succeeded','failed','cancelled','interrupted'
    )),
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0,1)),
    taint_source TEXT NOT NULL DEFAULT '',
    verification_state TEXT NOT NULL DEFAULT 'pending' CHECK (verification_state IN (
        'pending','approved','changes_requested','exhausted'
    )),
    verification_round INTEGER NOT NULL DEFAULT 0 CHECK (verification_round >= 0),
    verification_json TEXT NOT NULL DEFAULT '',
    pending_action_json TEXT NOT NULL DEFAULT '',
    max_workers INTEGER NOT NULL CHECK (max_workers >= 1),
    max_messages INTEGER NOT NULL CHECK (max_messages >= 1),
    max_tokens INTEGER NOT NULL CHECK (max_tokens >= 0),
    max_cost_micros INTEGER NOT NULL CHECK (max_cost_micros >= 0),
    tokens_used INTEGER NOT NULL DEFAULT 0 CHECK (tokens_used >= 0),
    cost_micros INTEGER NOT NULL DEFAULT 0 CHECK (cost_micros >= 0),
    deadline_at TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    completed_at TEXT
);

CREATE INDEX command_run_session_state_idx ON command_run(session_id, state, created_at, id);
CREATE INDEX command_run_state_updated_idx ON command_run(state, updated_at, id);

CREATE TABLE command_run_worker (
    run_id TEXT NOT NULL REFERENCES command_run(id) ON DELETE CASCADE,
    worker_name TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('specialist','verifier')),
    child_id TEXT NOT NULL UNIQUE,
    child_session_id TEXT NOT NULL UNIQUE REFERENCES session(id) ON DELETE CASCADE,
    agent_id TEXT NOT NULL,
    state TEXT NOT NULL,
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0,1)),
    tokens_used INTEGER NOT NULL DEFAULT 0 CHECK (tokens_used >= 0),
    cost_micros INTEGER NOT NULL DEFAULT 0 CHECK (cost_micros >= 0),
    verdict_json TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    completed_at TEXT,
    PRIMARY KEY (run_id, worker_name)
);

CREATE INDEX command_run_worker_session_idx ON command_run_worker(child_session_id);

CREATE TABLE command_run_step (
    run_id TEXT NOT NULL REFERENCES command_run(id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 1),
    title TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('pending','in_progress','done','skipped','failed')),
    owner_worker TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL,
    PRIMARY KEY (run_id, position)
);

CREATE TABLE command_run_message (
    run_id TEXT NOT NULL REFERENCES command_run(id) ON DELETE CASCADE,
    seq INTEGER NOT NULL CHECK (seq >= 1),
    sender_role TEXT NOT NULL CHECK (sender_role IN ('coordinator','worker','verifier','operator')),
    sender_name TEXT NOT NULL,
    mentions_json TEXT NOT NULL DEFAULT '[]',
    body TEXT NOT NULL,
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0,1)),
    taint_source TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    PRIMARY KEY (run_id, seq)
);

CREATE TABLE command_run_outbox (
    run_id TEXT NOT NULL REFERENCES command_run(id) ON DELETE CASCADE,
    seq INTEGER NOT NULL CHECK (seq >= 1),
    target_kind TEXT NOT NULL CHECK (target_kind IN ('coordinator','worker')),
    target_name TEXT NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    claimed_at TEXT,
    delivered_at TEXT,
    created_at TEXT NOT NULL,
    PRIMARY KEY (run_id, seq, target_kind, target_name),
    FOREIGN KEY (run_id, seq) REFERENCES command_run_message(run_id, seq) ON DELETE CASCADE
);

CREATE INDEX command_run_outbox_pending_idx ON command_run_outbox(delivered_at, attempts, created_at);
`

const retiredCommandCenterWorktreeSQL = `
ALTER TABLE command_run_worker ADD COLUMN workspace_root TEXT NOT NULL DEFAULT '';
ALTER TABLE command_run_worker ADD COLUMN worktree_branch TEXT NOT NULL DEFAULT '';
`

const retiredCommandCenterDropSQL = `
DROP TABLE command_run_outbox;
DROP TABLE command_run_message;
DROP TABLE command_run_step;
DROP TABLE command_run_worker;
DROP TABLE command_run;
`

func retiredCommandCenterSchema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "commandcenter",
		Steps: []sqlite.Step{
			{Version: retiredCommandCenterVersion, SQL: retiredCommandCenterSQL},
			{Version: retiredCommandCenterWorktreeVersion, SQL: retiredCommandCenterWorktreeSQL},
			{Version: retiredCommandCenterDropVersion, SQL: retiredCommandCenterDropSQL},
		},
	}
}
