package sqlite

import (
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const schemaSQL = `
CREATE TABLE durable_host (
    owner TEXT PRIMARY KEY,
    expires_at INTEGER NOT NULL,
    created_at TEXT NOT NULL
);

CREATE TABLE durable_run (
    key TEXT PRIMARY KEY,
    handler TEXT NOT NULL,
    payload BLOB NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('running','succeeded','failed','cancelled')),
    detail TEXT NOT NULL DEFAULT '',
    cancel_requested INTEGER NOT NULL DEFAULT 0 CHECK (cancel_requested IN (0, 1)),
    owner TEXT,
    claim INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE durable_action (
    id INTEGER PRIMARY KEY,
    run_key TEXT NOT NULL REFERENCES durable_run(key) ON DELETE CASCADE,
    action_key TEXT NOT NULL,
    outcome TEXT NOT NULL CHECK (outcome IN ('result','failed')),
    result BLOB NOT NULL,
    detail TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    UNIQUE (run_key, action_key)
);

CREATE TABLE durable_signal (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    run_key TEXT NOT NULL REFERENCES durable_run(key) ON DELETE CASCADE,
    name TEXT NOT NULL,
    seq INTEGER NOT NULL,
    payload BLOB NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE (run_key, name, seq)
);

CREATE TABLE durable_wait (
    run_key TEXT NOT NULL REFERENCES durable_run(key) ON DELETE CASCADE,
    name TEXT NOT NULL,
    seq INTEGER NOT NULL,
    deadline TEXT NOT NULL,
    outcome TEXT NOT NULL CHECK (outcome IN ('pending','signal','timeout')),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (run_key, name, seq)
) WITHOUT ROWID;

CREATE TABLE durable_timer (
    run_key TEXT NOT NULL REFERENCES durable_run(key) ON DELETE CASCADE,
    seq INTEGER NOT NULL,
    fire_at TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (run_key, seq)
) WITHOUT ROWID;

CREATE TABLE durable_approval (
    approval_id TEXT PRIMARY KEY,
    run_key TEXT NOT NULL REFERENCES durable_run(key) ON DELETE CASCADE,
    consumed_at TEXT NOT NULL
);

CREATE TABLE durable_session_turn (
    turn_id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
    sequence INTEGER NOT NULL CHECK (sequence > 0),
    state TEXT NOT NULL CHECK (state IN ('queued','active')),
    descriptor_json TEXT NOT NULL,
    deadline TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE (session_id, sequence),
    FOREIGN KEY (session_id, sequence) REFERENCES runtime_event(session_id, sequence) ON DELETE CASCADE
);

CREATE INDEX durable_run_running_idx ON durable_run(handler) WHERE state = 'running';

CREATE UNIQUE INDEX durable_session_turn_active_idx ON durable_session_turn(session_id) WHERE state = 'active';
`

const approvalCardStepVersion = 47

const approvalCardStepSQL = `
CREATE TABLE durable_approval_card (
    token_id            TEXT PRIMARY KEY,
    approval_id         TEXT NOT NULL UNIQUE,
    run_key             TEXT NOT NULL REFERENCES durable_run(key) ON DELETE CASCADE,
    signal_name         TEXT NOT NULL,
    session_id          TEXT NOT NULL,
    turn_id             TEXT NOT NULL,
    tool_name           TEXT NOT NULL,
    tool_version        TEXT NOT NULL,
    arguments_digest    TEXT NOT NULL CHECK (length(arguments_digest) = 64),
    preview_digest      TEXT NOT NULL DEFAULT '' CHECK (preview_digest = '' OR length(preview_digest) = 64),
    requester_principal TEXT NOT NULL,
    requester_class     TEXT NOT NULL CHECK (requester_class IN ('owner','trusted','public')),
    persona_id          TEXT NOT NULL,
    channel             TEXT NOT NULL CHECK (channel IN ('discord','telegram','http')),
    account_name        TEXT NOT NULL DEFAULT '',
    owner_actor         TEXT NOT NULL DEFAULT '',
    scope_a             TEXT NOT NULL DEFAULT '',
    scope_b             TEXT NOT NULL DEFAULT '',
    requester_dest_json TEXT NOT NULL DEFAULT '',
    delivery_channel    TEXT NOT NULL DEFAULT '',
    delivery_message_id TEXT NOT NULL DEFAULT '',
    delivery_closed     INTEGER NOT NULL DEFAULT 0 CHECK (delivery_closed IN (0, 1)),
    is_document         INTEGER NOT NULL DEFAULT 0 CHECK (is_document IN (0, 1)),
    card_text           TEXT NOT NULL,
    card_entities_json  TEXT NOT NULL DEFAULT '',
    full_arguments_text TEXT CHECK (full_arguments_text IS NULL OR length(CAST(full_arguments_text AS BLOB)) <= 262144),
    reason_code         TEXT NOT NULL DEFAULT '',
    taint_source        TEXT NOT NULL DEFAULT '',
    standing_allowed    INTEGER NOT NULL DEFAULT 0 CHECK (standing_allowed IN (0, 1)),
    standing_ttl_ns     INTEGER NOT NULL DEFAULT 0 CHECK (standing_ttl_ns >= 0),
    scoped_grant_key    TEXT NOT NULL DEFAULT '',
    scoped_grant_label  TEXT NOT NULL DEFAULT '',
    state               TEXT NOT NULL CHECK (state IN ('opening','pending','resolved','expired','cancelled')),
    decision            TEXT NOT NULL DEFAULT '' CHECK (decision IN ('','approved','allowed_for','allowed_scoped','rejected')),
    resolved_by         TEXT NOT NULL DEFAULT '',
    created_at          TEXT NOT NULL,
    expires_at          TEXT NOT NULL,
    resolved_at         TEXT NOT NULL DEFAULT '',
    CHECK (NOT (standing_allowed = 1 AND scoped_grant_key <> '')),
    CHECK ((state = 'resolved') = (decision <> ''))
);

CREATE INDEX durable_approval_card_run_idx
    ON durable_approval_card(run_key, state);

CREATE INDEX durable_approval_card_pending_idx
    ON durable_approval_card(state, expires_at)
    WHERE state IN ('opening', 'pending');

CREATE INDEX durable_approval_card_session_idx
    ON durable_approval_card(session_id, created_at DESC);

CREATE INDEX durable_approval_card_unclosed_idx
    ON durable_approval_card(delivery_closed)
    WHERE delivery_closed = 0 AND state IN ('resolved', 'expired', 'cancelled') AND delivery_message_id <> '';
`

func Schema() dbsqlite.SchemaOwner {
	return dbsqlite.StaticSchema{
		Name: "durable",
		SQL:  schemaSQL,
		Steps: []dbsqlite.Step{
			{
				Version: approvalCardStepVersion,
				SQL:     approvalCardStepSQL,
			},
		},
	}
}
