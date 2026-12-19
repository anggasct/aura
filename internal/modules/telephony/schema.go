package telephony

import "github.com/anggasct/aura/internal/platform/sqlite"

const telephonySchemaStepVersion = 110

const schemaStep110SQL = `
CREATE TABLE telephony_preference (
    owner_id TEXT PRIMARY KEY CHECK (length(trim(owner_id)) > 0),
    owner_phone_e164 TEXT NOT NULL DEFAULT '',
    app_call_ring_timeout_sec INTEGER NOT NULL DEFAULT 25 CHECK (app_call_ring_timeout_sec BETWEEN 10 AND 60),
    pstn_fallback_enabled INTEGER NOT NULL DEFAULT 0 CHECK (pstn_fallback_enabled IN (0, 1)),
    quiet_hours_bypass_urgent INTEGER NOT NULL DEFAULT 0 CHECK (quiet_hours_bypass_urgent IN (0, 1)),
    default_provider_id TEXT NOT NULL DEFAULT '',
    caller_id_e164 TEXT NOT NULL DEFAULT '',
    disclosure_name TEXT NOT NULL DEFAULT '',
    recording_mode TEXT NOT NULL DEFAULT 'off' CHECK (recording_mode IN ('off', 'announce_and_record')),
    recording_consent TEXT NOT NULL DEFAULT 'explicit_verbal' CHECK (recording_consent IN ('announced', 'explicit_verbal')),
    max_call_duration_sec INTEGER NOT NULL DEFAULT 600 CHECK (max_call_duration_sec BETWEEN 30 AND 3600),
    max_call_usd_micros INTEGER NOT NULL DEFAULT 2000000 CHECK (max_call_usd_micros > 0),
    monthly_budget_usd_micros INTEGER NOT NULL DEFAULT 20000000 CHECK (monthly_budget_usd_micros > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE TABLE telephony_call (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    direction TEXT NOT NULL CHECK (direction IN ('to_owner', 'outbound_third_party')),
    transport TEXT NOT NULL CHECK (transport IN ('app_native', 'pstn')),
    provider_id TEXT NOT NULL DEFAULT '',
    provider_call_sid TEXT NOT NULL DEFAULT '',
    session_id TEXT NOT NULL DEFAULT '',
    callee_name TEXT NOT NULL DEFAULT '',
    callee_number_e164 TEXT NOT NULL DEFAULT '',
    brief_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(brief_json)),
    brief_sha256 TEXT NOT NULL DEFAULT '',
    approval_grant_id TEXT NOT NULL DEFAULT '',
    effect_intent_id TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK (state IN ('pending_approval', 'dialing', 'ringing', 'disclosure', 'active', 'taken_over', 'completed', 'failed', 'no_answer', 'busy', 'cancelled')),
    disclosure_played_at TEXT NOT NULL DEFAULT '',
    recording_mode TEXT NOT NULL DEFAULT 'off' CHECK (recording_mode IN ('off', 'announce_and_record')),
    recording_consent_given INTEGER NOT NULL DEFAULT 0 CHECK (recording_consent_given IN (0, 1)),
    recording_blob_ref TEXT NOT NULL DEFAULT '',
    started_at TEXT NOT NULL DEFAULT '',
    answered_at TEXT NOT NULL DEFAULT '',
    ended_at TEXT NOT NULL DEFAULT '',
    duration_seconds INTEGER NOT NULL DEFAULT 0 CHECK (duration_seconds >= 0),
    cost_micros INTEGER NOT NULL DEFAULT 0 CHECK (cost_micros >= 0),
    termination_reason TEXT NOT NULL DEFAULT '',
    summary_text TEXT NOT NULL DEFAULT '',
    followups_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(followups_json)),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE INDEX telephony_call_owner_created_idx ON telephony_call(owner_id, created_at DESC);
CREATE INDEX telephony_call_provider_sid_idx ON telephony_call(provider_id, provider_call_sid) WHERE provider_call_sid <> '';

CREATE TABLE telephony_transcript_turn (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    call_id TEXT NOT NULL REFERENCES telephony_call(id) ON DELETE CASCADE,
    seq INTEGER NOT NULL CHECK (seq >= 1),
    speaker TEXT NOT NULL CHECK (speaker IN ('aura', 'owner', 'callee', 'system')),
    text TEXT NOT NULL,
    tainted INTEGER NOT NULL CHECK (tainted IN (0, 1)),
    occurred_at TEXT NOT NULL CHECK (length(trim(occurred_at)) > 0),
    UNIQUE (call_id, seq)
);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "telephony",
		Steps: []sqlite.Step{
			{Version: telephonySchemaStepVersion, SQL: schemaStep110SQL},
		},
	}
}
