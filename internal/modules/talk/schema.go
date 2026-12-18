package talk

import "github.com/anggasct/aura/internal/platform/sqlite"

const talkSchemaStepVersion = 84

const schemaStep84SQL = `
CREATE TABLE talk_preference (
    owner_id TEXT PRIMARY KEY,
    mode TEXT NOT NULL DEFAULT 'auto',
    tts_mode TEXT NOT NULL DEFAULT 'auto',
    voice TEXT NOT NULL DEFAULT '',
    speed REAL NOT NULL DEFAULT 1.0,
    language TEXT NOT NULL DEFAULT 'auto',
    wake_word_enabled INTEGER NOT NULL DEFAULT 0,
    wake_phrase TEXT NOT NULL DEFAULT 'Hey Aura',
    barge_in_enabled INTEGER NOT NULL DEFAULT 1,
    updated_at TEXT NOT NULL
);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "talk",
		Steps: []sqlite.Step{
			{Version: talkSchemaStepVersion, SQL: schemaStep84SQL},
		},
	}
}
