package inbox

import "github.com/anggasct/aura/internal/platform/sqlite"

const inboxSchemaStepVersion = 163

const inboxSchemaStep163SQL = `
CREATE TABLE inbox_update (
  id         TEXT PRIMARY KEY,
  owner_id   TEXT NOT NULL,
  dedupe_key TEXT NOT NULL,
  kind       TEXT NOT NULL,
  producer   TEXT NOT NULL DEFAULT '',
  title      TEXT NOT NULL,
  text       TEXT NOT NULL DEFAULT '',
  ref        TEXT NOT NULL DEFAULT '',
  session_id TEXT REFERENCES session(id) ON DELETE SET NULL,
  outside    INTEGER NOT NULL DEFAULT 0 CHECK (outside IN (0, 1)),
  private    INTEGER NOT NULL DEFAULT 0 CHECK (private IN (0, 1)),
  created_at TEXT NOT NULL,
  seen_at    TEXT,
  UNIQUE (owner_id, dedupe_key)
);

CREATE INDEX idx_inbox_update_owner_created
  ON inbox_update (owner_id, created_at DESC, id DESC);

CREATE INDEX idx_inbox_update_owner_unseen
  ON inbox_update (owner_id, created_at)
  WHERE seen_at IS NULL;
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "inbox",
		Steps: []sqlite.Step{
			{Version: inboxSchemaStepVersion, SQL: inboxSchemaStep163SQL},
		},
	}
}
