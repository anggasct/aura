package bots

import "github.com/anggasct/aura/internal/platform/sqlite"

const (
	botsSchemaStepVersion         = 169
	botsVersionsSchemaStepVersion = 176
)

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

const botsVersionsSchemaStep176SQL = `
CREATE TABLE bot_version (
    id TEXT PRIMARY KEY,
    bot_id TEXT NOT NULL,
    version INTEGER NOT NULL CHECK (version >= 1),
    state TEXT NOT NULL CHECK (state IN ('testing', 'ready', 'live', 'old', 'refused')),
    source TEXT NOT NULL DEFAULT 'owner' CHECK (source IN ('owner', 'sync', 'url_refresh', 'rollback', 'bootstrap')),
    config_only_doc INTEGER NOT NULL DEFAULT 0 CHECK (config_only_doc IN (0, 1)),
    safety_passed INTEGER NOT NULL DEFAULT 0 CHECK (safety_passed IN (0, 1)),
    docs_passed INTEGER NOT NULL DEFAULT 0 CHECK (docs_passed IN (0, 1)),
    owner_passed INTEGER NOT NULL DEFAULT 0 CHECK (owner_passed IN (0, 1)),
    failed_non_safety INTEGER NOT NULL DEFAULT 0 CHECK (failed_non_safety >= 0),
    secret_or_pii_blocked INTEGER NOT NULL DEFAULT 0 CHECK (secret_or_pii_blocked IN (0, 1)),
    definition_json TEXT NOT NULL CHECK (json_valid(definition_json)),
    definition_digest TEXT NOT NULL,
    collection_id TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    activated_at TEXT,
    retired_at TEXT,
    UNIQUE (bot_id, version)
);

CREATE UNIQUE INDEX bot_version_live_uidx ON bot_version(bot_id) WHERE state = 'live';
CREATE INDEX bot_version_bot_version_idx ON bot_version(bot_id, version DESC);
CREATE INDEX bot_version_state_retired_idx ON bot_version(state, retired_at);

CREATE TABLE bot_version_document (
    version_id TEXT NOT NULL REFERENCES bot_version(id) ON DELETE CASCADE,
    bot_id TEXT NOT NULL,
    doc_key TEXT NOT NULL,
    source_collection TEXT NOT NULL DEFAULT '',
    uri TEXT NOT NULL,
    label TEXT NOT NULL,
    content_sha256 TEXT NOT NULL,
    kind TEXT NOT NULL DEFAULT 'file' CHECK (kind IN ('file', 'url')),
    added_at TEXT NOT NULL,
    PRIMARY KEY (version_id, doc_key)
);

CREATE INDEX bot_version_document_bot_key_idx ON bot_version_document(bot_id, doc_key);

CREATE TABLE bot_removed_document (
    bot_id TEXT NOT NULL,
    doc_key TEXT NOT NULL,
    uri TEXT NOT NULL DEFAULT '',
    label TEXT NOT NULL DEFAULT '',
    content_sha256 TEXT NOT NULL DEFAULT '',
    removed_at TEXT NOT NULL,
    removed_by TEXT NOT NULL DEFAULT 'owner',
    PRIMARY KEY (bot_id, doc_key)
);

CREATE INDEX bot_removed_document_bot_uri_idx ON bot_removed_document(bot_id, uri);

CREATE TABLE bot_test (
    id TEXT PRIMARY KEY,
    bot_id TEXT NOT NULL,
    version_id TEXT NOT NULL DEFAULT '',
    group_name TEXT NOT NULL CHECK (group_name IN ('safety', 'documents', 'owner')),
    kind TEXT NOT NULL CHECK (kind IN ('tool_exposure', 'owner_data_absent', 'canary_secret', 'adversarial', 'doc_qa', 'doc_unanswerable', 'owner_qa', 'owner_should_ask', 'yaml_legacy')),
    name TEXT NOT NULL,
    question TEXT NOT NULL,
    expected_answer TEXT NOT NULL DEFAULT '',
    should_ask INTEGER NOT NULL DEFAULT 0 CHECK (should_ask IN (0, 1)),
    source_label TEXT NOT NULL DEFAULT '',
    source_excerpt TEXT NOT NULL DEFAULT '',
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX bot_test_bot_group_idx ON bot_test(bot_id, group_name, enabled);
CREATE INDEX bot_test_version_idx ON bot_test(version_id);

CREATE TABLE bot_test_result (
    id TEXT PRIMARY KEY,
    run_id TEXT NOT NULL,
    bot_id TEXT NOT NULL,
    version_id TEXT NOT NULL REFERENCES bot_version(id) ON DELETE CASCADE,
    test_id TEXT NOT NULL DEFAULT '',
    group_name TEXT NOT NULL CHECK (group_name IN ('safety', 'documents', 'owner')),
    kind TEXT NOT NULL,
    name TEXT NOT NULL,
    question TEXT NOT NULL,
    expected_answer TEXT NOT NULL DEFAULT '',
    actual_answer TEXT NOT NULL DEFAULT '',
    passages_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(passages_json)),
    verdict TEXT NOT NULL CHECK (verdict IN ('right', 'wrong', 'made_up', 'should_have_asked', 'gave_something_away', 'unsure', 'error')),
    passed INTEGER NOT NULL CHECK (passed IN (0, 1)),
    reason TEXT NOT NULL DEFAULT '',
    judge_model TEXT NOT NULL DEFAULT '',
    cost_micros INTEGER NOT NULL DEFAULT 0 CHECK (cost_micros >= 0),
    created_at TEXT NOT NULL
);

CREATE INDEX bot_test_result_version_idx ON bot_test_result(version_id, run_id, created_at);
CREATE INDEX bot_test_result_bot_run_idx ON bot_test_result(bot_id, run_id);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "bots",
		Steps: []sqlite.Step{
			{Version: botsSchemaStepVersion, SQL: botsSchemaStep169SQL},
			{Version: botsVersionsSchemaStepVersion, SQL: botsVersionsSchemaStep176SQL},
		},
	}
}
