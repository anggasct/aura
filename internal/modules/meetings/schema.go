package meetings

import "github.com/anggasct/aura/internal/platform/sqlite"

const (
	schemaStepVersion   = 116
	schemaStepV2Version = 148
)

const schemaStep116SQL = `
CREATE TABLE meeting (
    id                      TEXT PRIMARY KEY,
    owner_id                TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    agent_id                TEXT NOT NULL DEFAULT 'main' CHECK (length(trim(agent_id)) > 0),
    title                   TEXT NOT NULL CHECK (length(trim(title)) > 0),
    status                  TEXT NOT NULL CHECK (status IN (
        'draft', 'capturing', 'synthesizing', 'completed',
        'stopped_objection', 'stopped_limit', 'failed'
    )),
    capture_mode            TEXT NOT NULL CHECK (capture_mode IN ('local_device', 'visible_bot')),
    device_id               TEXT NOT NULL DEFAULT '',
    bot_adapter_id          TEXT NOT NULL DEFAULT '',
    meeting_url_redacted    TEXT NOT NULL DEFAULT '',
    calendar_provider       TEXT NOT NULL DEFAULT '',
    calendar_event_ref      TEXT NOT NULL DEFAULT '',
    agenda                  TEXT NOT NULL DEFAULT '',
    attendees_json          TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(attendees_json)),
    confidential            INTEGER NOT NULL DEFAULT 0 CHECK (confidential IN (0, 1)),
    retain_audio            INTEGER NOT NULL DEFAULT 0 CHECK (retain_audio IN (0, 1)),
    audio_artifact_id       TEXT NOT NULL DEFAULT '',
    jurisdiction_mode       TEXT NOT NULL CHECK (jurisdiction_mode IN ('one_party', 'all_party')),
    participants_notified   INTEGER NOT NULL CHECK (participants_notified IN (0, 1)),
    all_party_confirmed     INTEGER NOT NULL CHECK (all_party_confirmed IN (0, 1)),
    disclosure_method       TEXT NOT NULL CHECK (disclosure_method IN (
        'verbal_room', 'visible_bot_banner', 'calendar_notice_and_verbal', 'on_screen_indicator'
    )),
    consent_attested_by     TEXT NOT NULL CHECK (length(trim(consent_attested_by)) > 0),
    consent_attested_at     TEXT NOT NULL CHECK (length(trim(consent_attested_at)) > 0),
    stop_reason             TEXT NOT NULL DEFAULT '',
    tainted                 INTEGER NOT NULL DEFAULT 1 CHECK (tainted = 1),
    started_at              TEXT NOT NULL CHECK (length(trim(started_at)) > 0),
    ended_at                TEXT,
    expires_at              TEXT NOT NULL CHECK (length(trim(expires_at)) > 0),
    created_at              TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at              TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    CHECK (participants_notified = 1),
    CHECK (jurisdiction_mode <> 'all_party' OR all_party_confirmed = 1),
    CHECK (NOT (confidential = 1 AND retain_audio = 1))
);

CREATE TABLE meeting_speaker (
    meeting_id      TEXT NOT NULL REFERENCES meeting(id) ON DELETE CASCADE,
    speaker_label   TEXT NOT NULL CHECK (length(trim(speaker_label)) > 0),
    display_name    TEXT NOT NULL DEFAULT '',
    is_owner        INTEGER NOT NULL DEFAULT 0 CHECK (is_owner IN (0, 1)),
    updated_at      TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    PRIMARY KEY (meeting_id, speaker_label)
);

CREATE TABLE meeting_segment (
    id              TEXT PRIMARY KEY,
    meeting_id      TEXT NOT NULL REFERENCES meeting(id) ON DELETE CASCADE,
    seq             INTEGER NOT NULL CHECK (seq > 0),
    speaker_label   TEXT NOT NULL CHECK (length(trim(speaker_label)) > 0),
    start_ms        INTEGER NOT NULL CHECK (start_ms >= 0),
    end_ms          INTEGER NOT NULL CHECK (end_ms >= start_ms),
    text            TEXT NOT NULL,
    confidence      REAL NOT NULL DEFAULT 1.0 CHECK (confidence >= 0.0 AND confidence <= 1.0),
    unclear         INTEGER NOT NULL DEFAULT 0 CHECK (unclear IN (0, 1)),
    stt_provider    TEXT NOT NULL DEFAULT '',
    egress_zone     TEXT NOT NULL CHECK (egress_zone IN ('local', 'cloud')),
    created_at      TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    UNIQUE (meeting_id, seq)
);

CREATE VIRTUAL TABLE meeting_segment_fts USING fts5(
    text,
    content='meeting_segment',
    content_rowid='rowid',
    tokenize='unicode61'
);

CREATE TRIGGER meeting_segment_fts_insert AFTER INSERT ON meeting_segment BEGIN
    INSERT INTO meeting_segment_fts(rowid, text) VALUES (new.rowid, new.text);
END;

CREATE TRIGGER meeting_segment_fts_delete AFTER DELETE ON meeting_segment BEGIN
    INSERT INTO meeting_segment_fts(meeting_segment_fts, rowid, text) VALUES ('delete', old.rowid, old.text);
END;

CREATE TRIGGER meeting_segment_fts_update AFTER UPDATE OF text ON meeting_segment BEGIN
    INSERT INTO meeting_segment_fts(meeting_segment_fts, rowid, text) VALUES ('delete', old.rowid, old.text);
    INSERT INTO meeting_segment_fts(rowid, text) VALUES (new.rowid, new.text);
END;

CREATE TABLE meeting_note (
    meeting_id              TEXT PRIMARY KEY REFERENCES meeting(id) ON DELETE CASCADE,
    rolling_notes_md        TEXT NOT NULL DEFAULT '',
    executive_summary       TEXT NOT NULL DEFAULT '',
    decisions_json          TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(decisions_json)),
    open_questions_json     TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(open_questions_json)),
    action_items_json       TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(action_items_json)),
    unclear_passages_json   TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(unclear_passages_json)),
    synthesis_model         TEXT NOT NULL DEFAULT '',
    synthesized_at          TEXT,
    updated_at              TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE TABLE meeting_followup_draft (
    id                  TEXT PRIMARY KEY,
    meeting_id          TEXT NOT NULL REFERENCES meeting(id) ON DELETE CASCADE,
    kind                TEXT NOT NULL CHECK (kind IN ('email', 'message', 'calendar_invite', 'calendar_hold', 'task', 'goal_item')),
    is_external_sink    INTEGER NOT NULL CHECK (is_external_sink IN (0, 1)),
    status              TEXT NOT NULL CHECK (status IN ('draft', 'approved', 'applied', 'dismissed', 'failed')),
    title               TEXT NOT NULL CHECK (length(trim(title)) > 0),
    recipients_json     TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(recipients_json)),
    payload_json        TEXT NOT NULL CHECK (json_valid(payload_json)),
    approval_token_id   TEXT NOT NULL DEFAULT '',
    effect_intent_id    TEXT NOT NULL DEFAULT '',
    created_at          TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at          TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    CHECK (NOT (kind IN ('email', 'message', 'calendar_invite') AND is_external_sink = 0))
);

CREATE INDEX meeting_owner_started_idx ON meeting(owner_id, started_at DESC, id DESC);
CREATE INDEX meeting_expires_idx ON meeting(expires_at);
CREATE INDEX meeting_segment_meeting_seq_idx ON meeting_segment(meeting_id, seq);
CREATE INDEX meeting_followup_meeting_status_idx ON meeting_followup_draft(meeting_id, status);
`

