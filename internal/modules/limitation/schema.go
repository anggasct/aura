package limitation

import "github.com/anggasct/aura/internal/platform/sqlite"

const schemaDDL = `
CREATE TABLE limitation_entry (
    id                    TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    fingerprint           TEXT NOT NULL UNIQUE CHECK (length(fingerprint) = 64),
    category              TEXT NOT NULL CHECK (category IN (
                              'missing_capability',
                              'tool_failure',
                              'unsupported_source',
                              'policy_block',
                              'budget_limit',
                              'approval_friction',
                              'owner_correction',
                              'other'
                          )),
    capability_group      TEXT NOT NULL CHECK (length(capability_group) BETWEEN 1 AND 64),
    signal_kind           TEXT NOT NULL CHECK (signal_kind IN (
                              'capability_unavailable',
                              'tool_error',
                              'unsupported_source',
                              'policy_denied',
                              'approval_denied',
                              'approval_friction',
                              'budget_exceeded',
                              'turn_failed',
                              'repeated_request',
                              'agent_self_report',
                              'agent_self_report_tainted',
                              'owner_manual'
                          )),
    subject_key           TEXT NOT NULL CHECK (length(subject_key) BETWEEN 1 AND 128),
    origin                TEXT NOT NULL CHECK (origin IN ('observed', 'self_report', 'owner')),
    status                TEXT NOT NULL CHECK (status IN (
                              'open',
                              'wanted',
                              'by_design',
                              'resolved',
                              'not_a_problem',
                              'do_not_pursue'
                          )),
    severity              TEXT NOT NULL CHECK (severity IN ('low', 'medium', 'high', 'critical')),
    summary               TEXT NOT NULL CHECK (length(summary) BETWEEN 1 AND 240),
    detail                TEXT NOT NULL DEFAULT '' CHECK (length(detail) <= 1024),
    tainted               INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0, 1)),
    taint_source          TEXT NOT NULL DEFAULT '' CHECK (length(taint_source) <= 120),
    occurrence_count      INTEGER NOT NULL DEFAULT 1 CHECK (occurrence_count >= 1),
    distinct_sessions     INTEGER NOT NULL DEFAULT 0 CHECK (distinct_sessions >= 0),
    owner_occurrences     INTEGER NOT NULL DEFAULT 0 CHECK (owner_occurrences >= 0),
    non_owner_occurrences INTEGER NOT NULL DEFAULT 0 CHECK (non_owner_occurrences >= 0),
    eval_case_id          TEXT NOT NULL DEFAULT '' CHECK (length(eval_case_id) <= 64),
    triage_note           TEXT NOT NULL DEFAULT '' CHECK (length(triage_note) <= 512),
    triaged_at            TEXT,
    first_seen_at         TEXT NOT NULL,
    last_seen_at          TEXT NOT NULL,
    updated_at            TEXT NOT NULL
);

CREATE INDEX limitation_entry_status_rank_idx
    ON limitation_entry(status, tainted, occurrence_count DESC, last_seen_at DESC);

CREATE INDEX limitation_entry_group_status_idx
    ON limitation_entry(capability_group, status, last_seen_at DESC);

CREATE INDEX limitation_entry_eval_case_idx
    ON limitation_entry(eval_case_id)
    WHERE eval_case_id != '';

CREATE INDEX limitation_entry_last_seen_idx
    ON limitation_entry(last_seen_at DESC);

CREATE TABLE limitation_occurrence (
    id              TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    entry_id        TEXT NOT NULL REFERENCES limitation_entry(id) ON DELETE CASCADE,
    source          TEXT NOT NULL CHECK (source IN ('observed', 'self_report', 'owner')),
    principal_class TEXT NOT NULL CHECK (principal_class IN ('owner', 'trusted', 'public')),
    agent_id        TEXT NOT NULL DEFAULT '' CHECK (length(agent_id) <= 64),
    origin          TEXT NOT NULL DEFAULT '' CHECK (length(origin) <= 64),
    session_id      TEXT NOT NULL DEFAULT '' CHECK (
                        length(session_id) <= 128 AND (principal_class = 'owner' OR session_id = '')
                    ),
    turn_id         TEXT NOT NULL DEFAULT '' CHECK (
                        length(turn_id) <= 128 AND (principal_class = 'owner' OR turn_id = '')
                    ),
    tool_name       TEXT NOT NULL DEFAULT '' CHECK (length(tool_name) <= 128),
    error_code      TEXT NOT NULL DEFAULT '' CHECK (length(error_code) <= 64),
    excerpt         TEXT NOT NULL DEFAULT '' CHECK (
                        length(excerpt) <= 512 AND (principal_class = 'owner' OR excerpt = '')
                    ),
    tainted         INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0, 1)),
    taint_source    TEXT NOT NULL DEFAULT '' CHECK (length(taint_source) <= 120),
    idempotency_key TEXT NOT NULL DEFAULT '' CHECK (length(idempotency_key) <= 256),
    created_at      TEXT NOT NULL
);

CREATE INDEX limitation_occurrence_entry_created_idx
    ON limitation_occurrence(entry_id, created_at DESC, id DESC);

CREATE UNIQUE INDEX limitation_occurrence_dedupe_idx
    ON limitation_occurrence(entry_id, idempotency_key)
    WHERE idempotency_key != '';

CREATE UNIQUE INDEX limitation_occurrence_self_report_key_idx
    ON limitation_occurrence(source, idempotency_key)
    WHERE source = 'self_report' AND idempotency_key != '';

CREATE INDEX limitation_occurrence_rate_idx
    ON limitation_occurrence(source, session_id, created_at DESC);

CREATE INDEX limitation_occurrence_created_idx
    ON limitation_occurrence(created_at);

CREATE TABLE limitation_triage_event (
    id            TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    entry_id      TEXT NOT NULL REFERENCES limitation_entry(id) ON DELETE CASCADE,
    surface       TEXT NOT NULL CHECK (surface IN ('cli', 'chat')),
    from_status   TEXT NOT NULL,
    to_status     TEXT NOT NULL,
    from_severity TEXT NOT NULL,
    to_severity   TEXT NOT NULL,
    eval_case_id  TEXT NOT NULL DEFAULT '' CHECK (length(eval_case_id) <= 64),
    note          TEXT NOT NULL DEFAULT '' CHECK (length(note) <= 512),
    created_at    TEXT NOT NULL
);

CREATE INDEX limitation_triage_event_entry_idx
    ON limitation_triage_event(entry_id, created_at DESC);

CREATE TABLE limitation_approval_window (
    id              TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    agent_id        TEXT NOT NULL CHECK (length(agent_id) BETWEEN 1 AND 64),
    tool_name       TEXT NOT NULL CHECK (length(tool_name) BETWEEN 1 AND 128),
    operation_id    TEXT NOT NULL DEFAULT '' CHECK (length(operation_id) <= 128),
    idempotency_key TEXT NOT NULL DEFAULT '' CHECK (length(idempotency_key) <= 256),
    created_at      TEXT NOT NULL
);

CREATE INDEX limitation_approval_window_lookup_idx
    ON limitation_approval_window(agent_id, tool_name, created_at DESC);

CREATE UNIQUE INDEX limitation_approval_window_dedupe_idx
    ON limitation_approval_window(idempotency_key)
    WHERE idempotency_key != '';
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "limitation",
		Steps: []sqlite.Step{
			{
				Version: 43,
				SQL:     schemaDDL,
			},
		},
	}
}
