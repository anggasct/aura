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

const clarificationStepVersion = 50

const clarificationStepSQL = `
CREATE TABLE pending_clarification (
    token_id            TEXT PRIMARY KEY,
    clarification_id    TEXT NOT NULL UNIQUE,
    run_key             TEXT NOT NULL REFERENCES durable_run(key) ON DELETE CASCADE,
    signal_name         TEXT NOT NULL,
    session_id          TEXT NOT NULL,
    turn_id             TEXT NOT NULL,
    persona_id          TEXT NOT NULL,
    channel             TEXT NOT NULL CHECK (channel IN ('telegram','discord','http')),
    account_name        TEXT NOT NULL DEFAULT '',
    owner_actor         TEXT NOT NULL DEFAULT '',
    scope_a             TEXT NOT NULL DEFAULT '',
    scope_b             TEXT NOT NULL DEFAULT '',
    delivery_channel    TEXT NOT NULL DEFAULT '',
    delivery_message_id TEXT NOT NULL DEFAULT '',
    delivery_closed     INTEGER NOT NULL DEFAULT 0 CHECK (delivery_closed IN (0, 1)),
    questions_json      TEXT NOT NULL CHECK (json_valid(questions_json) AND length(CAST(questions_json AS BLOB)) <= 16384),
    draft_answers_json  TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(draft_answers_json) AND length(CAST(draft_answers_json AS BLOB)) <= 32768),
    current_index       INTEGER NOT NULL DEFAULT 0 CHECK (current_index >= 0 AND current_index < 4),
    awaiting_free_text  INTEGER NOT NULL DEFAULT 0 CHECK (awaiting_free_text IN (0, 1)),
    state               TEXT NOT NULL CHECK (state IN ('opening','pending','answered','free_text','cancelled','expired')),
    resolution_json     TEXT NOT NULL DEFAULT '' CHECK (resolution_json = '' OR json_valid(resolution_json)),
    resolved_by         TEXT NOT NULL DEFAULT '',
    created_at          TEXT NOT NULL,
    expires_at          TEXT NOT NULL,
    resolved_at         TEXT NOT NULL DEFAULT '',
    CHECK (
        (state IN ('answered','free_text') AND resolved_by <> '') OR
        (state = 'cancelled') OR
        (state IN ('opening','pending','expired') AND resolved_by = '')
    ),
    CHECK ((state IN ('answered','free_text')) = (resolution_json <> '')),
    CHECK ((state IN ('answered','free_text','cancelled','expired')) = (resolved_at <> ''))
);

CREATE UNIQUE INDEX pending_clarification_active_session_uidx
    ON pending_clarification(session_id)
    WHERE state IN ('opening', 'pending');

CREATE INDEX pending_clarification_run_idx
    ON pending_clarification(run_key, state);

CREATE INDEX pending_clarification_pending_idx
    ON pending_clarification(state, expires_at)
    WHERE state IN ('opening', 'pending');

CREATE INDEX pending_clarification_unclosed_idx
    ON pending_clarification(delivery_closed)
    WHERE delivery_closed = 0 AND state IN ('answered','free_text','cancelled','expired') AND delivery_message_id <> '';
`

const multiSurfaceDeliveryStepVersion = 70

