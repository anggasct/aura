package skills

import (
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const schemaSQL = `
CREATE TABLE skill_package (
    id TEXT PRIMARY KEY,
    canonical_name TEXT NOT NULL,
    origin_json TEXT NOT NULL,
    content_digest TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('quarantined','active','disabled','rejected','conflict')),
    validation_json TEXT NOT NULL,
    requested_capabilities_json TEXT NOT NULL DEFAULT '[]',
    granted_capabilities_json TEXT NOT NULL DEFAULT '[]',
    reviewed_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE (canonical_name, origin_json, content_digest)
);

CREATE INDEX skill_state_name_idx ON skill_package(state, canonical_name, id);
`

const acceptedTaintStepVersion = 39

const acceptedTaintStepSQL = `
ALTER TABLE skill_package ADD COLUMN accepted_taint_source TEXT;
`

const activationStatsStepVersion = 73

const activationStatsStepSQL = `
ALTER TABLE skill_package
    ADD COLUMN activation_count INTEGER NOT NULL DEFAULT 0
    CHECK (activation_count >= 0);

ALTER TABLE skill_package
    ADD COLUMN last_activated_at TEXT;

ALTER TABLE skill_package
    ADD COLUMN retired_reason TEXT NOT NULL DEFAULT ''
    CHECK (length(retired_reason) <= 512);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "skills",
		SQL:  schemaSQL,
		Steps: []sqlite.Step{
			{Version: acceptedTaintStepVersion, SQL: acceptedTaintStepSQL},
			{Version: activationStatsStepVersion, SQL: activationStatsStepSQL},
		},
	}
}
