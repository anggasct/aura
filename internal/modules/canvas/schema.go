package canvas

import "github.com/anggasct/aura/internal/platform/sqlite"

const canvasSchemaStepVersion = 83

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

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "canvas",
		Steps: []sqlite.Step{
			{Version: canvasSchemaStepVersion, SQL: schemaStep83SQL},
		},
	}
}
