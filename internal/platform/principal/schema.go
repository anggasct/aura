package principal

import (
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const schemaSQL = `
CREATE TABLE principal_grant (
    principal_id TEXT NOT NULL,
    account TEXT NOT NULL,
    class TEXT NOT NULL CHECK (class IN ('trusted')),
    granted_at TEXT NOT NULL,
    granted_by TEXT NOT NULL,
    revoked_at TEXT,
    PRIMARY KEY (principal_id, account)
);

CREATE TABLE pairing_request (
    code_sha256 TEXT PRIMARY KEY,
    principal_id TEXT NOT NULL,
    account TEXT NOT NULL,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    failed_attempts INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE standing_grant (
    id TEXT PRIMARY KEY,
    principal_id TEXT NOT NULL,
    agent_id TEXT NOT NULL,
    tool_name TEXT NOT NULL,
    granted_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    granted_by TEXT NOT NULL,
    revoked_at TEXT
);

CREATE TABLE api_key (
    id TEXT PRIMARY KEY CHECK (length(id) = 12),
    key_sha256 TEXT NOT NULL UNIQUE CHECK (length(key_sha256) = 64),
    persona_id TEXT NOT NULL,
    class TEXT NOT NULL CHECK (class IN ('owner','trusted','public')),
    label TEXT NOT NULL,
    created_at TEXT NOT NULL,
    revoked_at TEXT
);

CREATE INDEX pairing_request_account_idx ON pairing_request(account, expires_at);

CREATE INDEX standing_grant_lookup_idx ON standing_grant(principal_id, agent_id, tool_name, expires_at);
`

const apiKeyScopesStepVersion = 86

const schemaStep86SQL = `
ALTER TABLE api_key ADD COLUMN scopes_json TEXT NOT NULL DEFAULT '[]'
    CHECK (json_valid(scopes_json));
ALTER TABLE api_key ADD COLUMN max_requests_per_minute INTEGER NOT NULL DEFAULT 0
    CHECK (max_requests_per_minute >= 0);
ALTER TABLE api_key ADD COLUMN daily_budget_micros INTEGER NOT NULL DEFAULT 0
    CHECK (daily_budget_micros >= 0);
`

const apiKeyExpiresStepVersion = 167

const schemaStep167SQL = `
ALTER TABLE api_key ADD COLUMN expires_at TEXT NOT NULL DEFAULT '';
`

const pairingDetailsStepVersion = 168

const schemaStep168SQL = `
ALTER TABLE pairing_request ADD COLUMN id TEXT NOT NULL DEFAULT '';
ALTER TABLE pairing_request ADD COLUMN bot_id TEXT NOT NULL DEFAULT '';
ALTER TABLE pairing_request ADD COLUMN display_name TEXT NOT NULL DEFAULT ''
    CHECK (length(display_name) <= 64);
ALTER TABLE pairing_request ADD COLUMN username TEXT NOT NULL DEFAULT ''
    CHECK (length(username) <= 64);
ALTER TABLE pairing_request ADD COLUMN first_message TEXT NOT NULL DEFAULT ''
    CHECK (length(first_message) <= 1200);
ALTER TABLE pairing_request ADD COLUMN reply_context_json TEXT NOT NULL DEFAULT ''
    CHECK (length(reply_context_json) <= 4096);
UPDATE pairing_request SET id = 'pr_' || lower(hex(randomblob(12))) WHERE id = '';
CREATE UNIQUE INDEX pairing_request_id_idx ON pairing_request(id) WHERE id != '';
CREATE INDEX pairing_request_bot_idx ON pairing_request(bot_id, expires_at);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "principal",
		SQL:  schemaSQL,
		Steps: []sqlite.Step{
			{Version: apiKeyScopesStepVersion, SQL: schemaStep86SQL},
			{Version: apiKeyExpiresStepVersion, SQL: schemaStep167SQL},
			{Version: pairingDetailsStepVersion, SQL: schemaStep168SQL},
		},
	}
}
