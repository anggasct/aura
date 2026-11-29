package mcp

import (
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const trustStepVersion = 40

const trustStepSQL = `
CREATE TABLE mcp_trust (
    server_name TEXT PRIMARY KEY,
    config_digest TEXT NOT NULL DEFAULT '',
    config_decision TEXT NOT NULL DEFAULT '' CHECK (config_decision IN ('','approved','pending','denied')),
    digest TEXT NOT NULL DEFAULT '',
    decision TEXT NOT NULL DEFAULT '' CHECK (decision IN ('','approved','pending','denied')),
    capabilities_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(capabilities_json)),
    tools_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(tools_json)),
    reviewed_at TEXT,
    updated_at TEXT NOT NULL
);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name:  "mcp",
		Steps: []sqlite.Step{{Version: trustStepVersion, SQL: trustStepSQL}},
	}
}
