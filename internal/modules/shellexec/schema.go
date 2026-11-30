package shellexec

import "github.com/anggasct/aura/internal/platform/sqlite"

const schemaStepVersion = 44

const schemaStep44SQL = `
CREATE TABLE exec_allow_rule (
	id TEXT PRIMARY KEY,
	pattern TEXT NOT NULL,
	label TEXT NOT NULL,
	created_at TEXT NOT NULL,
	created_by TEXT NOT NULL,
	revoked_at TEXT,
	CHECK (length(trim(pattern)) > 0),
	CHECK (length(trim(label)) > 0),
	CHECK (length(trim(created_by)) > 0),
	CHECK (revoked_at IS NULL OR length(trim(revoked_at)) > 0)
);

CREATE UNIQUE INDEX exec_allow_rule_active_pattern_idx
	ON exec_allow_rule(pattern)
	WHERE revoked_at IS NULL;

CREATE INDEX exec_allow_rule_created_idx
	ON exec_allow_rule(created_at DESC);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "shellexec",
		Steps: []sqlite.Step{
			{
				Version: schemaStepVersion,
				SQL:     schemaStep44SQL,
			},
		},
	}
}
