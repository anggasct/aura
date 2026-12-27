package reviewer

import (
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	schemaStepVersion    = 92
	schemaStep178Version = 178
)

const schemaStep178SQL = `
ALTER TABLE reviewer_state ADD COLUMN unavailable_since TEXT NOT NULL DEFAULT '';
ALTER TABLE reviewer_state ADD COLUMN unavailable_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE reviewer_rule ADD COLUMN sentence TEXT NOT NULL DEFAULT '';
`

const schemaStep92SQL = `
CREATE TABLE reviewer_state (
    id              INTEGER PRIMARY KEY CHECK (id = 1),
    paused          INTEGER NOT NULL DEFAULT 0 CHECK (paused IN (0, 1)),
    paused_at       TEXT NOT NULL DEFAULT '',
    paused_by       TEXT NOT NULL DEFAULT '',
    last_digest_at  TEXT NOT NULL DEFAULT '',
    updated_at      TEXT NOT NULL
);

CREATE TABLE reviewer_rule (
    id                TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    owner_id          TEXT NOT NULL,
    version           INTEGER NOT NULL CHECK (version >= 1),
    name              TEXT NOT NULL CHECK (length(trim(name)) BETWEEN 1 AND 120),
    description       TEXT NOT NULL CHECK (length(trim(description)) BETWEEN 1 AND 1000),
    effect            TEXT NOT NULL CHECK (effect IN ('allow', 'escalate', 'deny')),
    enabled           INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    scope_json        TEXT NOT NULL CHECK (json_valid(scope_json)),
    limits_json       TEXT NOT NULL CHECK (json_valid(limits_json)),
    rule_sha256       TEXT NOT NULL CHECK (length(rule_sha256) = 64),
    origin            TEXT NOT NULL CHECK (origin IN ('owner', 'suggestion_accepted')),
    approved_card_id  TEXT NOT NULL DEFAULT '',
    expires_at        TEXT NOT NULL DEFAULT '',
    revoked_at        TEXT NOT NULL DEFAULT '',
    revoked_reason    TEXT NOT NULL DEFAULT '',
    created_at        TEXT NOT NULL,
    updated_at        TEXT NOT NULL
);
CREATE INDEX reviewer_rule_owner_enabled_idx ON reviewer_rule(owner_id, enabled, effect);

CREATE TABLE reviewer_rule_revision (
    rule_id           TEXT NOT NULL REFERENCES reviewer_rule(id) ON DELETE CASCADE,
    version           INTEGER NOT NULL CHECK (version >= 1),
    effect            TEXT NOT NULL CHECK (effect IN ('allow', 'escalate', 'deny')),
    scope_json        TEXT NOT NULL CHECK (json_valid(scope_json)),
    limits_json       TEXT NOT NULL CHECK (json_valid(limits_json)),
    rule_sha256       TEXT NOT NULL CHECK (length(rule_sha256) = 64),
    change_kind       TEXT NOT NULL CHECK (change_kind IN ('create', 'update', 'undo', 'delete')),
    actor             TEXT NOT NULL,
    approved_card_id  TEXT NOT NULL DEFAULT '',
    created_at        TEXT NOT NULL,
    PRIMARY KEY (rule_id, version)
);

CREATE TABLE reviewer_decision (
    id                   TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    session_id           TEXT NOT NULL,
    turn_id              TEXT NOT NULL,
    tool_call_id         TEXT NOT NULL,
    idempotency_key      TEXT NOT NULL,
    effect_intent_id     TEXT NOT NULL DEFAULT '',
    tool_name            TEXT NOT NULL,
    tool_version         TEXT NOT NULL,
    operation_id         TEXT NOT NULL DEFAULT '',
    operation_class      TEXT NOT NULL,
    trust_tier           TEXT NOT NULL CHECK (trust_tier IN ('L0', 'L1', 'L2')),
    request_digest       TEXT NOT NULL CHECK (length(request_digest) = 64),
    arguments_digest     TEXT NOT NULL CHECK (length(arguments_digest) = 64),
    tainted              INTEGER NOT NULL CHECK (tainted IN (0, 1)),
    verdict              TEXT NOT NULL CHECK (verdict IN ('approve', 'escalate', 'deny', 'advisory', 'error_fallback')),
    rule_id              TEXT NOT NULL DEFAULT '',
    rule_version         INTEGER NOT NULL DEFAULT 0 CHECK (rule_version >= 0),
    confidence           TEXT NOT NULL DEFAULT '' CHECK (confidence IN ('', 'high', 'medium', 'low')),
    reason               TEXT NOT NULL DEFAULT '',
    assessment_json      TEXT NOT NULL DEFAULT '' CHECK (assessment_json = '' OR json_valid(assessment_json)),
    fallback_reason      TEXT NOT NULL DEFAULT '',
    model_definition_id  TEXT NOT NULL DEFAULT '',
    cost_micros          INTEGER NOT NULL DEFAULT 0 CHECK (cost_micros >= 0),
    latency_ms           INTEGER NOT NULL DEFAULT 0 CHECK (latency_ms >= 0),
    digest_sent_at       TEXT NOT NULL DEFAULT '',
    created_at           TEXT NOT NULL
);
CREATE INDEX reviewer_decision_created_idx ON reviewer_decision(created_at DESC, id);
CREATE INDEX reviewer_decision_digest_idx ON reviewer_decision(digest_sent_at, verdict, created_at) WHERE digest_sent_at = '';
CREATE INDEX reviewer_decision_rule_day_idx ON reviewer_decision(rule_id, verdict, created_at) WHERE rule_id <> '';
CREATE INDEX reviewer_decision_session_idx ON reviewer_decision(session_id, created_at DESC);

CREATE TABLE reviewer_approval_pattern (
    pattern_key      TEXT PRIMARY KEY CHECK (length(pattern_key) BETWEEN 1 AND 128),
    tool_name        TEXT NOT NULL,
    operation_id     TEXT NOT NULL DEFAULT '',
    shape_json       TEXT NOT NULL CHECK (json_valid(shape_json)),
    approval_count   INTEGER NOT NULL DEFAULT 0 CHECK (approval_count >= 0),
    rejection_count  INTEGER NOT NULL DEFAULT 0 CHECK (rejection_count >= 0),
    first_seen_at    TEXT NOT NULL,
    last_seen_at     TEXT NOT NULL
);

CREATE TABLE reviewer_suggestion (
    id                TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    pattern_key       TEXT NOT NULL UNIQUE,
    status            TEXT NOT NULL CHECK (status IN ('pending', 'accepted', 'dismissed')),
    draft_name        TEXT NOT NULL,
    draft_description TEXT NOT NULL,
    draft_scope_json  TEXT NOT NULL CHECK (json_valid(draft_scope_json)),
    draft_limits_json TEXT NOT NULL CHECK (json_valid(draft_limits_json)),
    evidence_count    INTEGER NOT NULL CHECK (evidence_count >= 1),
    cooldown_until    TEXT NOT NULL DEFAULT '',
    accepted_rule_id  TEXT NOT NULL DEFAULT '',
    created_at        TEXT NOT NULL,
    updated_at        TEXT NOT NULL
);
CREATE INDEX reviewer_suggestion_status_idx ON reviewer_suggestion(status, created_at DESC);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "reviewer",
		Steps: []sqlite.Step{
			{Version: schemaStepVersion, SQL: schemaStep92SQL},
			{Version: schemaStep178Version, SQL: schemaStep178SQL},
		},
	}
}
