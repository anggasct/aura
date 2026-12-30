package turnstore

import (
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const schemaSQL = `
CREATE TABLE session (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    metadata_json TEXT NOT NULL DEFAULT '{}',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    agent_id TEXT NOT NULL DEFAULT 'main'
);

CREATE TABLE runtime_event (
    id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
    sequence INTEGER NOT NULL CHECK (sequence > 0),
    turn_id TEXT NOT NULL,
    invocation_id TEXT NOT NULL,
    branch TEXT NOT NULL DEFAULT '',
    author TEXT NOT NULL,
    kind TEXT NOT NULL,
    schema_version INTEGER NOT NULL CHECK (schema_version > 0),
    payload_json TEXT NOT NULL,
    provider_usage_json TEXT,
    created_at TEXT NOT NULL,
    UNIQUE (session_id, sequence)
);

CREATE TABLE ingress_dedupe (
    source TEXT NOT NULL,
    external_id TEXT NOT NULL,
    accepted_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    turn_id TEXT NOT NULL,
    PRIMARY KEY (source, external_id)
);

CREATE TABLE conversation_session (
    conversation_key TEXT PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
    updated_at TEXT NOT NULL
);

CREATE INDEX runtime_event_turn_idx ON runtime_event(turn_id, session_id, sequence);

CREATE INDEX conversation_session_session_idx ON conversation_session(session_id);
`

const sessionKindIndexStepVersion = 31

const sessionKindIndexStepSQL = `
CREATE INDEX runtime_event_session_kind_idx ON runtime_event(session_id, kind, sequence);
`

const forkSchemaStepVersion = 45

const forkSchemaStepSQL = `
CREATE TABLE session_fork (
    id TEXT PRIMARY KEY,
    source_session_id TEXT NOT NULL REFERENCES session(id) ON DELETE RESTRICT,
    child_session_id TEXT NOT NULL UNIQUE REFERENCES session(id) ON DELETE CASCADE,
    source_sequence INTEGER NOT NULL CHECK (source_sequence > 0),
    source_event_digest TEXT NOT NULL,
    idempotency_key TEXT UNIQUE,
    created_at TEXT NOT NULL,
    CHECK (source_session_id <> child_session_id)
);

CREATE INDEX session_fork_source_idx
    ON session_fork(source_session_id, source_sequence, created_at, id);
`

const sessionOriginStepVersion = 69

const sessionOriginStepSQL = `
ALTER TABLE session ADD COLUMN origin TEXT NOT NULL DEFAULT '';
UPDATE session
SET origin = CASE
    WHEN id LIKE '%/discord:%' THEN 'discord'
    WHEN id LIKE '%/telegram:%' THEN 'telegram'
    WHEN id LIKE '%/http/%' THEN 'http'
    WHEN id LIKE '%/email:%' THEN 'email'
    WHEN id LIKE '%/terminal/%' THEN 'terminal'
    WHEN id LIKE '%/app/%' THEN 'app'
    ELSE COALESCE((
        SELECT json_extract(payload_json, '$.origin')
        FROM runtime_event
        WHERE runtime_event.session_id = session.id AND kind = 'turn.accepted'
        ORDER BY sequence ASC LIMIT 1
    ), '')
END
WHERE origin = '';
CREATE INDEX session_owner_origin_updated_idx ON session(owner_id, origin, updated_at DESC, id DESC);
`

const sessionDeliveryModeStepVersion = 77

const sessionDeliveryModeStepSQL = `
ALTER TABLE session
    ADD COLUMN delivery_mode TEXT NOT NULL DEFAULT ''
    CHECK (delivery_mode IN ('', 'queue', 'steer', 'interrupt'));
`

const turnMessageEventKindStepVersion = 81

const turnMessageEventKindStepSQL = `
UPDATE runtime_event SET kind = 'turn.message' WHERE kind = 'adk_event';
`

const sessionTitleStepVersion = 82

const sessionTitleStepSQL = `
ALTER TABLE session ADD COLUMN title TEXT NOT NULL DEFAULT '';
ALTER TABLE session ADD COLUMN title_locked INTEGER NOT NULL DEFAULT 0 CHECK (title_locked IN (0, 1));
`

const sessionProjectStepVersion = 127

const sessionProjectStepSQL = `
ALTER TABLE session ADD COLUMN project_id TEXT
    CHECK (project_id IS NULL OR (length(trim(project_id)) BETWEEN 1 AND 64));

CREATE INDEX session_owner_project_updated_idx
    ON session(owner_id, project_id, updated_at DESC, id DESC);
`

const sessionSecurityModesStepVersion = 130

const sessionSecurityModesStepSQL = `
ALTER TABLE session ADD COLUMN approval_mode TEXT
    CHECK (approval_mode IS NULL OR approval_mode IN ('strict', 'auto_safe', 'bypass'));

ALTER TABLE session ADD COLUMN sandbox_mode TEXT
    CHECK (sandbox_mode IS NULL OR sandbox_mode IN ('enforce', 'none'));

ALTER TABLE session ADD COLUMN sandbox_expires_at TEXT
    CHECK (sandbox_expires_at IS NULL OR length(trim(sandbox_expires_at)) > 0);
`

const sessionOwnerUpdatedIndexStepVersion = 133

const sessionOwnerUpdatedIndexStepSQL = `
CREATE INDEX IF NOT EXISTS idx_session_owner_updated_id
    ON session(owner_id, updated_at DESC, id DESC);
`

const sessionApprovalExpiryAndOptionsStepVersion = 152

const sessionApprovalExpiryAndOptionsStepSQL = `
ALTER TABLE session ADD COLUMN approval_expires_at TEXT
    CHECK (approval_expires_at IS NULL OR length(trim(approval_expires_at)) > 0);

ALTER TABLE session ADD COLUMN options_json TEXT NOT NULL DEFAULT '{}'
    CHECK (json_valid(options_json));

UPDATE session
SET approval_expires_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now', '+24 hours')
WHERE approval_mode = 'bypass' AND approval_expires_at IS NULL;
`

const sessionLearnStepVersion = 159

const sessionLearnStepSQL = `
ALTER TABLE session ADD COLUMN learn INTEGER NOT NULL DEFAULT 1 CHECK (learn IN (0, 1));

UPDATE session
SET learn = 0
WHERE json_extract(options_json, '$.learn') = 0;
`

const sessionPreviewStepVersion = 190

const sessionPreviewStepSQL = `
ALTER TABLE session ADD COLUMN preview TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_session_owner_created_id ON session(owner_id, created_at DESC, id DESC);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "turn",
		SQL:  schemaSQL,
		Steps: []sqlite.Step{
			{Version: sessionKindIndexStepVersion, SQL: sessionKindIndexStepSQL},
			{Version: forkSchemaStepVersion, SQL: forkSchemaStepSQL},
			{Version: sessionOriginStepVersion, SQL: sessionOriginStepSQL},
			{Version: sessionDeliveryModeStepVersion, SQL: sessionDeliveryModeStepSQL},
			{Version: turnMessageEventKindStepVersion, SQL: turnMessageEventKindStepSQL},
			{Version: sessionTitleStepVersion, SQL: sessionTitleStepSQL},
			{Version: sessionProjectStepVersion, SQL: sessionProjectStepSQL},
			{Version: sessionSecurityModesStepVersion, SQL: sessionSecurityModesStepSQL},
			{Version: sessionOwnerUpdatedIndexStepVersion, SQL: sessionOwnerUpdatedIndexStepSQL},
			{Version: sessionApprovalExpiryAndOptionsStepVersion, SQL: sessionApprovalExpiryAndOptionsStepSQL},
			{Version: sessionLearnStepVersion, SQL: sessionLearnStepSQL},
			{Version: sessionPreviewStepVersion, SQL: sessionPreviewStepSQL},
		},
	}
}
