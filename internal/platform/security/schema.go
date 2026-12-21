package security

import "github.com/anggasct/aura/internal/platform/sqlite"

const (
	schemaStepVersion    = 57
	schemaStep129Version = 129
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
		},
	}
}