const multiSurfaceDeliveryStepSQL = `
PRAGMA defer_foreign_keys = ON;

CREATE TABLE durable_approval_card_new (
    token_id              TEXT PRIMARY KEY,
    approval_id           TEXT NOT NULL UNIQUE,
    kind                  TEXT NOT NULL DEFAULT 'turn' CHECK (kind IN ('turn','pairing','device_grant')),
    risk_class            TEXT NOT NULL DEFAULT '' CHECK (risk_class IN ('','read','change','trust_grant','destructive')),
    fresh_approval        INTEGER NOT NULL DEFAULT 0 CHECK (fresh_approval IN (0, 1)),
    run_key               TEXT REFERENCES durable_run(key) ON DELETE CASCADE,
    signal_name           TEXT NOT NULL,
    session_id            TEXT NOT NULL,
    turn_id               TEXT NOT NULL,
    tool_name             TEXT NOT NULL,
    tool_version          TEXT NOT NULL,
    arguments_digest      TEXT NOT NULL CHECK (length(arguments_digest) = 64),
    preview_digest        TEXT NOT NULL DEFAULT '' CHECK (preview_digest = '' OR length(preview_digest) = 64),
    requester_principal   TEXT NOT NULL,
    requester_class       TEXT NOT NULL CHECK (requester_class IN ('owner','trusted','public')),
    persona_id            TEXT NOT NULL,
    channel               TEXT NOT NULL CHECK (channel IN ('discord','telegram','http','app')),
    account_name          TEXT NOT NULL DEFAULT '',
    owner_actor           TEXT NOT NULL DEFAULT '',
    scope_a               TEXT NOT NULL DEFAULT '',
    scope_b               TEXT NOT NULL DEFAULT '',
    requester_dest_json   TEXT NOT NULL DEFAULT '',
    delivery_channel      TEXT NOT NULL DEFAULT '',
    delivery_message_id   TEXT NOT NULL DEFAULT '',
    delivery_closed       INTEGER NOT NULL DEFAULT 0 CHECK (delivery_closed IN (0, 1)),
    is_document           INTEGER NOT NULL DEFAULT 0 CHECK (is_document IN (0, 1)),
    card_text             TEXT NOT NULL,
    card_entities_json    TEXT NOT NULL DEFAULT '',
    full_arguments_text   TEXT CHECK (full_arguments_text IS NULL OR length(CAST(full_arguments_text AS BLOB)) <= 262144),
    reason_code           TEXT NOT NULL DEFAULT '',
    taint_source          TEXT NOT NULL DEFAULT '',
    standing_allowed      INTEGER NOT NULL DEFAULT 0 CHECK (standing_allowed IN (0, 1)),
    standing_ttl_ns       INTEGER NOT NULL DEFAULT 0 CHECK (standing_ttl_ns >= 0),
    scoped_grant_key      TEXT NOT NULL DEFAULT '',
    scoped_grant_label    TEXT NOT NULL DEFAULT '',
    state                 TEXT NOT NULL CHECK (state IN ('opening','pending','resolved','expired','cancelled')),
    decision              TEXT NOT NULL DEFAULT '' CHECK (decision IN ('','approved','allowed_for','allowed_scoped','rejected')),
    resolved_by           TEXT NOT NULL DEFAULT '',
    resolved_surface      TEXT NOT NULL DEFAULT '',
    resolved_device_label TEXT NOT NULL DEFAULT '',
    created_at            TEXT NOT NULL,
    expires_at            TEXT NOT NULL,
    resolved_at           TEXT NOT NULL DEFAULT '',
    CHECK ((kind = 'turn') = (run_key IS NOT NULL)),
    CHECK (NOT (standing_allowed = 1 AND scoped_grant_key <> '')),
    CHECK ((state = 'resolved') = (decision <> ''))
);

INSERT INTO durable_approval_card_new (
    token_id, approval_id, kind, risk_class, fresh_approval, run_key, signal_name, session_id, turn_id,
    tool_name, tool_version, arguments_digest, preview_digest,
    requester_principal, requester_class, persona_id,
    channel, account_name, owner_actor, scope_a, scope_b,
    requester_dest_json, delivery_channel, delivery_message_id,
    delivery_closed, is_document, card_text, card_entities_json,
    full_arguments_text, reason_code, taint_source,
    standing_allowed, standing_ttl_ns, scoped_grant_key, scoped_grant_label,
    state, decision, resolved_by, resolved_surface, resolved_device_label,
    created_at, expires_at, resolved_at
)
SELECT
    token_id, approval_id, 'turn', '', 0, run_key, signal_name, session_id, turn_id,
    tool_name, tool_version, arguments_digest, preview_digest,
    requester_principal, requester_class, persona_id,
    channel, account_name, owner_actor, scope_a, scope_b,
    requester_dest_json, delivery_channel, delivery_message_id,
    delivery_closed, is_document, card_text, card_entities_json,
    full_arguments_text, reason_code, taint_source,
    standing_allowed, standing_ttl_ns, scoped_grant_key, scoped_grant_label,
    state, decision, resolved_by, '', '',
    created_at, expires_at, resolved_at
FROM durable_approval_card;

DROP TABLE durable_approval_card;
ALTER TABLE durable_approval_card_new RENAME TO durable_approval_card;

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

CREATE TABLE pending_clarification_new (
    token_id              TEXT PRIMARY KEY,
    clarification_id      TEXT NOT NULL UNIQUE,
    run_key               TEXT NOT NULL REFERENCES durable_run(key) ON DELETE CASCADE,
    signal_name           TEXT NOT NULL,
    session_id            TEXT NOT NULL,
    turn_id               TEXT NOT NULL,
    persona_id            TEXT NOT NULL,
    channel               TEXT NOT NULL CHECK (channel IN ('telegram','discord','http','app')),
    account_name          TEXT NOT NULL DEFAULT '',
    owner_actor           TEXT NOT NULL DEFAULT '',
    scope_a               TEXT NOT NULL DEFAULT '',
    scope_b               TEXT NOT NULL DEFAULT '',
    delivery_channel      TEXT NOT NULL DEFAULT '',
    delivery_message_id   TEXT NOT NULL DEFAULT '',
    delivery_closed       INTEGER NOT NULL DEFAULT 0 CHECK (delivery_closed IN (0, 1)),
    questions_json        TEXT NOT NULL CHECK (json_valid(questions_json) AND length(CAST(questions_json AS BLOB)) <= 16384),
    draft_answers_json    TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(draft_answers_json) AND length(CAST(draft_answers_json AS BLOB)) <= 32768),
    current_index         INTEGER NOT NULL DEFAULT 0 CHECK (current_index >= 0 AND current_index < 4),
    awaiting_free_text    INTEGER NOT NULL DEFAULT 0 CHECK (awaiting_free_text IN (0, 1)),
    state                 TEXT NOT NULL CHECK (state IN ('opening','pending','answered','free_text','cancelled','expired')),
    resolution_json       TEXT NOT NULL DEFAULT '' CHECK (resolution_json = '' OR json_valid(resolution_json)),
    resolved_by           TEXT NOT NULL DEFAULT '',
    resolved_surface      TEXT NOT NULL DEFAULT '',
    resolved_device_label TEXT NOT NULL DEFAULT '',
    created_at            TEXT NOT NULL,
    expires_at            TEXT NOT NULL,
    resolved_at           TEXT NOT NULL DEFAULT '',
    CHECK (
        (state IN ('answered','free_text') AND resolved_by <> '') OR
        (state = 'cancelled') OR
        (state IN ('opening','pending','expired') AND resolved_by = '')
    ),
    CHECK ((state IN ('answered','free_text')) = (resolution_json <> '')),
    CHECK ((state IN ('answered','free_text','cancelled','expired')) = (resolved_at <> ''))
);

INSERT INTO pending_clarification_new (
    token_id, clarification_id, run_key, signal_name, session_id, turn_id, persona_id,
    channel, account_name, owner_actor, scope_a, scope_b,
    delivery_channel, delivery_message_id, delivery_closed,
    questions_json, draft_answers_json, current_index, awaiting_free_text,
    state, resolution_json, resolved_by, resolved_surface, resolved_device_label,
    created_at, expires_at, resolved_at
)
SELECT
    token_id, clarification_id, run_key, signal_name, session_id, turn_id, persona_id,
    channel, account_name, owner_actor, scope_a, scope_b,
    delivery_channel, delivery_message_id, delivery_closed,
    questions_json, draft_answers_json, current_index, awaiting_free_text,
    state, resolution_json, resolved_by, '', '',
    created_at, expires_at, resolved_at
FROM pending_clarification;

DROP TABLE pending_clarification;
ALTER TABLE pending_clarification_new RENAME TO pending_clarification;

CREATE UNIQUE INDEX pending_clarification_active_session_uidx
    ON pending_clarification(session_id)
    WHERE state IN ('opening', 'pending');

CREATE INDEX pending_clarification_run_idx
    ON pending_clarification(run_key, state);

CREATE INDEX pending_clarification_pending_idx
    ON pending_clarification(state, expires_at)
    WHERE state IN ('opening', 'pending');

CREATE INDEX pending_clarification_unclosed_idx
    ON pending_clarification(delivery_closed)
    WHERE delivery_closed = 0 AND state IN ('answered','free_text','cancelled','expired') AND delivery_message_id <> '';

CREATE TABLE durable_approval_delivery (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    token_id TEXT NOT NULL REFERENCES durable_approval_card(token_id) ON DELETE CASCADE,
    surface TEXT NOT NULL CHECK (surface IN ('discord', 'telegram', 'http', 'app')),
    account_name TEXT NOT NULL DEFAULT '',
    owner_actor TEXT NOT NULL DEFAULT '',
    scope_a TEXT NOT NULL DEFAULT '',
    scope_b TEXT NOT NULL DEFAULT '',
    message_id TEXT NOT NULL DEFAULT '',
    closed INTEGER NOT NULL DEFAULT 0 CHECK (closed IN (0, 1)),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    closed_at TEXT NOT NULL DEFAULT '',
    UNIQUE (token_id, surface, account_name, scope_a, scope_b)
);

CREATE INDEX durable_approval_delivery_token_idx
    ON durable_approval_delivery(token_id, closed);

CREATE INDEX durable_approval_delivery_unclosed_idx
    ON durable_approval_delivery(closed, surface)
    WHERE closed = 0;

CREATE TABLE pending_clarification_delivery (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    token_id TEXT NOT NULL REFERENCES pending_clarification(token_id) ON DELETE CASCADE,
    surface TEXT NOT NULL CHECK (surface IN ('discord', 'telegram', 'http', 'app')),
    account_name TEXT NOT NULL DEFAULT '',
    owner_actor TEXT NOT NULL DEFAULT '',
    scope_a TEXT NOT NULL DEFAULT '',
    scope_b TEXT NOT NULL DEFAULT '',
    message_id TEXT NOT NULL DEFAULT '',
    closed INTEGER NOT NULL DEFAULT 0 CHECK (closed IN (0, 1)),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    closed_at TEXT NOT NULL DEFAULT '',
    UNIQUE (token_id, surface, account_name, scope_a, scope_b)
);

CREATE INDEX pending_clarification_delivery_token_idx
    ON pending_clarification_delivery(token_id, closed);

CREATE INDEX pending_clarification_delivery_unclosed_idx
    ON pending_clarification_delivery(closed, surface)
    WHERE closed = 0;

INSERT INTO durable_approval_delivery (
    id, token_id, surface, account_name, owner_actor, scope_a, scope_b,
    message_id, closed, created_at, closed_at
)
SELECT
    'legacy:' || token_id,
    token_id,
    CASE WHEN delivery_channel IN ('discord', 'telegram', 'http', 'app') THEN delivery_channel ELSE channel END,
    account_name,
    owner_actor,
    scope_a,
    scope_b,
    delivery_message_id,
    delivery_closed,
    created_at,
    CASE WHEN delivery_closed = 1 THEN CASE WHEN resolved_at <> '' THEN resolved_at ELSE created_at END ELSE '' END
FROM durable_approval_card
WHERE (state IN ('opening', 'pending') AND (delivery_message_id <> '' OR channel = 'http'))
   OR (delivery_closed = 0 AND delivery_message_id <> '');

INSERT INTO pending_clarification_delivery (
    id, token_id, surface, account_name, owner_actor, scope_a, scope_b,
    message_id, closed, created_at, closed_at
)
SELECT
    'legacy:' || token_id,
    token_id,
    CASE WHEN delivery_channel IN ('discord', 'telegram', 'http', 'app') THEN delivery_channel ELSE channel END,
    account_name,
    owner_actor,
    scope_a,
    scope_b,
    delivery_message_id,
    delivery_closed,
    created_at,
    CASE WHEN delivery_closed = 1 THEN CASE WHEN resolved_at <> '' THEN resolved_at ELSE created_at END ELSE '' END
FROM pending_clarification
WHERE (state IN ('opening', 'pending') AND (delivery_message_id <> '' OR channel = 'http'))
   OR (delivery_closed = 0 AND delivery_message_id <> '');
`

