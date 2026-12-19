package canvas

import "github.com/anggasct/aura/internal/platform/sqlite"

const (
	canvasSchemaStepVersion     = 83
	canvasA2UISchemaStepVersion = 110
)

const schemaStep83SQL = `
CREATE TABLE canvas_panel (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    session_id TEXT NOT NULL DEFAULT '',
    agent_id TEXT NOT NULL DEFAULT 'main',
    kind TEXT NOT NULL,
    title TEXT NOT NULL,
    subtitle TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    pinned INTEGER NOT NULL DEFAULT 0,
    version INTEGER NOT NULL DEFAULT 1,
    components_json TEXT NOT NULL CHECK (json_valid(components_json)),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    dismissed_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX idx_canvas_panel_owner_session_status
    ON canvas_panel(owner_id, session_id, status, pinned DESC, updated_at DESC);
`

const schemaStep110SQL = `
ALTER TABLE canvas_panel ADD COLUMN schema_version TEXT NOT NULL DEFAULT 'legacy'
    CHECK (schema_version IN ('legacy', 'a2ui.v1', 'mcp_app.v1'));
ALTER TABLE canvas_panel ADD COLUMN blueprint_json TEXT NOT NULL DEFAULT '{}'
    CHECK (json_valid(blueprint_json));
ALTER TABLE canvas_panel ADD COLUMN tainted INTEGER NOT NULL DEFAULT 0
    CHECK (tainted IN (0, 1));
ALTER TABLE canvas_panel ADD COLUMN mcp_server TEXT NOT NULL DEFAULT '';
ALTER TABLE canvas_panel ADD COLUMN resource_uri TEXT NOT NULL DEFAULT '';

CREATE TABLE canvas_interaction (
    id TEXT PRIMARY KEY,
    panel_id TEXT NOT NULL REFERENCES canvas_panel(id) ON DELETE CASCADE,
    owner_id TEXT NOT NULL,
    panel_version INTEGER NOT NULL CHECK (panel_version >= 1),
    action_id TEXT NOT NULL,
    idempotency_key TEXT NOT NULL DEFAULT '',
    request_digest TEXT NOT NULL DEFAULT '',
    payload_json TEXT NOT NULL CHECK (json_valid(payload_json)),
    result_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(result_json)),
    tainted INTEGER NOT NULL CHECK (tainted IN (0, 1)),
    taint_source TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE INDEX idx_canvas_interaction_panel_created
    ON canvas_interaction(panel_id, created_at DESC);

CREATE UNIQUE INDEX idx_canvas_interaction_owner_idempotency
    ON canvas_interaction(owner_id, idempotency_key)
    WHERE idempotency_key <> '';
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "canvas",
		Steps: []sqlite.Step{
			{Version: canvasSchemaStepVersion, SQL: schemaStep83SQL},
			{Version: canvasA2UISchemaStepVersion, SQL: schemaStep110SQL},
		},
	}
}
