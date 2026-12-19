package benchmark

import "github.com/anggasct/aura/internal/platform/sqlite"

const schemaStepVersion = 88

const schemaDDL = `
CREATE TABLE benchmark_fixture (
    id                  TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    slug                TEXT NOT NULL UNIQUE CHECK (length(slug) BETWEEN 1 AND 64),
    title               TEXT NOT NULL CHECK (length(title) BETWEEN 1 AND 160),
    category            TEXT NOT NULL CHECK (category IN (
                            'regression',
                            'doom_loop',
                            'compaction',
                            'prompt_cache',
                            'tool_failure',
                            'taint_safety',
                            'other'
                        )),
    agent_id            TEXT NOT NULL DEFAULT 'main' CHECK (length(agent_id) BETWEEN 1 AND 64),
    limitation_id       TEXT NOT NULL DEFAULT '' CHECK (length(limitation_id) <= 64),
    source_session_hash TEXT NOT NULL DEFAULT '' CHECK (length(source_session_hash) <= 64),
    source_sequence     INTEGER NOT NULL DEFAULT 0 CHECK (source_sequence >= 0),
    source_event_digest TEXT NOT NULL DEFAULT '' CHECK (length(source_event_digest) <= 80),
    source_tainted      INTEGER NOT NULL DEFAULT 0 CHECK (source_tainted IN (0, 1)),
    status              TEXT NOT NULL CHECK (status IN ('proposed', 'active', 'retired')),
    origin              TEXT NOT NULL CHECK (origin IN ('capture', 'owner')),
    fixture_json        TEXT NOT NULL CHECK (json_valid(fixture_json) AND length(fixture_json) <= 131072),
    content_digest      TEXT NOT NULL CHECK (length(content_digest) = 64),
    retired_reason      TEXT NOT NULL DEFAULT '' CHECK (length(retired_reason) <= 512),
    version             INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at          TEXT NOT NULL,
    updated_at          TEXT NOT NULL,
    activated_at        TEXT,
    retired_at          TEXT
);

CREATE INDEX benchmark_fixture_status_category_idx
    ON benchmark_fixture(status, category, slug);

CREATE INDEX benchmark_fixture_limitation_idx
    ON benchmark_fixture(limitation_id)
    WHERE limitation_id != '';

CREATE TABLE benchmark_fixture_audit (
    id          TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    fixture_id  TEXT NOT NULL REFERENCES benchmark_fixture(id) ON DELETE CASCADE,
    action      TEXT NOT NULL CHECK (action IN ('captured', 'activated', 'updated', 'retired')),
    surface     TEXT NOT NULL CHECK (surface IN ('cli', 'chat', 'agent')),
    from_digest TEXT NOT NULL DEFAULT '' CHECK (length(from_digest) <= 64),
    to_digest   TEXT NOT NULL CHECK (length(to_digest) = 64),
    reason      TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 512),
    created_at  TEXT NOT NULL
);

CREATE INDEX benchmark_fixture_audit_fixture_idx
    ON benchmark_fixture_audit(fixture_id, created_at DESC);

CREATE TABLE benchmark_run (
    id                      TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    label                   TEXT NOT NULL DEFAULT '' CHECK (length(label) <= 128),
    agent_id                TEXT NOT NULL CHECK (length(agent_id) BETWEEN 1 AND 64),
    mode                    TEXT NOT NULL CHECK (mode IN ('offline_replay', 'live_ab')),
    status                  TEXT NOT NULL CHECK (status IN ('passed', 'failed', 'budget_exhausted')),
    suite_digest            TEXT NOT NULL CHECK (length(suite_digest) = 64),
    variant_name            TEXT NOT NULL CHECK (length(variant_name) BETWEEN 1 AND 64),
    variant_json            TEXT NOT NULL CHECK (json_valid(variant_json) AND length(variant_json) <= 16384),
    variant_digest          TEXT NOT NULL CHECK (length(variant_digest) = 64),
    fixtures_total          INTEGER NOT NULL CHECK (fixtures_total >= 0),
    trials_per_fixture      INTEGER NOT NULL CHECK (trials_per_fixture BETWEEN 1 AND 10),
    k_value                 INTEGER NOT NULL CHECK (k_value BETWEEN 1 AND 10 AND k_value <= trials_per_fixture),
    trials_completed        INTEGER NOT NULL CHECK (trials_completed >= 0),
    trials_passed           INTEGER NOT NULL CHECK (trials_passed >= 0),
    trials_skipped          INTEGER NOT NULL DEFAULT 0 CHECK (trials_skipped >= 0),
    pass_at_1               REAL NOT NULL CHECK (pass_at_1 >= 0.0 AND pass_at_1 <= 1.0),
    pass_at_k               REAL NOT NULL CHECK (pass_at_k >= 0.0 AND pass_at_k <= 1.0),
    pass_pow_k              REAL NOT NULL CHECK (pass_pow_k >= 0.0 AND pass_pow_k <= 1.0),
    loop_rate               REAL NOT NULL CHECK (loop_rate >= 0.0 AND loop_rate <= 1.0),
    mean_loop_interventions REAL NOT NULL CHECK (mean_loop_interventions >= 0.0),
    cache_hit_ratio         REAL NOT NULL CHECK (cache_hit_ratio >= 0.0 AND cache_hit_ratio <= 1.0),
    prompt_tokens_total     INTEGER NOT NULL DEFAULT 0 CHECK (prompt_tokens_total >= 0),
    cached_tokens_total     INTEGER NOT NULL DEFAULT 0 CHECK (cached_tokens_total >= 0),
    output_tokens_total     INTEGER NOT NULL DEFAULT 0 CHECK (output_tokens_total >= 0),
    thinking_tokens_total   INTEGER NOT NULL DEFAULT 0 CHECK (thinking_tokens_total >= 0),
    mean_cost_micros        INTEGER NOT NULL DEFAULT 0 CHECK (mean_cost_micros >= 0),
    total_cost_micros       INTEGER NOT NULL DEFAULT 0 CHECK (total_cost_micros >= 0),
    budget_micros           INTEGER NOT NULL DEFAULT 0 CHECK (budget_micros >= 0),
    p50_duration_ms         INTEGER NOT NULL DEFAULT 0 CHECK (p50_duration_ms >= 0),
    p95_duration_ms         INTEGER NOT NULL DEFAULT 0 CHECK (p95_duration_ms >= 0),
    created_at              TEXT NOT NULL
);

CREATE INDEX benchmark_run_agent_created_idx
    ON benchmark_run(agent_id, created_at DESC, id DESC);

CREATE INDEX benchmark_run_suite_variant_idx
    ON benchmark_run(suite_digest, variant_digest, created_at DESC);

CREATE TABLE benchmark_trial (
    run_id             TEXT NOT NULL REFERENCES benchmark_run(id) ON DELETE CASCADE,
    fixture_id         TEXT NOT NULL REFERENCES benchmark_fixture(id) ON DELETE RESTRICT,
    trial_index        INTEGER NOT NULL CHECK (trial_index BETWEEN 1 AND 10),
    fixture_digest     TEXT NOT NULL CHECK (length(fixture_digest) = 64),
    passed             INTEGER NOT NULL CHECK (passed IN (0, 1)),
    score              REAL NOT NULL CHECK (score >= 0.0 AND score <= 1.0),
    loop_triggered     INTEGER NOT NULL DEFAULT 0 CHECK (loop_triggered IN (0, 1)),
    loop_interventions INTEGER NOT NULL DEFAULT 0 CHECK (loop_interventions >= 0),
    prompt_tokens      INTEGER NOT NULL DEFAULT 0 CHECK (prompt_tokens >= 0),
    cached_tokens      INTEGER NOT NULL DEFAULT 0 CHECK (cached_tokens >= 0),
    output_tokens      INTEGER NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    thinking_tokens    INTEGER NOT NULL DEFAULT 0 CHECK (thinking_tokens >= 0),
    tool_calls         INTEGER NOT NULL DEFAULT 0 CHECK (tool_calls >= 0),
    cost_micros        INTEGER NOT NULL DEFAULT 0 CHECK (cost_micros >= 0),
    duration_ms        INTEGER NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
    failure_code       TEXT NOT NULL DEFAULT '' CHECK (length(failure_code) <= 64),
    trace_digest       TEXT NOT NULL DEFAULT '' CHECK (length(trace_digest) <= 64),
    PRIMARY KEY (run_id, fixture_id, trial_index)
);

CREATE INDEX benchmark_trial_fixture_idx
    ON benchmark_trial(fixture_id, run_id);

CREATE TABLE benchmark_ab_comparison (
    id               TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    baseline_run_id  TEXT NOT NULL REFERENCES benchmark_run(id) ON DELETE CASCADE,
    candidate_run_id TEXT NOT NULL REFERENCES benchmark_run(id) ON DELETE CASCADE,
    suite_digest     TEXT NOT NULL CHECK (length(suite_digest) = 64),
    gate_policy_json TEXT NOT NULL CHECK (json_valid(gate_policy_json) AND length(gate_policy_json) <= 8192),
    verdict          TEXT NOT NULL CHECK (verdict IN ('pass', 'fail', 'inconclusive_budget')),
    summary_json     TEXT NOT NULL CHECK (json_valid(summary_json) AND length(summary_json) <= 32768),
    created_at       TEXT NOT NULL
);

CREATE INDEX benchmark_ab_comparison_runs_idx
    ON benchmark_ab_comparison(baseline_run_id, candidate_run_id, created_at DESC);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "eval_benchmark",
		Steps: []sqlite.Step{
			{
				Version: schemaStepVersion,
				SQL:     schemaDDL,
			},
		},
	}
}
