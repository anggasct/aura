package desktop

import "github.com/anggasct/aura/internal/platform/sqlite"

const (
	desktopSchemaStepVersion    = 122
	desktopSchemaStep134Version = 134
	desktopSchemaStep135Version = 135
	desktopSchemaStep136Version = 136
)

const schemaStep122SQL = `
CREATE TABLE desktop_node_policy (
    device_id               TEXT PRIMARY KEY REFERENCES app_device(id) ON DELETE CASCADE,
    owner_id                TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    owner_enabled           INTEGER NOT NULL DEFAULT 0 CHECK (owner_enabled IN (0, 1)),
    allowed_apps_json       TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(allowed_apps_json)),
    manifest_sha256         TEXT NOT NULL DEFAULT '' CHECK (manifest_sha256 = '' OR length(manifest_sha256) = 64),
    require_screen_unlocked INTEGER NOT NULL DEFAULT 1 CHECK (require_screen_unlocked IN (0, 1)),
    panic_hotkey            TEXT NOT NULL DEFAULT 'Ctrl+Alt+Esc' CHECK (length(trim(panic_hotkey)) > 0),
    approved_at             TEXT NOT NULL DEFAULT '',
    approved_by             TEXT NOT NULL DEFAULT '',
    approval_token_id       TEXT NOT NULL DEFAULT '',
    revoked_at              TEXT NOT NULL DEFAULT '',
    updated_at              TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE INDEX desktop_node_policy_owner_enabled_idx
    ON desktop_node_policy(owner_id, owner_enabled);

CREATE TABLE desktop_session (
    id                      TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    owner_id                TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    conversation_session_id TEXT NOT NULL CHECK (length(trim(conversation_session_id)) > 0),
    target_kind             TEXT NOT NULL CHECK (target_kind IN ('virtual', 'node')),
    device_id               TEXT NOT NULL DEFAULT '',
    state                   TEXT NOT NULL CHECK (state IN (
        'starting', 'active', 'paused_owner', 'paused_doom_loop',
        'paused_unexpected_dialog', 'aborted_panic', 'completed', 'failed'
    )),
    step_count              INTEGER NOT NULL DEFAULT 0 CHECK (step_count >= 0),
    max_steps               INTEGER NOT NULL CHECK (max_steps BETWEEN 5 AND 300),
    abort_reason            TEXT NOT NULL DEFAULT '',
    started_at              TEXT NOT NULL CHECK (length(trim(started_at)) > 0),
    ended_at                TEXT NOT NULL DEFAULT '',
    updated_at              TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE INDEX desktop_session_owner_state_idx
    ON desktop_session(owner_id, state, started_at DESC);

CREATE TABLE desktop_action_audit (
    id                         TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    session_id                 TEXT NOT NULL REFERENCES desktop_session(id) ON DELETE CASCADE,
    step_seq                   INTEGER NOT NULL CHECK (step_seq >= 1),
    effect_intent_id           TEXT NOT NULL DEFAULT '',
    operation_id               TEXT NOT NULL CHECK (length(trim(operation_id)) > 0),
    action_kind                TEXT NOT NULL CHECK (length(trim(action_kind)) > 0),
    target_app_id              TEXT NOT NULL DEFAULT '',
    target_summary_redacted    TEXT NOT NULL DEFAULT '',
    commit_class               TEXT NOT NULL CHECK (commit_class IN ('read', 'navigate', 'type', 'secret_inject', 'commit')),
    approval_token_id          TEXT NOT NULL DEFAULT '',
    pre_screenshot_artifact_id TEXT NOT NULL DEFAULT '',
    post_screenshot_artifact_id TEXT NOT NULL DEFAULT '',
    pre_screen_hash            TEXT NOT NULL DEFAULT '',
    post_screen_hash           TEXT NOT NULL DEFAULT '',
    outcome                    TEXT NOT NULL CHECK (outcome IN ('succeeded', 'denied', 'paused', 'aborted', 'failed', 'unknown')),
    error_code                 TEXT NOT NULL DEFAULT '',
    duration_ms                INTEGER NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
    created_at                 TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    UNIQUE (session_id, step_seq)
);

CREATE INDEX desktop_action_audit_session_idx
    ON desktop_action_audit(session_id, step_seq);

CREATE TRIGGER desktop_action_audit_no_update
BEFORE UPDATE ON desktop_action_audit
BEGIN
    SELECT RAISE(ABORT, 'desktop_action_audit rows are immutable');
END;
`

const schemaStep134SQL = `
ALTER TABLE desktop_session
    ADD COLUMN mode TEXT NOT NULL DEFAULT 'background'
    CHECK (mode IN ('guide', 'copilot', 'background'));

ALTER TABLE desktop_session
    ADD COLUMN talk_session_id TEXT NOT NULL DEFAULT '';
`

const schemaStep135SQL = `
ALTER TABLE desktop_node_policy
    ADD COLUMN sensitive_apps_json TEXT NOT NULL DEFAULT '[]'
    CHECK (json_valid(sensitive_apps_json));

ALTER TABLE desktop_node_policy
    ADD COLUMN builtin_denylist_enabled INTEGER NOT NULL DEFAULT 1
    CHECK (builtin_denylist_enabled IN (0, 1));
`

const schemaStep136SQL = `
ALTER TABLE desktop_session
    ADD COLUMN compiled_skill_id TEXT NOT NULL DEFAULT '';

ALTER TABLE desktop_action_audit
    ADD COLUMN step_locator_json TEXT NOT NULL DEFAULT '{}'
    CHECK (json_valid(step_locator_json));
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "desktop",
		Steps: []sqlite.Step{
			{Version: desktopSchemaStepVersion, SQL: schemaStep122SQL},
			{Version: desktopSchemaStep134Version, SQL: schemaStep134SQL},
			{Version: desktopSchemaStep135Version, SQL: schemaStep135SQL},
			{Version: desktopSchemaStep136Version, SQL: schemaStep136SQL},
		},
	}
}
