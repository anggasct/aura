package staff

import "github.com/anggasct/aura/internal/platform/sqlite"

const schemaStepVersion = 66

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

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "staff",
		Steps: []sqlite.Step{
			{Version: schemaStepVersion, SQL: schemaSQL},
		},
	}
}