const selfImproveApprovalKindStepVersion = 75

const selfImproveApprovalKindStepSQL = `
CREATE TABLE durable_approval_card_v75 (
    token_id              TEXT PRIMARY KEY,
    approval_id           TEXT NOT NULL UNIQUE,
    kind                  TEXT NOT NULL DEFAULT 'turn' CHECK (kind IN ('turn','pairing','device_grant','self_improve')),
    risk_class            TEXT NOT NULL DEFAULT '' CHECK (risk_class IN ('','read','change','trust_grant','destructive')),
    fresh_approval        INTEGER NOT NULL DEFAULT 0 CHECK (fresh_approval IN (0, 1)),
    run_key               TEXT REFERENCES durable_run(key) ON DELETE CASCADE,
    signal_name           TEXT NOT NULL,
    session_id            TEXT NOT NULL,
    turn_id               TEXT NOT NULL,
    tool_name             TEXT NOT NULL,
    tool_version          TEXT NOT NULL,
    arguments_digest      TEXT NOT NULL CHECK (length(arguments_digest) = 64),
    preview_digest        TEXT NOT NULL DEFAULT '' CHECK (preview_digest = '' OR length(preview_digest) = 64),
    requester_principal   TEXT NOT NULL,
    requester_class       TEXT NOT NULL CHECK (requester_class IN ('owner','trusted','public')),
    persona_id            TEXT NOT NULL,
    channel               TEXT NOT NULL CHECK (channel IN ('discord','telegram','http','app')),
    account_name          TEXT NOT NULL DEFAULT '',
    owner_actor           TEXT NOT NULL DEFAULT '',
    scope_a               TEXT NOT NULL DEFAULT '',
    scope_b               TEXT NOT NULL DEFAULT '',
    requester_dest_json   TEXT NOT NULL DEFAULT '',
    delivery_channel      TEXT NOT NULL DEFAULT '',
    delivery_message_id   TEXT NOT NULL DEFAULT '',
    delivery_closed       INTEGER NOT NULL DEFAULT 0 CHECK (delivery_closed IN (0, 1)),
    is_document           INTEGER NOT NULL DEFAULT 0 CHECK (is_document IN (0, 1)),
    card_text             TEXT NOT NULL,
    card_entities_json    TEXT NOT NULL DEFAULT '',
    full_arguments_text   TEXT CHECK (full_arguments_text IS NULL OR length(CAST(full_arguments_text AS BLOB)) <= 262144),
    reason_code           TEXT NOT NULL DEFAULT '',
    taint_source          TEXT NOT NULL DEFAULT '',
    standing_allowed      INTEGER NOT NULL DEFAULT 0 CHECK (standing_allowed IN (0, 1)),
    standing_ttl_ns       INTEGER NOT NULL DEFAULT 0 CHECK (standing_ttl_ns >= 0),
    scoped_grant_key      TEXT NOT NULL DEFAULT '',
    scoped_grant_label    TEXT NOT NULL DEFAULT '',
    state                 TEXT NOT NULL CHECK (state IN ('opening','pending','resolved','expired','cancelled')),
    decision              TEXT NOT NULL DEFAULT '' CHECK (decision IN ('','approved','allowed_for','allowed_scoped','rejected')),
    resolved_by           TEXT NOT NULL DEFAULT '',
    resolved_surface      TEXT NOT NULL DEFAULT '',
    resolved_device_label TEXT NOT NULL DEFAULT '',
    created_at            TEXT NOT NULL,
    expires_at            TEXT NOT NULL,
    resolved_at           TEXT NOT NULL DEFAULT '',
    CHECK ((kind = 'turn') = (run_key IS NOT NULL)),
    CHECK (NOT (standing_allowed = 1 AND scoped_grant_key <> '')),
    CHECK ((state = 'resolved') = (decision <> ''))
);

INSERT INTO durable_approval_card_v75 (
    token_id, approval_id, kind, risk_class, fresh_approval, run_key, signal_name, session_id, turn_id,
    tool_name, tool_version, arguments_digest, preview_digest,
    requester_principal, requester_class, persona_id,
    channel, account_name, owner_actor, scope_a, scope_b,
    requester_dest_json, delivery_channel, delivery_message_id,
    delivery_closed, is_document, card_text, card_entities_json,
    full_arguments_text, reason_code, taint_source,
    standing_allowed, standing_ttl_ns, scoped_grant_key, scoped_grant_label,
    state, decision, resolved_by, resolved_surface, resolved_device_label,
    created_at, expires_at, resolved_at
)
SELECT
    token_id, approval_id, kind, risk_class, fresh_approval, run_key, signal_name, session_id, turn_id,
    tool_name, tool_version, arguments_digest, preview_digest,
    requester_principal, requester_class, persona_id,
    channel, account_name, owner_actor, scope_a, scope_b,
    requester_dest_json, delivery_channel, delivery_message_id,
    delivery_closed, is_document, card_text, card_entities_json,
    full_arguments_text, reason_code, taint_source,
    standing_allowed, standing_ttl_ns, scoped_grant_key, scoped_grant_label,
    state, decision, resolved_by, resolved_surface, resolved_device_label,
    created_at, expires_at, resolved_at
FROM durable_approval_card;

DROP TABLE durable_approval_card;
ALTER TABLE durable_approval_card_v75 RENAME TO durable_approval_card;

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

const turnDeliveryModesStepVersion = 78

const turnDeliveryModesStepSQL = `
ALTER TABLE durable_session_turn
    ADD COLUMN grant_sequence INTEGER NOT NULL DEFAULT 0 CHECK (grant_sequence >= 0);

