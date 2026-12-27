package bots

import "github.com/anggasct/aura/internal/platform/sqlite"

const botsSchemaStepVersion = 169

const botsSchemaStep169SQL = `
CREATE TABLE bot_person (
    bot_id TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    account TEXT NOT NULL DEFAULT '',
    display_name TEXT NOT NULL DEFAULT '' CHECK (length(display_name) <= 64),
    username TEXT NOT NULL DEFAULT '' CHECK (length(username) <= 64),
    first_seen_at TEXT NOT NULL,
    last_seen_at TEXT NOT NULL,
    assistant_notified INTEGER NOT NULL DEFAULT 0 CHECK (assistant_notified IN (0, 1)),
    PRIMARY KEY (bot_id, principal_id)
);

CREATE INDEX bot_person_principal_idx ON bot_person(principal_id);
CREATE INDEX bot_person_bot_last_seen_idx ON bot_person(bot_id, last_seen_at DESC);

CREATE TABLE bot_block (
    scope TEXT NOT NULL,
    principal_hmac TEXT NOT NULL CHECK (length(principal_hmac) = 64),
    blocked_at TEXT NOT NULL,
    blocked_by TEXT NOT NULL DEFAULT 'owner',
    PRIMARY KEY (scope, principal_hmac)
);

CREATE INDEX bot_block_hmac_idx ON bot_block(principal_hmac);

CREATE TABLE bot_day (
    bot_id TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    day TEXT NOT NULL,
    messages INTEGER NOT NULL DEFAULT 0 CHECK (messages >= 0),
    extra_allowed INTEGER NOT NULL DEFAULT 0 CHECK (extra_allowed >= 0),
    extra_spend_micros INTEGER NOT NULL DEFAULT 0 CHECK (extra_spend_micros >= 0),
    limit_text_sent INTEGER NOT NULL DEFAULT 0 CHECK (limit_text_sent IN (0, 1)),
    spend_text_sent INTEGER NOT NULL DEFAULT 0 CHECK (spend_text_sent IN (0, 1)),
    away_text_sent INTEGER NOT NULL DEFAULT 0 CHECK (away_text_sent IN (0, 1)),
    silent_until TEXT,
    PRIMARY KEY (bot_id, principal_id, day)
);

CREATE INDEX bot_day_principal_idx ON bot_day(principal_id);
CREATE INDEX bot_day_bot_day_idx ON bot_day(bot_id, day);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "bots",
		Steps: []sqlite.Step{
			{Version: botsSchemaStepVersion, SQL: botsSchemaStep169SQL},
		},
	}
}
