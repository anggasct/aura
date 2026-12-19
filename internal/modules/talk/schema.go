package talk

import "github.com/anggasct/aura/internal/platform/sqlite"

const (
	talkSchemaStepVersion         = 84
	talkRealtimeSchemaStepVersion = 85
)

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

const schemaStep85SQL = `
ALTER TABLE talk_preference ADD COLUMN vision_enabled INTEGER NOT NULL DEFAULT 0
    CHECK (vision_enabled IN (0, 1));
ALTER TABLE talk_preference ADD COLUMN realtime_adapter TEXT NOT NULL DEFAULT ''
    CHECK (realtime_adapter IN ('', 'cascade', 'openai_realtime', 'gemini_live', 'generic_omni_ws'));
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "talk",
		Steps: []sqlite.Step{
			{Version: talkSchemaStepVersion, SQL: schemaStep84SQL},
			{Version: talkRealtimeSchemaStepVersion, SQL: schemaStep85SQL},
		},
	}
}
