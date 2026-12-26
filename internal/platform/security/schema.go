package security

import "github.com/anggasct/aura/internal/platform/sqlite"

const (
	schemaStepVersion    = 57
	schemaStep129Version = 129
	schemaStep149Version = 149
	schemaStep153Version = 153
)

const schemaStep57SQL = `
CREATE TABLE security_mode_override (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	approval_mode TEXT CHECK (approval_mode IS NULL OR approval_mode IN ('strict', 'auto_safe', 'bypass')),
	sandbox_mode TEXT CHECK (sandbox_mode IS NULL OR sandbox_mode IN ('enforce', 'none')),
	updated_at TEXT NOT NULL,
	updated_by TEXT NOT NULL,
	CHECK (length(trim(updated_at)) > 0),
	CHECK (length(trim(updated_by)) > 0)
);
`

const schemaStep129SQL = `
ALTER TABLE security_mode_override ADD COLUMN sandbox_expires_at TEXT
	CHECK (sandbox_expires_at IS NULL OR length(trim(sandbox_expires_at)) > 0);
`

const schemaStep149SQL = `
ALTER TABLE security_mode_override ADD COLUMN approval_expires_at TEXT
	CHECK (approval_expires_at IS NULL OR length(trim(approval_expires_at)) > 0);
UPDATE security_mode_override
SET approval_expires_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now', '+24 hours')
WHERE approval_mode = 'bypass' AND approval_expires_at IS NULL;
`

const schemaStep153SQL = `
CREATE TABLE security_exception (
	id TEXT PRIMARY KEY,
	owner_id TEXT NOT NULL,
	action TEXT NOT NULL CHECK (action IN ('messaging','deletion','commands','external_files','home_devices','app_tool')),
	app_id TEXT NOT NULL DEFAULT '' CHECK ((action = 'app_tool') = (app_id != '')),
	effect TEXT NOT NULL CHECK (effect IN ('always_ask','never')),
	created_at TEXT NOT NULL,
	created_on TEXT NOT NULL,
	UNIQUE (owner_id, action, app_id)
);
CREATE INDEX security_exception_owner_idx ON security_exception(owner_id);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "security",
		Steps: []sqlite.Step{
			{
				Version: schemaStepVersion,
				SQL:     schemaStep57SQL,
			},
			{
				Version: schemaStep129Version,
				SQL:     schemaStep129SQL,
			},
			{
				Version: schemaStep149Version,
				SQL:     schemaStep149SQL,
			},
			{
				Version: schemaStep153Version,
				SQL:     schemaStep153SQL,
			},
		},
	}
}
