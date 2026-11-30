package shellexec

import "github.com/anggasct/aura/internal/platform/sqlite"

const (
	schemaStepVersion              = 44
	backgroundJobSchemaStepVersion = 49
)

const schemaStep44SQL = `
CREATE TABLE exec_allow_rule (
	id TEXT PRIMARY KEY,
	pattern TEXT NOT NULL,
	label TEXT NOT NULL,
	created_at TEXT NOT NULL,
	created_by TEXT NOT NULL,
	revoked_at TEXT,
	CHECK (length(trim(pattern)) > 0),
	CHECK (length(trim(label)) > 0),
	CHECK (length(trim(created_by)) > 0),
	CHECK (revoked_at IS NULL OR length(trim(revoked_at)) > 0)
);

CREATE UNIQUE INDEX exec_allow_rule_active_pattern_idx
	ON exec_allow_rule(pattern)
	WHERE revoked_at IS NULL;

CREATE INDEX exec_allow_rule_created_idx
	ON exec_allow_rule(created_at DESC);
`

const schemaStep49SQL = `
CREATE TABLE exec_job (
	id TEXT PRIMARY KEY,
	idempotency_key TEXT NOT NULL DEFAULT '',
	session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
	turn_id TEXT NOT NULL DEFAULT '',
	agent_id TEXT NOT NULL DEFAULT '',
	owner_id TEXT NOT NULL,
	origin TEXT NOT NULL DEFAULT '',
	reply_context_json TEXT NOT NULL DEFAULT '',
	wakeup_depth INTEGER NOT NULL DEFAULT 0 CHECK (wakeup_depth >= 0),
	command_summary TEXT NOT NULL,
	cwd TEXT NOT NULL DEFAULT '',
	shell INTEGER NOT NULL DEFAULT 0 CHECK (shell IN (0, 1)),
	state TEXT NOT NULL CHECK (state IN ('running', 'succeeded', 'failed', 'timed_out', 'stopped', 'interrupted_by_restart')),
	tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0, 1)),
	taint_source TEXT NOT NULL DEFAULT '',
	exit_code INTEGER,
	signal INTEGER NOT NULL DEFAULT 0,
	signal_name TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT '',
	oom_killed INTEGER NOT NULL DEFAULT 0 CHECK (oom_killed IN (0, 1)),
	pids_limited INTEGER NOT NULL DEFAULT 0 CHECK (pids_limited IN (0, 1)),
	disk_limited INTEGER NOT NULL DEFAULT 0 CHECK (disk_limited IN (0, 1)),
	file_limited INTEGER NOT NULL DEFAULT 0 CHECK (file_limited IN (0, 1)),
	stdout_tail TEXT NOT NULL DEFAULT '',
	stderr_tail TEXT NOT NULL DEFAULT '',
	stdout_bytes INTEGER NOT NULL DEFAULT 0 CHECK (stdout_bytes >= 0),
	stderr_bytes INTEGER NOT NULL DEFAULT 0 CHECK (stderr_bytes >= 0),
	stdout_truncated INTEGER NOT NULL DEFAULT 0 CHECK (stdout_truncated IN (0, 1)),
	stderr_truncated INTEGER NOT NULL DEFAULT 0 CHECK (stderr_truncated IN (0, 1)),
	timeout_ms INTEGER NOT NULL CHECK (timeout_ms > 0),
	duration_ms INTEGER NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
	started_at TEXT NOT NULL,
	finished_at TEXT,
	updated_at TEXT NOT NULL,
	CHECK (length(trim(id)) > 0),
	CHECK (length(trim(owner_id)) > 0),
	CHECK (length(trim(command_summary)) > 0)
);

CREATE INDEX exec_job_session_state_idx
	ON exec_job(session_id, state, started_at DESC, id);

CREATE INDEX exec_job_state_updated_idx
	ON exec_job(state, updated_at DESC);

CREATE UNIQUE INDEX exec_job_session_idempotency_idx
	ON exec_job(session_id, idempotency_key)
	WHERE idempotency_key != '';

CREATE TABLE exec_completion_outbox (
	job_id TEXT PRIMARY KEY REFERENCES exec_job(id) ON DELETE CASCADE,
	session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
	agent_id TEXT NOT NULL,
	origin TEXT NOT NULL DEFAULT '',
	reply_context_json TEXT NOT NULL DEFAULT '',
	wakeup_depth INTEGER NOT NULL DEFAULT 0 CHECK (wakeup_depth >= 0),
	job_state TEXT NOT NULL,
	tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0, 1)),
	summary TEXT NOT NULL DEFAULT '',
	attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
	claimed_at TEXT,
	delivered_at TEXT,
	created_at TEXT NOT NULL
);

CREATE INDEX exec_completion_outbox_pending_idx
	ON exec_completion_outbox(delivered_at, attempts, created_at);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "shellexec",
		Steps: []sqlite.Step{
			{
				Version: schemaStepVersion,
				SQL:     schemaStep44SQL,
			},
			{
				Version: backgroundJobSchemaStepVersion,
				SQL:     schemaStep49SQL,
			},
		},
	}
}