UPDATE durable_session_turn SET grant_sequence = sequence WHERE grant_sequence = 0;

CREATE TABLE durable_session_steer (
    id               TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 50),
    session_id       TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
    target_turn_id   TEXT NOT NULL CHECK (length(target_turn_id) BETWEEN 1 AND 64),
    sequence         INTEGER NOT NULL CHECK (sequence > 0),
    state            TEXT NOT NULL CHECK (state IN ('pending', 'consumed', 'promoted', 'cancelled')),
    descriptor_json  TEXT NOT NULL CHECK (json_valid(descriptor_json)),
    consumed_step    INTEGER NOT NULL DEFAULT 0 CHECK (consumed_step >= 0),
    promoted_turn_id TEXT NOT NULL DEFAULT '' CHECK (length(promoted_turn_id) <= 64),
    created_at       TEXT NOT NULL,
    updated_at       TEXT NOT NULL,
    UNIQUE(session_id, sequence),
    FOREIGN KEY (session_id, sequence) REFERENCES runtime_event(session_id, sequence) ON DELETE CASCADE
);

CREATE INDEX durable_session_steer_pending_idx
    ON durable_session_steer(session_id, target_turn_id, sequence)
    WHERE state = 'pending';

CREATE INDEX durable_session_steer_step_idx
    ON durable_session_steer(session_id, target_turn_id, consumed_step, sequence)
    WHERE state = 'consumed';
