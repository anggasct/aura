package capability

import "github.com/anggasct/aura/internal/platform/sqlite"

const schemaDDL = `
CREATE TABLE capability_eval_case (
    id               TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    slug             TEXT NOT NULL UNIQUE CHECK (length(slug) BETWEEN 1 AND 64),
    title            TEXT NOT NULL CHECK (length(title) BETWEEN 1 AND 160),
    capability_group TEXT NOT NULL CHECK (length(capability_group) BETWEEN 1 AND 64),
    agent_id         TEXT NOT NULL DEFAULT 'main' CHECK (length(agent_id) BETWEEN 1 AND 64),
    limitation_id    TEXT NOT NULL DEFAULT '' CHECK (length(limitation_id) <= 64),
    kind             TEXT NOT NULL CHECK (kind IN ('deterministic', 'rubric')),
    status           TEXT NOT NULL CHECK (status IN ('proposed', 'active', 'retired')),
    origin           TEXT NOT NULL CHECK (origin IN ('owner', 'agent')),
    spec_json        TEXT NOT NULL CHECK (json_valid(spec_json) AND length(spec_json) <= 16384),
    content_digest   TEXT NOT NULL CHECK (length(content_digest) = 64),
    tainted          INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0, 1)),
    taint_source     TEXT NOT NULL DEFAULT '' CHECK (length(taint_source) <= 120),
    session_id       TEXT NOT NULL DEFAULT '' CHECK (length(session_id) <= 128),
    idempotency_key  TEXT NOT NULL DEFAULT '' CHECK (length(idempotency_key) <= 256),
    retired_reason   TEXT NOT NULL DEFAULT '' CHECK (length(retired_reason) <= 512),
    version          INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at       TEXT NOT NULL,
    updated_at       TEXT NOT NULL,
    activated_at     TEXT,
    retired_at       TEXT
);

CREATE INDEX capability_eval_case_status_group_idx
    ON capability_eval_case(status, capability_group, slug);

CREATE INDEX capability_eval_case_limitation_idx
    ON capability_eval_case(limitation_id)
    WHERE limitation_id != '';

CREATE INDEX capability_eval_case_rate_global_idx
    ON capability_eval_case(origin, created_at DESC);

CREATE INDEX capability_eval_case_rate_session_idx
    ON capability_eval_case(origin, session_id, created_at DESC);

CREATE UNIQUE INDEX capability_eval_case_idempotency_idx
    ON capability_eval_case(idempotency_key)
    WHERE idempotency_key != '';

CREATE TABLE capability_eval_case_audit (
    id          TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    case_id     TEXT NOT NULL REFERENCES capability_eval_case(id) ON DELETE CASCADE,
    action      TEXT NOT NULL CHECK (action IN ('proposed', 'activated', 'updated', 'retired')),
    surface     TEXT NOT NULL CHECK (surface IN ('cli', 'chat', 'agent')),
    from_digest TEXT NOT NULL DEFAULT '' CHECK (length(from_digest) <= 64),
    to_digest   TEXT NOT NULL CHECK (length(to_digest) = 64),
    reason      TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 512),
    created_at  TEXT NOT NULL
);

CREATE INDEX capability_eval_case_audit_case_idx
    ON capability_eval_case_audit(case_id, created_at DESC);

CREATE TABLE capability_eval_run (
    id            TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    label         TEXT NOT NULL DEFAULT '' CHECK (length(label) <= 128),
    agent_id      TEXT NOT NULL CHECK (length(agent_id) BETWEEN 1 AND 64),
    eval_digest   TEXT NOT NULL CHECK (length(eval_digest) = 64),
    suite_digest  TEXT NOT NULL CHECK (length(suite_digest) = 64),
    mode          TEXT NOT NULL CHECK (mode IN ('deterministic', 'live', 'all')),
    status        TEXT NOT NULL CHECK (status IN ('passed', 'failed', 'budget_exhausted')),
    cases_total   INTEGER NOT NULL CHECK (cases_total >= 0),
    cases_passed  INTEGER NOT NULL CHECK (cases_passed >= 0),
    cases_failed  INTEGER NOT NULL CHECK (cases_failed >= 0),
    cases_skipped INTEGER NOT NULL DEFAULT 0 CHECK (cases_skipped >= 0),
    mean_score    REAL NOT NULL CHECK (mean_score >= 0.0 AND mean_score <= 1.0),
    cost_micros   INTEGER NOT NULL DEFAULT 0 CHECK (cost_micros >= 0),
    budget_micros INTEGER NOT NULL DEFAULT 0 CHECK (budget_micros >= 0),
    created_at    TEXT NOT NULL
);

CREATE INDEX capability_eval_run_agent_created_idx
    ON capability_eval_run(agent_id, created_at DESC, id DESC);

CREATE TABLE capability_eval_case_result (
    run_id       TEXT NOT NULL REFERENCES capability_eval_run(id) ON DELETE CASCADE,
    case_id      TEXT NOT NULL REFERENCES capability_eval_case(id) ON DELETE RESTRICT,
    case_digest  TEXT NOT NULL CHECK (length(case_digest) = 64),
    passed       INTEGER NOT NULL CHECK (passed IN (0, 1)),
    score        REAL NOT NULL CHECK (score >= 0.0 AND score <= 1.0),
    failure_code TEXT NOT NULL DEFAULT '' CHECK (length(failure_code) <= 64),
    cost_micros  INTEGER NOT NULL DEFAULT 0 CHECK (cost_micros >= 0),
    duration_ms  INTEGER NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
    PRIMARY KEY (run_id, case_id)
);

CREATE INDEX capability_eval_case_result_case_idx
    ON capability_eval_case_result(case_id, run_id);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "capability_eval",
		Steps: []sqlite.Step{
			{
				Version: 46,
				SQL:     schemaDDL,
			},
		},
	}
}