const schemaStep148SQL = `
CREATE TABLE meeting_v148 (
    id                          TEXT PRIMARY KEY,
    owner_id                    TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    agent_id                    TEXT NOT NULL DEFAULT 'main' CHECK (length(trim(agent_id)) > 0),
    project_id                  TEXT NOT NULL DEFAULT '',
    title                       TEXT NOT NULL CHECK (length(trim(title)) > 0),
    status                      TEXT NOT NULL CHECK (status IN (
        'draft', 'capturing', 'paused', 'synthesizing', 'completed',
        'stopped_objection', 'stopped_limit', 'failed'
    )),
    capture_mode                TEXT NOT NULL CHECK (capture_mode IN ('local_device', 'visible_bot')),
    device_id                   TEXT NOT NULL DEFAULT '',
    listener_device_id          TEXT NOT NULL DEFAULT '',
    listener_kind               TEXT NOT NULL DEFAULT '' CHECK (listener_kind IN ('', 'browser', 'device_node')),
    bot_adapter_id              TEXT NOT NULL DEFAULT '',
    meeting_url_redacted        TEXT NOT NULL DEFAULT '',
    calendar_provider           TEXT NOT NULL DEFAULT '',
    calendar_event_ref          TEXT NOT NULL DEFAULT '',
    series_key                  TEXT NOT NULL DEFAULT '',
    agenda                      TEXT NOT NULL DEFAULT '',
    attendees_json              TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(attendees_json)),
    confidential                INTEGER NOT NULL DEFAULT 0 CHECK (confidential IN (0, 1)),
    retain_audio                INTEGER NOT NULL DEFAULT 0 CHECK (retain_audio = 0),
    jurisdiction_mode           TEXT NOT NULL CHECK (jurisdiction_mode IN ('one_party', 'all_party')),
    participants_notified       INTEGER NOT NULL CHECK (participants_notified IN (0, 1)),
    all_party_confirmed         INTEGER NOT NULL CHECK (all_party_confirmed IN (0, 1)),
    disclosure_method           TEXT NOT NULL CHECK (disclosure_method IN (
        'verbal_room', 'visible_bot_banner', 'calendar_notice_and_verbal', 'on_screen_indicator'
    )),
    disclosure_text             TEXT NOT NULL DEFAULT '',
    disclosure_locale           TEXT NOT NULL DEFAULT 'en',
    egress_providers_json       TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(egress_providers_json)),
    consent_attested_by         TEXT NOT NULL CHECK (length(trim(consent_attested_by)) > 0),
    consent_attested_at         TEXT NOT NULL CHECK (length(trim(consent_attested_at)) > 0),
    late_joiner_reconfirmed_at  TEXT,
    cost_micros                 INTEGER NOT NULL DEFAULT 0 CHECK (cost_micros >= 0),
    deadline_at                 TEXT NOT NULL DEFAULT '',
    extension_count             INTEGER NOT NULL DEFAULT 0 CHECK (extension_count >= 0),
    paused_at                   TEXT,
    paused_until                TEXT,
    pause_reason                TEXT NOT NULL DEFAULT '' CHECK (pause_reason IN ('', 'manual', 'phone_call', 'late_joiner')),
    last_chunk_seq              INTEGER NOT NULL DEFAULT 0 CHECK (last_chunk_seq >= 0),
    last_audio_at               TEXT,
    gaps_json                   TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(gaps_json)),
    stop_reason                 TEXT NOT NULL DEFAULT '',
    tainted                     INTEGER NOT NULL DEFAULT 1 CHECK (tainted = 1),
    started_at                  TEXT NOT NULL CHECK (length(trim(started_at)) > 0),
    ended_at                    TEXT,
    expires_at                  TEXT NOT NULL CHECK (length(trim(expires_at)) > 0),
    expiry_notified_at          TEXT,
    created_at                  TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at                  TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    CHECK (participants_notified = 1),
    CHECK (jurisdiction_mode <> 'all_party' OR all_party_confirmed = 1)
);

INSERT INTO meeting_v148 (
    id, owner_id, agent_id, project_id, title, status, capture_mode,
    device_id, listener_device_id, listener_kind, bot_adapter_id, meeting_url_redacted,
    calendar_provider, calendar_event_ref, series_key, agenda, attendees_json,
    confidential, retain_audio, jurisdiction_mode, participants_notified,
    all_party_confirmed, disclosure_method, disclosure_text, disclosure_locale,
    egress_providers_json, consent_attested_by, consent_attested_at,
    stop_reason, tainted, started_at, ended_at, expires_at,
    created_at, updated_at
)
SELECT
    id, owner_id, agent_id, '', title, status, capture_mode,
    device_id, device_id, CASE WHEN device_id <> '' THEN 'device_node' ELSE '' END,
    bot_adapter_id, meeting_url_redacted,
    calendar_provider, calendar_event_ref, '', agenda, attendees_json,
    confidential, 0, jurisdiction_mode, participants_notified,
    all_party_confirmed, disclosure_method, '', 'en',
    '[]', consent_attested_by, consent_attested_at,
    stop_reason, tainted, started_at, ended_at, expires_at,
    created_at, updated_at
FROM meeting;

DROP TABLE meeting;
ALTER TABLE meeting_v148 RENAME TO meeting;

CREATE INDEX meeting_owner_started_idx ON meeting(owner_id, started_at DESC, id DESC);
CREATE INDEX meeting_expires_idx ON meeting(expires_at);
CREATE INDEX meeting_owner_project_idx ON meeting(owner_id, project_id, started_at DESC);
CREATE INDEX meeting_status_idx ON meeting(status);

CREATE TABLE meeting_note_item (
    id            TEXT PRIMARY KEY,
    meeting_id    TEXT NOT NULL REFERENCES meeting(id) ON DELETE CASCADE,
    kind          TEXT NOT NULL CHECK (kind IN ('decision', 'action_item', 'open_question', 'note')),
    text          TEXT NOT NULL CHECK (length(trim(text)) > 0),
    owner_label   TEXT NOT NULL DEFAULT '',
    due_date      TEXT NOT NULL DEFAULT '',
    segment_seq   INTEGER NOT NULL DEFAULT 0 CHECK (segment_seq >= 0),
    timestamp_ms  INTEGER NOT NULL DEFAULT 0 CHECK (timestamp_ms >= 0),
    uncertain     INTEGER NOT NULL DEFAULT 0 CHECK (uncertain IN (0, 1)),
    by_owner      INTEGER NOT NULL DEFAULT 0 CHECK (by_owner IN (0, 1)),
    deleted       INTEGER NOT NULL DEFAULT 0 CHECK (deleted IN (0, 1)),
    revision      INTEGER NOT NULL DEFAULT 1 CHECK (revision >= 1),
    updated_at    TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE INDEX meeting_note_item_meeting_idx ON meeting_note_item(meeting_id, kind, deleted);

CREATE TABLE meeting_ignore (
    id          TEXT PRIMARY KEY,
    owner_id    TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    scope       TEXT NOT NULL CHECK (scope IN ('one', 'series')),
    event_ref   TEXT NOT NULL DEFAULT '',
    series_key  TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    CHECK ((scope = 'one' AND length(trim(event_ref)) > 0) OR (scope = 'series' AND length(trim(series_key)) > 0))
);

CREATE INDEX meeting_ignore_owner_idx ON meeting_ignore(owner_id, scope);

CREATE TABLE meeting_memory_link (
    meeting_id  TEXT NOT NULL REFERENCES meeting(id) ON DELETE CASCADE,
    target_kind TEXT NOT NULL CHECK (target_kind IN ('memory_doc', 'profile_fact')),
    target_id   TEXT NOT NULL CHECK (length(trim(target_id)) > 0),
    created_at  TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    PRIMARY KEY (meeting_id, target_kind, target_id)
);

ALTER TABLE meeting_followup_draft ADD COLUMN payload_sha256 TEXT NOT NULL DEFAULT '';
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "meetings",
		Steps: []sqlite.Step{
			{Version: schemaStepVersion, SQL: schemaStep116SQL},
			{Version: schemaStepV2Version, SQL: schemaStep148SQL, DisableForeignKeys: true},
		},
	}
}