`

const reviewerAssessmentStepVersion = 91

const reviewerAssessmentStepSQL = `
ALTER TABLE durable_approval_card
    ADD COLUMN reviewer_assessment_json TEXT NOT NULL DEFAULT ''
    CHECK (reviewer_assessment_json = '' OR json_valid(reviewer_assessment_json));
`

const purchaseApprovalKindStepVersion = 119

const purchaseApprovalKindStepSQL = `
CREATE TABLE durable_approval_card_v119 (
    token_id                 TEXT PRIMARY KEY,
    approval_id              TEXT NOT NULL UNIQUE,
    kind                     TEXT NOT NULL DEFAULT 'turn' CHECK (kind IN ('turn','pairing','device_grant','self_improve','purchase')),
    risk_class               TEXT NOT NULL DEFAULT '' CHECK (risk_class IN ('','read','change','trust_grant','destructive')),
    fresh_approval           INTEGER NOT NULL DEFAULT 0 CHECK (fresh_approval IN (0, 1)),
    run_key                  TEXT REFERENCES durable_run(key) ON DELETE CASCADE,
    signal_name              TEXT NOT NULL,
    session_id               TEXT NOT NULL,
    turn_id                  TEXT NOT NULL,
    tool_name                TEXT NOT NULL,
    tool_version             TEXT NOT NULL,
    arguments_digest         TEXT NOT NULL CHECK (length(arguments_digest) = 64),
    preview_digest           TEXT NOT NULL DEFAULT '' CHECK (preview_digest = '' OR length(preview_digest) = 64),
    requester_principal      TEXT NOT NULL,
    requester_class          TEXT NOT NULL CHECK (requester_class IN ('owner','trusted','public')),
    persona_id               TEXT NOT NULL,
    channel                  TEXT NOT NULL CHECK (channel IN ('discord','telegram','http','app')),
    account_name             TEXT NOT NULL DEFAULT '',
    owner_actor              TEXT NOT NULL DEFAULT '',
    scope_a                  TEXT NOT NULL DEFAULT '',
    scope_b                  TEXT NOT NULL DEFAULT '',
    requester_dest_json      TEXT NOT NULL DEFAULT '',
    delivery_channel         TEXT NOT NULL DEFAULT '',
    delivery_message_id      TEXT NOT NULL DEFAULT '',
    delivery_closed          INTEGER NOT NULL DEFAULT 0 CHECK (delivery_closed IN (0, 1)),
    is_document              INTEGER NOT NULL DEFAULT 0 CHECK (is_document IN (0, 1)),
    card_text                TEXT NOT NULL,
    card_entities_json       TEXT NOT NULL DEFAULT '',
    full_arguments_text      TEXT CHECK (full_arguments_text IS NULL OR length(CAST(full_arguments_text AS BLOB)) <= 262144),
    reason_code              TEXT NOT NULL DEFAULT '',
    taint_source             TEXT NOT NULL DEFAULT '',
    standing_allowed         INTEGER NOT NULL DEFAULT 0 CHECK (standing_allowed IN (0, 1)),
    standing_ttl_ns          INTEGER NOT NULL DEFAULT 0 CHECK (standing_ttl_ns >= 0),
    scoped_grant_key         TEXT NOT NULL DEFAULT '',
    scoped_grant_label       TEXT NOT NULL DEFAULT '',
    state                    TEXT NOT NULL CHECK (state IN ('opening','pending','resolved','expired','cancelled')),
    decision                 TEXT NOT NULL DEFAULT '' CHECK (decision IN ('','approved','allowed_for','allowed_scoped','rejected')),
    resolved_by              TEXT NOT NULL DEFAULT '',
    resolved_surface         TEXT NOT NULL DEFAULT '',
    resolved_device_label    TEXT NOT NULL DEFAULT '',
    reviewer_assessment_json TEXT NOT NULL DEFAULT '' CHECK (reviewer_assessment_json = '' OR json_valid(reviewer_assessment_json)),
    purchase_payload_json    TEXT NOT NULL DEFAULT '' CHECK (purchase_payload_json = '' OR json_valid(purchase_payload_json)),
    created_at               TEXT NOT NULL,
    expires_at               TEXT NOT NULL,
    resolved_at              TEXT NOT NULL DEFAULT '',
    CHECK ((kind = 'turn' AND run_key IS NOT NULL) OR (kind IN ('pairing','device_grant','self_improve') AND run_key IS NULL) OR kind = 'purchase'),
    CHECK (NOT (standing_allowed = 1 AND scoped_grant_key <> '')),
    CHECK ((state = 'resolved') = (decision <> ''))
);

