package usage

import (
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const schemaSQL = `
CREATE TABLE usage_reservation (
    id TEXT PRIMARY KEY,
    invocation_id TEXT NOT NULL,
    attempt INTEGER NOT NULL,
    model_definition_id TEXT NOT NULL,
    window_day TEXT NOT NULL,
    window_month TEXT NOT NULL,
    reserved_cost_micros INTEGER NOT NULL CHECK (reserved_cost_micros >= 0),
    state TEXT NOT NULL CHECK (state IN ('active','settled','expired','reconciled')),
    expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    agent_id TEXT,
    principal_id TEXT,
    principal_class TEXT,
    reserved_tokens INTEGER NOT NULL DEFAULT 0 CHECK (reserved_tokens >= 0),
    UNIQUE(invocation_id, attempt)
);

CREATE TABLE usage_entry (
    id TEXT PRIMARY KEY,
    reservation_id TEXT NOT NULL UNIQUE REFERENCES usage_reservation(id) ON DELETE RESTRICT,
    provider_usage_id TEXT,
    input_tokens INTEGER NOT NULL CHECK (input_tokens >= 0),
    output_tokens INTEGER NOT NULL CHECK (output_tokens >= 0),
    usage_json TEXT NOT NULL,
    cost_micros INTEGER NOT NULL CHECK (cost_micros >= 0),
    accounting TEXT NOT NULL CHECK (accounting IN ('reported','estimated','reconciled')),
    price_version TEXT NOT NULL,
    recorded_at TEXT NOT NULL
);

CREATE INDEX usage_window_idx ON usage_reservation(window_day, window_month, state);

CREATE INDEX usage_reservation_agent_window_idx ON usage_reservation(agent_id, window_month, window_day);

CREATE INDEX usage_reservation_principal_idx ON usage_reservation(principal_id, window_day);
`

const poolSchemaStepVersion = 58

const poolSchemaStep58SQL = `
ALTER TABLE usage_reservation
    ADD COLUMN budget_pool TEXT NOT NULL DEFAULT 'chat'
    CHECK (budget_pool IN ('chat', 'proactive'));

CREATE INDEX usage_reservation_pool_window_idx
    ON usage_reservation(budget_pool, window_day, window_month, state);

CREATE TABLE usage_pool_cap (
    pool TEXT PRIMARY KEY CHECK (pool IN ('proactive')),
    daily_cap_micros INTEGER NOT NULL CHECK (daily_cap_micros >= 0),
    monthly_cap_micros INTEGER NOT NULL CHECK (monthly_cap_micros >= 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);
`

const scopeSchemaStepVersion = 61

const scopeSchemaStep61SQL = `
ALTER TABLE usage_reservation
    ADD COLUMN scope_key TEXT NOT NULL DEFAULT '';

CREATE INDEX usage_reservation_scope_state_idx
    ON usage_reservation(scope_key, state);

CREATE TABLE usage_scope_cap (
    scope_key TEXT PRIMARY KEY CHECK (length(trim(scope_key)) > 0),
    cap_micros INTEGER NOT NULL CHECK (cap_micros > 0),
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);
`

const selfImprovementPoolSchemaStepVersion = 72

const selfImprovementPoolSchemaStep72SQL = `
CREATE TABLE usage_reservation_new (
    id TEXT PRIMARY KEY,
    invocation_id TEXT NOT NULL,
    attempt INTEGER NOT NULL,
    model_definition_id TEXT NOT NULL,
    window_day TEXT NOT NULL,
    window_month TEXT NOT NULL,
    reserved_cost_micros INTEGER NOT NULL CHECK (reserved_cost_micros >= 0),
    state TEXT NOT NULL CHECK (state IN ('active','settled','expired','reconciled')),
    expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    agent_id TEXT,
    principal_id TEXT,
    principal_class TEXT,
    reserved_tokens INTEGER NOT NULL DEFAULT 0 CHECK (reserved_tokens >= 0),
    budget_pool TEXT NOT NULL DEFAULT 'chat'
        CHECK (budget_pool IN ('chat', 'proactive', 'self_improvement')),
    scope_key TEXT NOT NULL DEFAULT '',
    UNIQUE(invocation_id, attempt)
);

INSERT INTO usage_reservation_new (
    id, invocation_id, attempt, model_definition_id, window_day, window_month,
    reserved_cost_micros, state, expires_at, created_at, updated_at,
    agent_id, principal_id, principal_class, reserved_tokens, budget_pool, scope_key
)
SELECT
    id, invocation_id, attempt, model_definition_id, window_day, window_month,
    reserved_cost_micros, state, expires_at, created_at, updated_at,
    agent_id, principal_id, principal_class, reserved_tokens, budget_pool, scope_key
FROM usage_reservation;

DROP TABLE usage_reservation;
ALTER TABLE usage_reservation_new RENAME TO usage_reservation;

CREATE INDEX usage_window_idx
    ON usage_reservation(window_day, window_month, state);
CREATE INDEX usage_reservation_agent_window_idx
    ON usage_reservation(agent_id, window_month, window_day);
CREATE INDEX usage_reservation_principal_idx
    ON usage_reservation(principal_id, window_day);
CREATE INDEX usage_reservation_pool_window_idx
    ON usage_reservation(budget_pool, window_day, window_month, state);
CREATE INDEX usage_reservation_scope_state_idx
    ON usage_reservation(scope_key, state);

CREATE TABLE usage_pool_cap_new (
    pool TEXT PRIMARY KEY CHECK (pool IN ('proactive', 'self_improvement')),
    daily_cap_micros INTEGER NOT NULL CHECK (daily_cap_micros >= 0),
    monthly_cap_micros INTEGER NOT NULL CHECK (monthly_cap_micros >= 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

INSERT INTO usage_pool_cap_new (pool, daily_cap_micros, monthly_cap_micros, updated_at)
SELECT pool, daily_cap_micros, monthly_cap_micros, updated_at
FROM usage_pool_cap;

DROP TABLE usage_pool_cap;
ALTER TABLE usage_pool_cap_new RENAME TO usage_pool_cap;
`

const reviewerPoolSchemaStepVersion = 89

const reviewerPoolSchemaStep89SQL = `
CREATE TABLE usage_reservation_new (
    id TEXT PRIMARY KEY,
    invocation_id TEXT NOT NULL,
    attempt INTEGER NOT NULL,
    model_definition_id TEXT NOT NULL,
    window_day TEXT NOT NULL,
    window_month TEXT NOT NULL,
    reserved_cost_micros INTEGER NOT NULL CHECK (reserved_cost_micros >= 0),
    state TEXT NOT NULL CHECK (state IN ('active','settled','expired','reconciled')),
    expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    agent_id TEXT,
    principal_id TEXT,
    principal_class TEXT,
    reserved_tokens INTEGER NOT NULL DEFAULT 0 CHECK (reserved_tokens >= 0),
    budget_pool TEXT NOT NULL DEFAULT 'chat'
        CHECK (budget_pool IN ('chat', 'proactive', 'self_improvement', 'reviewer')),
    scope_key TEXT NOT NULL DEFAULT '',
    UNIQUE(invocation_id, attempt)
);

INSERT INTO usage_reservation_new (
    id, invocation_id, attempt, model_definition_id, window_day, window_month,
    reserved_cost_micros, state, expires_at, created_at, updated_at,
    agent_id, principal_id, principal_class, reserved_tokens, budget_pool, scope_key
)
SELECT
    id, invocation_id, attempt, model_definition_id, window_day, window_month,
    reserved_cost_micros, state, expires_at, created_at, updated_at,
    agent_id, principal_id, principal_class, reserved_tokens, budget_pool, scope_key
FROM usage_reservation;

DROP TABLE usage_reservation;
ALTER TABLE usage_reservation_new RENAME TO usage_reservation;

CREATE INDEX usage_window_idx
    ON usage_reservation(window_day, window_month, state);
CREATE INDEX usage_reservation_agent_window_idx
    ON usage_reservation(agent_id, window_month, window_day);
CREATE INDEX usage_reservation_principal_idx
    ON usage_reservation(principal_id, window_day);
CREATE INDEX usage_reservation_pool_window_idx
    ON usage_reservation(budget_pool, window_day, window_month, state);
CREATE INDEX usage_reservation_scope_state_idx
    ON usage_reservation(scope_key, state);

CREATE TABLE usage_pool_cap_new (
    pool TEXT PRIMARY KEY CHECK (pool IN ('proactive', 'self_improvement', 'reviewer')),
    daily_cap_micros INTEGER NOT NULL CHECK (daily_cap_micros >= 0),
    monthly_cap_micros INTEGER NOT NULL CHECK (monthly_cap_micros >= 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

INSERT INTO usage_pool_cap_new (pool, daily_cap_micros, monthly_cap_micros, updated_at)
SELECT pool, daily_cap_micros, monthly_cap_micros, updated_at
FROM usage_pool_cap;

DROP TABLE usage_pool_cap;
ALTER TABLE usage_pool_cap_new RENAME TO usage_pool_cap;
`

const consolidationPoolSchemaStepVersion = 105

const consolidationPoolSchemaStep105SQL = `
CREATE TABLE usage_reservation_new (
    id TEXT PRIMARY KEY,
    invocation_id TEXT NOT NULL,
    attempt INTEGER NOT NULL,
    model_definition_id TEXT NOT NULL,
    window_day TEXT NOT NULL,
    window_month TEXT NOT NULL,
    reserved_cost_micros INTEGER NOT NULL CHECK (reserved_cost_micros >= 0),
    state TEXT NOT NULL CHECK (state IN ('active','settled','expired','reconciled')),
    expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    agent_id TEXT,
    principal_id TEXT,
    principal_class TEXT,
    reserved_tokens INTEGER NOT NULL DEFAULT 0 CHECK (reserved_tokens >= 0),
    budget_pool TEXT NOT NULL DEFAULT 'chat'
        CHECK (budget_pool IN ('chat', 'proactive', 'self_improvement', 'reviewer', 'consolidation')),
    scope_key TEXT NOT NULL DEFAULT '',
    UNIQUE(invocation_id, attempt)
);

INSERT INTO usage_reservation_new (
    id, invocation_id, attempt, model_definition_id, window_day, window_month,
    reserved_cost_micros, state, expires_at, created_at, updated_at,
    agent_id, principal_id, principal_class, reserved_tokens, budget_pool, scope_key
)
SELECT
    id, invocation_id, attempt, model_definition_id, window_day, window_month,
    reserved_cost_micros, state, expires_at, created_at, updated_at,
    agent_id, principal_id, principal_class, reserved_tokens, budget_pool, scope_key
FROM usage_reservation;

DROP TABLE usage_reservation;
ALTER TABLE usage_reservation_new RENAME TO usage_reservation;

CREATE INDEX usage_window_idx
    ON usage_reservation(window_day, window_month, state);
CREATE INDEX usage_reservation_agent_window_idx
    ON usage_reservation(agent_id, window_month, window_day);
CREATE INDEX usage_reservation_principal_idx
    ON usage_reservation(principal_id, window_day);
CREATE INDEX usage_reservation_pool_window_idx
    ON usage_reservation(budget_pool, window_day, window_month, state);
CREATE INDEX usage_reservation_scope_state_idx
    ON usage_reservation(scope_key, state);

CREATE TABLE usage_pool_cap_new (
    pool TEXT PRIMARY KEY CHECK (pool IN ('proactive', 'self_improvement', 'reviewer', 'consolidation')),
    daily_cap_micros INTEGER NOT NULL CHECK (daily_cap_micros >= 0),
    monthly_cap_micros INTEGER NOT NULL CHECK (monthly_cap_micros >= 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

INSERT INTO usage_pool_cap_new (pool, daily_cap_micros, monthly_cap_micros, updated_at)
SELECT pool, daily_cap_micros, monthly_cap_micros, updated_at
FROM usage_pool_cap;

DROP TABLE usage_pool_cap;
ALTER TABLE usage_pool_cap_new RENAME TO usage_pool_cap;
`

const telephonyPoolSchemaStepVersion = 113

const telephonyPoolSchemaStep113SQL = `
CREATE TABLE usage_reservation_new (
    id TEXT PRIMARY KEY,
    invocation_id TEXT NOT NULL,
    attempt INTEGER NOT NULL,
    model_definition_id TEXT NOT NULL,
    window_day TEXT NOT NULL,
    window_month TEXT NOT NULL,
    reserved_cost_micros INTEGER NOT NULL CHECK (reserved_cost_micros >= 0),
    state TEXT NOT NULL CHECK (state IN ('active','settled','expired','reconciled')),
    expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    agent_id TEXT,
    principal_id TEXT,
    principal_class TEXT,
    reserved_tokens INTEGER NOT NULL DEFAULT 0 CHECK (reserved_tokens >= 0),
    budget_pool TEXT NOT NULL DEFAULT 'chat'
        CHECK (budget_pool IN ('chat', 'proactive', 'self_improvement', 'reviewer', 'consolidation', 'telephony')),
    scope_key TEXT NOT NULL DEFAULT '',
    UNIQUE(invocation_id, attempt)
);

INSERT INTO usage_reservation_new (
    id, invocation_id, attempt, model_definition_id, window_day, window_month,
    reserved_cost_micros, state, expires_at, created_at, updated_at,
    agent_id, principal_id, principal_class, reserved_tokens, budget_pool, scope_key
)
SELECT
    id, invocation_id, attempt, model_definition_id, window_day, window_month,
    reserved_cost_micros, state, expires_at, created_at, updated_at,
    agent_id, principal_id, principal_class, reserved_tokens, budget_pool, scope_key
FROM usage_reservation;

DROP TABLE usage_reservation;
ALTER TABLE usage_reservation_new RENAME TO usage_reservation;

CREATE INDEX usage_window_idx
    ON usage_reservation(window_day, window_month, state);
CREATE INDEX usage_reservation_agent_window_idx
    ON usage_reservation(agent_id, window_month, window_day);
CREATE INDEX usage_reservation_principal_idx
    ON usage_reservation(principal_id, window_day);
CREATE INDEX usage_reservation_pool_window_idx
    ON usage_reservation(budget_pool, window_day, window_month, state);
CREATE INDEX usage_reservation_scope_state_idx
    ON usage_reservation(scope_key, state);

CREATE TABLE usage_pool_cap_new (
    pool TEXT PRIMARY KEY CHECK (pool IN ('proactive', 'self_improvement', 'reviewer', 'consolidation', 'telephony')),
    daily_cap_micros INTEGER NOT NULL CHECK (daily_cap_micros >= 0),
    monthly_cap_micros INTEGER NOT NULL CHECK (monthly_cap_micros >= 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

INSERT INTO usage_pool_cap_new (pool, daily_cap_micros, monthly_cap_micros, updated_at)
SELECT pool, daily_cap_micros, monthly_cap_micros, updated_at
FROM usage_pool_cap;

DROP TABLE usage_pool_cap;
ALTER TABLE usage_pool_cap_new RENAME TO usage_pool_cap;
`

const imageGenPoolSchemaStepVersion = 117

const imageGenPoolSchemaStep117SQL = `
CREATE TABLE usage_reservation_new (
    id TEXT PRIMARY KEY,
    invocation_id TEXT NOT NULL,
    attempt INTEGER NOT NULL,
    model_definition_id TEXT NOT NULL,
    window_day TEXT NOT NULL,
    window_month TEXT NOT NULL,
    reserved_cost_micros INTEGER NOT NULL CHECK (reserved_cost_micros >= 0),
    state TEXT NOT NULL CHECK (state IN ('active','settled','expired','reconciled')),
    expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    agent_id TEXT,
    principal_id TEXT,
    principal_class TEXT,
    reserved_tokens INTEGER NOT NULL DEFAULT 0 CHECK (reserved_tokens >= 0),
    budget_pool TEXT NOT NULL DEFAULT 'chat'
        CHECK (budget_pool IN ('chat', 'proactive', 'self_improvement', 'reviewer', 'consolidation', 'telephony', 'image_gen')),
    scope_key TEXT NOT NULL DEFAULT '',
    reserved_images INTEGER NOT NULL DEFAULT 0 CHECK (reserved_images >= 0),
    UNIQUE(invocation_id, attempt)
);

INSERT INTO usage_reservation_new (
    id, invocation_id, attempt, model_definition_id, window_day, window_month,
    reserved_cost_micros, state, expires_at, created_at, updated_at,
    agent_id, principal_id, principal_class, reserved_tokens, budget_pool, scope_key, reserved_images
)
SELECT
    id, invocation_id, attempt, model_definition_id, window_day, window_month,
    reserved_cost_micros, state, expires_at, created_at, updated_at,
    agent_id, principal_id, principal_class, reserved_tokens, budget_pool, scope_key, 0
FROM usage_reservation;

DROP TABLE usage_reservation;
ALTER TABLE usage_reservation_new RENAME TO usage_reservation;

CREATE INDEX usage_window_idx
    ON usage_reservation(window_day, window_month, state);
CREATE INDEX usage_reservation_agent_window_idx
    ON usage_reservation(agent_id, window_month, window_day);
CREATE INDEX usage_reservation_principal_idx
    ON usage_reservation(principal_id, window_day);
CREATE INDEX usage_reservation_pool_window_idx
    ON usage_reservation(budget_pool, window_day, window_month, state);
CREATE INDEX usage_reservation_scope_state_idx
    ON usage_reservation(scope_key, state);

CREATE TABLE usage_pool_cap_new (
    pool TEXT PRIMARY KEY CHECK (pool IN ('proactive', 'self_improvement', 'reviewer', 'consolidation', 'telephony', 'image_gen')),
    daily_cap_micros INTEGER NOT NULL CHECK (daily_cap_micros >= 0),
    monthly_cap_micros INTEGER NOT NULL CHECK (monthly_cap_micros >= 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

INSERT INTO usage_pool_cap_new (pool, daily_cap_micros, monthly_cap_micros, updated_at)
SELECT pool, daily_cap_micros, monthly_cap_micros, updated_at
FROM usage_pool_cap;

DROP TABLE usage_pool_cap;
ALTER TABLE usage_pool_cap_new RENAME TO usage_pool_cap;
`

const groupCapSchemaStepVersion = 144

const groupCapSchemaStep144SQL = `
ALTER TABLE usage_reservation ADD COLUMN group_key TEXT NOT NULL DEFAULT '';
CREATE INDEX usage_reservation_group_state_idx ON usage_reservation(group_key, state);
CREATE TABLE usage_group_cap (
    group_key TEXT PRIMARY KEY CHECK (length(trim(group_key)) > 0),
    cap_micros INTEGER NOT NULL CHECK (cap_micros > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);
`

const talkPoolAndSessionSchemaStepVersion = 164

const talkPoolAndSessionSchemaStep164SQL = `
CREATE TABLE usage_reservation_new (
    id TEXT PRIMARY KEY,
    invocation_id TEXT NOT NULL,
    attempt INTEGER NOT NULL,
    model_definition_id TEXT NOT NULL,
    window_day TEXT NOT NULL,
    window_month TEXT NOT NULL,
    reserved_cost_micros INTEGER NOT NULL CHECK (reserved_cost_micros >= 0),
    state TEXT NOT NULL CHECK (state IN ('active','settled','expired','reconciled')),
    expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    agent_id TEXT,
    principal_id TEXT,
    principal_class TEXT,
    reserved_tokens INTEGER NOT NULL DEFAULT 0 CHECK (reserved_tokens >= 0),
    budget_pool TEXT NOT NULL DEFAULT 'chat'
        CHECK (budget_pool IN ('chat', 'proactive', 'self_improvement', 'reviewer', 'consolidation', 'telephony', 'image_gen', 'talk')),
    scope_key TEXT NOT NULL DEFAULT '',
    reserved_images INTEGER NOT NULL DEFAULT 0 CHECK (reserved_images >= 0),
    group_key TEXT NOT NULL DEFAULT '',
    session_id TEXT NOT NULL DEFAULT '',
    UNIQUE(invocation_id, attempt)
);

INSERT INTO usage_reservation_new (
    id, invocation_id, attempt, model_definition_id, window_day, window_month,
    reserved_cost_micros, state, expires_at, created_at, updated_at,
    agent_id, principal_id, principal_class, reserved_tokens, budget_pool,
    scope_key, reserved_images, group_key, session_id
)
SELECT
    id, invocation_id, attempt, model_definition_id, window_day, window_month,
    reserved_cost_micros, state, expires_at, created_at, updated_at,
    agent_id, principal_id, principal_class, reserved_tokens, budget_pool,
    scope_key, reserved_images, group_key, ''
FROM usage_reservation;

DROP TABLE usage_reservation;
ALTER TABLE usage_reservation_new RENAME TO usage_reservation;

CREATE INDEX usage_window_idx
    ON usage_reservation(window_day, window_month, state);
CREATE INDEX usage_reservation_agent_window_idx
    ON usage_reservation(agent_id, window_month, window_day);
CREATE INDEX usage_reservation_principal_idx
    ON usage_reservation(principal_id, window_day);
CREATE INDEX usage_reservation_pool_window_idx
    ON usage_reservation(budget_pool, window_day, window_month, state);
CREATE INDEX usage_reservation_scope_state_idx
    ON usage_reservation(scope_key, state);
CREATE INDEX usage_reservation_group_state_idx
    ON usage_reservation(group_key, state);
CREATE INDEX usage_reservation_month_pool_state_idx
    ON usage_reservation(window_month, budget_pool, state);
CREATE INDEX usage_reservation_session_month_idx
    ON usage_reservation(session_id, window_month)
    WHERE session_id <> '';

CREATE TABLE usage_pool_cap_new (
    pool TEXT PRIMARY KEY CHECK (pool IN ('proactive', 'self_improvement', 'reviewer', 'consolidation', 'telephony', 'image_gen', 'talk')),
    daily_cap_micros INTEGER NOT NULL CHECK (daily_cap_micros >= 0),
    monthly_cap_micros INTEGER NOT NULL CHECK (monthly_cap_micros >= 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

INSERT INTO usage_pool_cap_new (pool, daily_cap_micros, monthly_cap_micros, updated_at)
SELECT pool, daily_cap_micros, monthly_cap_micros, updated_at
FROM usage_pool_cap;

DROP TABLE usage_pool_cap;
ALTER TABLE usage_pool_cap_new RENAME TO usage_pool_cap;
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "usage",
		SQL:  schemaSQL,
		Steps: []sqlite.Step{
			{Version: poolSchemaStepVersion, SQL: poolSchemaStep58SQL},
			{Version: scopeSchemaStepVersion, SQL: scopeSchemaStep61SQL},
			{Version: selfImprovementPoolSchemaStepVersion, SQL: selfImprovementPoolSchemaStep72SQL, DisableForeignKeys: true},
			{Version: reviewerPoolSchemaStepVersion, SQL: reviewerPoolSchemaStep89SQL, DisableForeignKeys: true},
			{Version: consolidationPoolSchemaStepVersion, SQL: consolidationPoolSchemaStep105SQL, DisableForeignKeys: true},
			{Version: telephonyPoolSchemaStepVersion, SQL: telephonyPoolSchemaStep113SQL, DisableForeignKeys: true},
			{Version: imageGenPoolSchemaStepVersion, SQL: imageGenPoolSchemaStep117SQL, DisableForeignKeys: true},
			{Version: groupCapSchemaStepVersion, SQL: groupCapSchemaStep144SQL},
			{Version: talkPoolAndSessionSchemaStepVersion, SQL: talkPoolAndSessionSchemaStep164SQL, DisableForeignKeys: true},
		},
	}
}
