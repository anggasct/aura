package voice

import "github.com/anggasct/aura/internal/platform/sqlite"

const schemaStep68SQL = `
CREATE TABLE voice_preference (
    scope TEXT PRIMARY KEY CHECK (length(trim(scope)) > 0),
    reply_mode TEXT NOT NULL DEFAULT 'off' CHECK (reply_mode IN ('off', 'inbound_voice', 'always')),
    tts_voice TEXT NOT NULL DEFAULT '',
    stt_language TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "voice",
		Steps: []sqlite.Step{
			{Version: 68, SQL: schemaStep68SQL},
		},
	}
}