INSERT INTO durable_approval_card_v119 (
    token_id, approval_id, kind, risk_class, fresh_approval, run_key, signal_name, session_id, turn_id,
    tool_name, tool_version, arguments_digest, preview_digest,
    requester_principal, requester_class, persona_id,
    channel, account_name, owner_actor, scope_a, scope_b,
    requester_dest_json, delivery_channel, delivery_message_id,
    delivery_closed, is_document, card_text, card_entities_json,
    full_arguments_text, reason_code, taint_source,
    standing_allowed, standing_ttl_ns, scoped_grant_key, scoped_grant_label,
    state, decision, resolved_by, resolved_surface, resolved_device_label,
    reviewer_assessment_json, purchase_payload_json,
    created_at, expires_at, resolved_at
)
SELECT
    token_id, approval_id, kind, risk_class, fresh_approval, run_key, signal_name, session_id, turn_id,
    tool_name, tool_version, arguments_digest, preview_digest,
    requester_principal, requester_class, persona_id,
    channel, account_name, owner_actor, scope_a, scope_b,
    requester_dest_json, delivery_channel, delivery_message_id,
    delivery_closed, is_document, card_text, card_entities_json,
    full_arguments_text, reason_code, taint_source,
    standing_allowed, standing_ttl_ns, scoped_grant_key, scoped_grant_label,
    state, decision, resolved_by, resolved_surface, resolved_device_label,
    reviewer_assessment_json, '',
    created_at, expires_at, resolved_at
