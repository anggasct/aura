package halt

import "github.com/anggasct/aura/internal/platform/sqlite"

const schemaStep153Version = 153

const schemaStep153SQL = `
CREATE TABLE owner_halt (
    owner_id    TEXT PRIMARY KEY,
    halted_at   TEXT NOT NULL,
    halted_on   TEXT NOT NULL,
    reason      TEXT NOT NULL DEFAULT '',
    result_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(result_json)),
    resumed_at  TEXT
);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "halt",
		Steps: []sqlite.Step{
			{
				Version: schemaStep153Version,
				SQL:     schemaStep153SQL,
			},
		},
	}
}
