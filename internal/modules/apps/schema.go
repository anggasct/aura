package apps

import "github.com/anggasct/aura/internal/platform/sqlite"

const appsSchemaStepVersion = 149

const appsSchemaStep149SQL = `
CREATE TABLE app_state (
    app_id                  TEXT PRIMARY KEY,
    state                   TEXT NOT NULL CHECK (state IN ('connected', 'sign_in', 'changed', 'stopped', 'missing', 'unavailable')),
    reason_code             TEXT NOT NULL DEFAULT '',
    account_subject         TEXT NOT NULL DEFAULT '',
    account_label           TEXT NOT NULL DEFAULT '',
    auth_created_at         TEXT,
    seven_day_expiry_count  INTEGER NOT NULL DEFAULT 0 CHECK (seven_day_expiry_count >= 0),
    owner_revoked_at        TEXT,
    granted_scopes_json     TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(granted_scopes_json)),
    consecutive_failures    INTEGER NOT NULL DEFAULT 0 CHECK (consecutive_failures >= 0),
    next_retry_at           TEXT,
    last_error_text         TEXT NOT NULL DEFAULT '' CHECK (length(last_error_text) <= 512),
    last_error_at           TEXT,
    since                   TEXT NOT NULL,
    updated_at              TEXT NOT NULL
);

CREATE TABLE app_config (
    app_id             TEXT PRIMARY KEY,
    base_url           TEXT NOT NULL DEFAULT '',
    pinned_egress_host TEXT NOT NULL DEFAULT '',
    provider_preset    TEXT NOT NULL DEFAULT '',
    updated_at         TEXT NOT NULL
);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "apps",
		Steps: []sqlite.Step{
			{Version: appsSchemaStepVersion, SQL: appsSchemaStep149SQL},
		},
	}
}