FROM durable_approval_card;

DROP TABLE durable_approval_card;
ALTER TABLE durable_approval_card_v119 RENAME TO durable_approval_card;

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

const pairingPayloadStepVersion = 139

const pairingPayloadStepSQL = `
ALTER TABLE durable_approval_card
    ADD COLUMN pairing_payload_json TEXT NOT NULL DEFAULT ''
    CHECK (pairing_payload_json = '' OR json_valid(pairing_payload_json));
`

const askJSONStepVersion = 142

const askJSONStepSQL = `
ALTER TABLE durable_approval_card
    ADD COLUMN ask_json TEXT NOT NULL DEFAULT ''
    CHECK (ask_json = '' OR (json_valid(ask_json) AND length(CAST(ask_json AS BLOB)) <= 32768));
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
			{
				Version: clarificationStepVersion,
				SQL:     clarificationStepSQL,
			},
			{
				Version: multiSurfaceDeliveryStepVersion,
				SQL:     multiSurfaceDeliveryStepSQL,
			},
			{
				Version:            selfImproveApprovalKindStepVersion,
				SQL:                selfImproveApprovalKindStepSQL,
				DisableForeignKeys: true,
			},
			{
				Version: turnDeliveryModesStepVersion,
				SQL:     turnDeliveryModesStepSQL,
			},
			{
				Version: reviewerAssessmentStepVersion,
				SQL:     reviewerAssessmentStepSQL,
			},
			{
				Version:            purchaseApprovalKindStepVersion,
				SQL:                purchaseApprovalKindStepSQL,
				DisableForeignKeys: true,
			},
			{
				Version: pairingPayloadStepVersion,
				SQL:     pairingPayloadStepSQL,
			},
			{
				Version: askJSONStepVersion,
				SQL:     askJSONStepSQL,
			},
		},
	}
}
