package appdevice

import dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"

const (
	schemaStepVersion             = 71
	operationChallengeStepVersion = 98
	webSessionStepVersion         = 123
	pairingRoleMeshStepVersion    = 125
	webQRLoginStepVersion         = 132
	pairingViaStepVersion         = 140
	pushEncryptedV2StepVersion    = 143
	webSignInV2StepVersion        = 147
	notificationTierStepVersion   = 166
	pushReminderEventStepVersion  = 171
	homeDismissedStepVersion      = 191
)

const homeDismissedStepSQL = `
CREATE TABLE home_dismissed (
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    suggestion TEXT NOT NULL CHECK (suggestion IN ('pair_phone', 'project_folder', 'morning_brief', 'connect_app')),
    dismissed_at TEXT NOT NULL,
    PRIMARY KEY (owner_id, suggestion)
);
`

const schemaStepSQL = `
CREATE TABLE app_pairing_code (
    id TEXT PRIMARY KEY CHECK (length(id) = 8 AND id = lower(id)),
    secret_sha256 TEXT NOT NULL CHECK (length(secret_sha256) = 64),
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    created_by TEXT NOT NULL CHECK (length(trim(created_by)) > 0),
    failed_attempts INTEGER NOT NULL DEFAULT 0 CHECK (failed_attempts >= 0),
    locked_until TEXT NOT NULL DEFAULT '',
    consumed_at TEXT NOT NULL DEFAULT '',
    expires_at TEXT NOT NULL CHECK (length(trim(expires_at)) > 0),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0)
);

CREATE INDEX app_pairing_code_expires_idx ON app_pairing_code(expires_at);

CREATE TABLE app_device (
    id TEXT PRIMARY KEY CHECK (length(id) = 12 AND id = lower(id) AND instr(id, '_') = 0),
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    principal_id TEXT NOT NULL CHECK (length(trim(principal_id)) > 0),
    principal_class TEXT NOT NULL CHECK (principal_class IN ('owner', 'trusted', 'public')),
    name TEXT NOT NULL CHECK (length(trim(name)) > 0 AND length(name) <= 80),
    platform TEXT NOT NULL CHECK (platform IN ('ios', 'android', 'macos', 'linux', 'windows', 'web')),
    public_key_alg TEXT NOT NULL CHECK (public_key_alg IN ('ed25519', 'ecdsa_p256')),
    public_key_b64 TEXT NOT NULL CHECK (length(trim(public_key_b64)) > 0),
    capabilities_json TEXT NOT NULL CHECK (json_valid(capabilities_json)),
    secret_sha256 TEXT NOT NULL CHECK (length(secret_sha256) = 64),
    prev_secret_sha256 TEXT NOT NULL DEFAULT '' CHECK (prev_secret_sha256 = '' OR length(prev_secret_sha256) = 64),
    prev_secret_expires_at TEXT NOT NULL DEFAULT '',
    last_rotate_key TEXT NOT NULL DEFAULT '',
    credential_version INTEGER NOT NULL DEFAULT 1 CHECK (credential_version >= 1),
    push_provider TEXT NOT NULL DEFAULT '' CHECK (push_provider IN ('', 'apns', 'fcm', 'unifiedpush')),
    push_target TEXT NOT NULL DEFAULT '',
    push_environment TEXT NOT NULL DEFAULT '' CHECK (
        (push_provider = 'apns' AND push_environment IN ('production', 'sandbox')) OR
        (push_provider <> 'apns' AND push_environment = '')
    ),
    paired_at TEXT NOT NULL CHECK (length(trim(paired_at)) > 0),
    last_seen_at TEXT NOT NULL CHECK (length(trim(last_seen_at)) > 0),
    idle_expires_at TEXT NOT NULL CHECK (length(trim(idle_expires_at)) > 0),
    revoked_at TEXT NOT NULL DEFAULT '',
    CHECK ((push_provider = '') = (push_target = ''))
);

CREATE INDEX app_device_owner_active_idx ON app_device(owner_id, revoked_at);

CREATE TABLE app_pairing_request (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    pairing_code_id TEXT NOT NULL UNIQUE REFERENCES app_pairing_code(id) ON DELETE CASCADE,
    poll_token_sha256 TEXT NOT NULL UNIQUE CHECK (length(poll_token_sha256) = 64),
    device_name TEXT NOT NULL CHECK (length(trim(device_name)) > 0 AND length(device_name) <= 80),
    platform TEXT NOT NULL CHECK (platform IN ('ios', 'android', 'macos', 'linux', 'windows', 'web')),
    public_key_alg TEXT NOT NULL CHECK (public_key_alg IN ('ed25519', 'ecdsa_p256')),
    public_key_b64 TEXT NOT NULL CHECK (length(trim(public_key_b64)) > 0),
    requested_capabilities_json TEXT NOT NULL CHECK (json_valid(requested_capabilities_json)),
    approval_token_id TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK (state IN ('pending', 'approved', 'rejected', 'expired', 'claimed')),
    device_id TEXT NOT NULL DEFAULT '',
    issued_credential_enc TEXT NOT NULL DEFAULT '',
    expires_at TEXT NOT NULL CHECK (length(trim(expires_at)) > 0),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    decided_at TEXT NOT NULL DEFAULT '',
    CHECK ((state = 'approved') = (issued_credential_enc <> '')),
    CHECK ((state IN ('approved', 'claimed')) = (device_id <> ''))
);

CREATE INDEX app_pairing_request_state_idx ON app_pairing_request(state, expires_at);

CREATE TABLE app_grant_request (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    device_id TEXT NOT NULL REFERENCES app_device(id) ON DELETE CASCADE,
    requested_capabilities_json TEXT NOT NULL CHECK (json_valid(requested_capabilities_json)),
    approval_token_id TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK (state IN ('pending', 'approved', 'rejected', 'expired')),
    requested_by TEXT NOT NULL CHECK (length(trim(requested_by)) > 0),
    expires_at TEXT NOT NULL CHECK (length(trim(expires_at)) > 0),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    decided_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX app_grant_request_state_idx ON app_grant_request(state, expires_at);

CREATE TABLE app_approval_challenge (
    nonce TEXT PRIMARY KEY CHECK (length(nonce) >= 32),
    token_id TEXT NOT NULL REFERENCES durable_approval_card(token_id) ON DELETE CASCADE,
    device_id TEXT NOT NULL REFERENCES app_device(id) ON DELETE CASCADE,
    arguments_digest TEXT NOT NULL CHECK (length(arguments_digest) = 64),
    preview_digest TEXT NOT NULL DEFAULT '' CHECK (preview_digest = '' OR length(preview_digest) = 64),
    expires_at TEXT NOT NULL CHECK (length(trim(expires_at)) > 0),
    consumed_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX app_approval_challenge_expires_idx ON app_approval_challenge(expires_at);

CREATE TABLE app_push_delivery (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    device_id TEXT NOT NULL REFERENCES app_device(id) ON DELETE CASCADE,
    event_type TEXT NOT NULL CHECK (event_type IN ('approval', 'clarification', 'turn_completed', 'proactive_alert', 'incoming_call')),
    ref_id TEXT NOT NULL CHECK (length(trim(ref_id)) > 0),
    priority TEXT NOT NULL CHECK (priority IN ('normal', 'time_sensitive', 'urgent')),
    collapse_key TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK (state IN ('pending', 'held', 'delivered', 'failed', 'superseded', 'fallback_sent')),
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    not_before TEXT NOT NULL DEFAULT '',
    last_error_code TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE INDEX app_push_delivery_pending_idx ON app_push_delivery(state, not_before);

CREATE INDEX app_push_delivery_collapse_idx
    ON app_push_delivery(device_id, collapse_key, state)
    WHERE collapse_key <> '';

CREATE TABLE app_attachment_upload (
    session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
    upload_key TEXT NOT NULL CHECK (length(trim(upload_key)) > 0 AND length(upload_key) <= 128),
    sha256 TEXT NOT NULL CHECK (length(sha256) = 64),
    kind TEXT NOT NULL CHECK (kind IN ('image', 'audio', 'file')),
    primary_artifact_id TEXT NOT NULL CHECK (length(trim(primary_artifact_id)) > 0),
    companion_artifact_ids_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(companion_artifact_ids_json)),
    part_json TEXT NOT NULL CHECK (json_valid(part_json)),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    PRIMARY KEY (session_id, upload_key)
);
`

const operationChallengeStepSQL = `
CREATE TABLE app_operation_challenge (
    nonce TEXT PRIMARY KEY CHECK (length(nonce) >= 32),
    operation_id TEXT NOT NULL CHECK (length(trim(operation_id)) > 0),
    device_id TEXT NOT NULL REFERENCES app_device(id) ON DELETE CASCADE,
    request_digest TEXT NOT NULL CHECK (length(request_digest) = 64),
    preview_digest TEXT NOT NULL DEFAULT '' CHECK (preview_digest = '' OR length(preview_digest) = 64),
    expires_at TEXT NOT NULL CHECK (length(trim(expires_at)) > 0),
    consumed_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX app_operation_challenge_expires_idx ON app_operation_challenge(expires_at);
`

const webSessionStepSQL = `
CREATE TABLE app_web_session (
    session_sha256 TEXT PRIMARY KEY CHECK (length(session_sha256) = 64),
    device_id TEXT NOT NULL REFERENCES app_device(id) ON DELETE CASCADE,
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    csrf_sha256 TEXT NOT NULL CHECK (length(csrf_sha256) = 64),
    user_agent_sha256 TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    last_seen_at TEXT NOT NULL CHECK (length(trim(last_seen_at)) > 0),
    idle_expires_at TEXT NOT NULL CHECK (length(trim(idle_expires_at)) > 0),
    expires_at TEXT NOT NULL CHECK (length(trim(expires_at)) > 0),
    revoked_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX app_web_session_device_active_idx
    ON app_web_session(device_id, revoked_at);

CREATE INDEX app_web_session_expires_idx
    ON app_web_session(expires_at);

CREATE TABLE app_web_auth_challenge (
    challenge_b64 TEXT PRIMARY KEY CHECK (length(challenge_b64) >= 32),
    device_id TEXT NOT NULL DEFAULT '',
    expires_at TEXT NOT NULL CHECK (length(trim(expires_at)) > 0),
    consumed_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0)
);

CREATE INDEX app_web_auth_challenge_expires_idx
    ON app_web_auth_challenge(expires_at);
`

const pairingRoleMeshStepSQL = `
ALTER TABLE app_pairing_code ADD COLUMN requested_role TEXT NOT NULL DEFAULT 'companion'
    CHECK (requested_role IN ('companion', 'executor', 'standalone'));
ALTER TABLE app_pairing_code ADD COLUMN include_mesh INTEGER NOT NULL DEFAULT 0
    CHECK (include_mesh IN (0, 1));

ALTER TABLE app_pairing_request ADD COLUMN requested_role TEXT NOT NULL DEFAULT 'companion'
    CHECK (requested_role IN ('companion', 'executor', 'standalone'));
ALTER TABLE app_pairing_request ADD COLUMN mesh_enroll_json TEXT NOT NULL DEFAULT '{}'
    CHECK (json_valid(mesh_enroll_json));
`

const webQRLoginStepSQL = `
CREATE TABLE app_web_qr_login (
    login_id TEXT PRIMARY KEY CHECK (length(trim(login_id)) > 0),
    poll_token_sha256 TEXT NOT NULL UNIQUE CHECK (length(poll_token_sha256) = 64),
    verification_code TEXT NOT NULL CHECK (length(verification_code) = 4),
    failed_attempts INTEGER NOT NULL DEFAULT 0 CHECK (failed_attempts >= 0),
    browser_label TEXT NOT NULL DEFAULT '',
    user_agent_sha256 TEXT NOT NULL DEFAULT '',
    client_ip_prefix TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK (state IN ('pending', 'approved', 'claimed', 'rejected', 'cancelled', 'expired')),
    approved_by_device_id TEXT NOT NULL DEFAULT '',
    approved_owner_id TEXT NOT NULL DEFAULT '',
    issued_device_id TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    expires_at TEXT NOT NULL CHECK (length(trim(expires_at)) > 0),
    decided_at TEXT NOT NULL DEFAULT '',
    claimed_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX app_web_qr_login_state_expires_idx
    ON app_web_qr_login(state, expires_at);

CREATE TABLE app_web_cli_login_code (
    code_id TEXT PRIMARY KEY CHECK (length(trim(code_id)) > 0),
    code_sha256 TEXT NOT NULL UNIQUE CHECK (length(code_sha256) = 64),
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    expires_at TEXT NOT NULL CHECK (length(trim(expires_at)) > 0),
    consumed_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX app_web_cli_login_code_expires_idx
    ON app_web_cli_login_code(expires_at);

ALTER TABLE app_web_session ADD COLUMN session_id TEXT NOT NULL DEFAULT '';
ALTER TABLE app_web_session ADD COLUMN browser_label TEXT NOT NULL DEFAULT '';
ALTER TABLE app_web_session ADD COLUMN client_ip_prefix TEXT NOT NULL DEFAULT '';
ALTER TABLE app_web_session ADD COLUMN login_method TEXT NOT NULL DEFAULT 'pair'
    CHECK (login_method IN ('passkey', 'qr', 'cli', 'pair'));

CREATE UNIQUE INDEX app_web_session_id_uidx
    ON app_web_session(session_id) WHERE session_id <> '';
`

const pairingViaStepSQL = `
ALTER TABLE app_device ADD COLUMN via TEXT NOT NULL DEFAULT '';
ALTER TABLE app_pairing_request ADD COLUMN via TEXT NOT NULL DEFAULT '';
`

const pushEncryptedV2StepSQL = `
CREATE TABLE app_device_push (
    device_id TEXT PRIMARY KEY REFERENCES app_device(id) ON DELETE CASCADE,
    provider TEXT NOT NULL CHECK (provider IN ('gateway', 'unifiedpush', 'fcm', 'apns')),
    environment TEXT NOT NULL DEFAULT '' CHECK (environment IN ('', 'production', 'sandbox')),
    target TEXT NOT NULL CHECK (length(trim(target)) > 0),
    p256dh TEXT NOT NULL DEFAULT '',
    auth_enc BLOB,
    registered_at TEXT NOT NULL CHECK (length(trim(registered_at)) > 0),
    checked_at TEXT NOT NULL DEFAULT '',
    check_result TEXT NOT NULL DEFAULT ''
);

INSERT INTO app_device_push (
    device_id, provider, environment, target, p256dh, auth_enc,
    registered_at, checked_at, check_result
)
SELECT id, push_provider, push_environment, push_target, '', NULL, paired_at, '', ''
FROM app_device
WHERE revoked_at = '' AND push_provider <> '' AND push_target <> '';

CREATE TABLE app_push_delivery_v142 (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    device_id TEXT NOT NULL REFERENCES app_device(id) ON DELETE CASCADE,
    event_type TEXT NOT NULL CHECK (event_type IN (
        'approval', 'clarification', 'turn_completed', 'proactive_alert',
        'incoming_call', 'job_failed', 'resolved', 'test'
    )),
    ref_id TEXT NOT NULL CHECK (length(trim(ref_id)) > 0),
    priority TEXT NOT NULL CHECK (priority IN ('normal', 'time_sensitive', 'urgent')),
    collapse_key TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK (state IN (
        'pending', 'held', 'sent', 'shown', 'not_shown', 'failed', 'superseded', 'fallback_sent'
    )),
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    not_before TEXT NOT NULL DEFAULT '',
    last_error_code TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL DEFAULT '',
    text TEXT NOT NULL DEFAULT '',
    expires_at TEXT NOT NULL DEFAULT '',
    sent_at TEXT NOT NULL DEFAULT '',
    acked_at TEXT NOT NULL DEFAULT '',
    fallback_after TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

INSERT INTO app_push_delivery_v142 (
    id, device_id, event_type, ref_id, priority, collapse_key,
    state, attempts, not_before, last_error_code,
    title, text, expires_at, sent_at, acked_at, fallback_after,
    created_at, updated_at
)
SELECT
    id, device_id, event_type, ref_id, priority, collapse_key,
    CASE WHEN state = 'delivered' THEN 'sent' ELSE state END,
    attempts, not_before, last_error_code,
    '', '', '',
    CASE WHEN state = 'delivered' THEN updated_at ELSE '' END,
    '', '',
    created_at, updated_at
FROM app_push_delivery;

DROP TABLE app_push_delivery;
ALTER TABLE app_push_delivery_v142 RENAME TO app_push_delivery;

CREATE INDEX app_push_delivery_pending_idx ON app_push_delivery(state, not_before);

CREATE INDEX app_push_delivery_collapse_idx
    ON app_push_delivery(device_id, collapse_key, state)
    WHERE collapse_key <> '';
`

const webSignInV2StepSQL = `
CREATE TABLE app_web_qr_login_v2 (
    login_id TEXT PRIMARY KEY CHECK (length(trim(login_id)) > 0),
    poll_token_sha256 TEXT NOT NULL UNIQUE CHECK (length(poll_token_sha256) = 64),
    verification_code TEXT NOT NULL CHECK (length(verification_code) IN (2, 4)),
    choices_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(choices_json)),
    stay INTEGER NOT NULL DEFAULT 0 CHECK (stay IN (0, 1)),
    where_kind TEXT NOT NULL DEFAULT 'unknown' CHECK (where_kind IN ('home', 'outside', 'unknown')),
    client_network TEXT NOT NULL DEFAULT '',
    target_device_id TEXT NOT NULL DEFAULT '',
    target_session_id TEXT NOT NULL DEFAULT '',
    failed_attempts INTEGER NOT NULL DEFAULT 0 CHECK (failed_attempts >= 0),
    browser_label TEXT NOT NULL DEFAULT '',
    user_agent_sha256 TEXT NOT NULL DEFAULT '',
    client_ip_prefix TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK (state IN ('pending', 'approved', 'claimed', 'rejected', 'cancelled', 'expired')),
    approved_by_device_id TEXT NOT NULL DEFAULT '',
    approved_owner_id TEXT NOT NULL DEFAULT '',
    issued_device_id TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    expires_at TEXT NOT NULL CHECK (length(trim(expires_at)) > 0),
    decided_at TEXT NOT NULL DEFAULT '',
    claimed_at TEXT NOT NULL DEFAULT ''
);

INSERT INTO app_web_qr_login_v2 (
    login_id, poll_token_sha256, verification_code, choices_json, stay, where_kind,
    client_network, target_device_id, target_session_id, failed_attempts,
    browser_label, user_agent_sha256, client_ip_prefix, state,
    approved_by_device_id, approved_owner_id, issued_device_id,
    created_at, expires_at, decided_at, claimed_at
)
SELECT
    login_id, poll_token_sha256, verification_code, '[]', 0, 'unknown',
    '', '', '', failed_attempts,
    browser_label, user_agent_sha256, client_ip_prefix, state,
    approved_by_device_id, approved_owner_id, issued_device_id,
    created_at, expires_at, decided_at, claimed_at
FROM app_web_qr_login;

DROP TABLE app_web_qr_login;
ALTER TABLE app_web_qr_login_v2 RENAME TO app_web_qr_login;
CREATE INDEX app_web_qr_login_state_expires_idx ON app_web_qr_login(state, expires_at);

CREATE TABLE app_web_session_v2 (
    session_sha256 TEXT PRIMARY KEY CHECK (length(session_sha256) = 64),
    session_id TEXT NOT NULL DEFAULT '',
    device_id TEXT NOT NULL REFERENCES app_device(id) ON DELETE CASCADE,
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    csrf_sha256 TEXT NOT NULL CHECK (length(csrf_sha256) = 64),
    user_agent_sha256 TEXT NOT NULL DEFAULT '',
    browser_label TEXT NOT NULL DEFAULT '',
    client_ip_prefix TEXT NOT NULL DEFAULT '',
    login_method TEXT NOT NULL DEFAULT 'pair' CHECK (login_method IN ('passkey', 'qr', 'cli', 'pair', 'browser')),
    stay INTEGER NOT NULL DEFAULT 0 CHECK (stay IN (0, 1)),
    revoked_by_label TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    last_seen_at TEXT NOT NULL CHECK (length(trim(last_seen_at)) > 0),
    idle_expires_at TEXT NOT NULL CHECK (length(trim(idle_expires_at)) > 0),
    expires_at TEXT NOT NULL CHECK (length(trim(expires_at)) > 0),
    revoked_at TEXT NOT NULL DEFAULT ''
);

INSERT INTO app_web_session_v2 (
    session_sha256, session_id, device_id, owner_id, csrf_sha256, user_agent_sha256,
    browser_label, client_ip_prefix, login_method, stay, revoked_by_label,
    created_at, last_seen_at, idle_expires_at, expires_at, revoked_at
)
SELECT
    session_sha256, session_id, device_id, owner_id, csrf_sha256, user_agent_sha256,
    browser_label, client_ip_prefix, login_method, 0, '',
    created_at, last_seen_at, idle_expires_at, expires_at, revoked_at
FROM app_web_session;

DROP TABLE app_web_session;
ALTER TABLE app_web_session_v2 RENAME TO app_web_session;
CREATE INDEX app_web_session_device_active_idx ON app_web_session(device_id, revoked_at);
CREATE INDEX app_web_session_expires_idx ON app_web_session(expires_at);
CREATE UNIQUE INDEX app_web_session_id_uidx ON app_web_session(session_id) WHERE session_id <> '';

ALTER TABLE app_web_cli_login_code ADD COLUMN kind TEXT NOT NULL DEFAULT 'cli'
    CHECK (kind IN ('cli', 'browser'));
ALTER TABLE app_web_cli_login_code ADD COLUMN created_by_device_id TEXT NOT NULL DEFAULT '';
ALTER TABLE app_web_cli_login_code ADD COLUMN created_by_session_id TEXT NOT NULL DEFAULT '';

CREATE TABLE app_web_login_lockout (
    scope TEXT NOT NULL CHECK (scope IN ('qr_login', 'code_redeem')),
    network_bucket TEXT NOT NULL CHECK (length(trim(network_bucket)) > 0),
    strikes INTEGER NOT NULL DEFAULT 0 CHECK (strikes >= 0),
    window_started_at TEXT NOT NULL CHECK (length(trim(window_started_at)) > 0),
    locked_until TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (scope, network_bucket)
);

CREATE INDEX app_web_login_lockout_locked_idx ON app_web_login_lockout(locked_until);
`

const notificationTierStepSQL = `
ALTER TABLE app_device_push
    ADD COLUMN notification_tier TEXT NOT NULL DEFAULT 'needs_me'
    CHECK (notification_tier IN ('needs_me', 'all_finished'));
`

const pushReminderEventStepSQL = `
CREATE TABLE app_push_delivery_v171 (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    device_id TEXT NOT NULL REFERENCES app_device(id) ON DELETE CASCADE,
    event_type TEXT NOT NULL CHECK (event_type IN (
        'approval', 'clarification', 'turn_completed', 'proactive_alert',
        'incoming_call', 'job_failed', 'resolved', 'test', 'reminder'
    )),
    ref_id TEXT NOT NULL CHECK (length(trim(ref_id)) > 0),
    priority TEXT NOT NULL CHECK (priority IN ('normal', 'time_sensitive', 'urgent')),
    collapse_key TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK (state IN (
        'pending', 'held', 'sent', 'shown', 'not_shown', 'failed', 'superseded', 'fallback_sent'
    )),
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    not_before TEXT NOT NULL DEFAULT '',
    last_error_code TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL DEFAULT '',
    text TEXT NOT NULL DEFAULT '',
    expires_at TEXT NOT NULL DEFAULT '',
    sent_at TEXT NOT NULL DEFAULT '',
    acked_at TEXT NOT NULL DEFAULT '',
    fallback_after TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

INSERT INTO app_push_delivery_v171 (
    id, device_id, event_type, ref_id, priority, collapse_key,
    state, attempts, not_before, last_error_code,
    title, text, expires_at, sent_at, acked_at, fallback_after,
    created_at, updated_at
)
SELECT
    id, device_id, event_type, ref_id, priority, collapse_key,
    state, attempts, not_before, last_error_code,
    title, text, expires_at, sent_at, acked_at, fallback_after,
    created_at, updated_at
FROM app_push_delivery;

DROP TABLE app_push_delivery;
ALTER TABLE app_push_delivery_v171 RENAME TO app_push_delivery;

CREATE INDEX app_push_delivery_pending_idx ON app_push_delivery(state, not_before);

CREATE INDEX app_push_delivery_collapse_idx
    ON app_push_delivery(device_id, collapse_key, state)
    WHERE collapse_key <> '';
`

func Schema() dbsqlite.SchemaOwner {
	return dbsqlite.StaticSchema{
		Name: "appdevice",
		SQL:  "",
		Steps: []dbsqlite.Step{
			{
				Version: schemaStepVersion,
				SQL:     schemaStepSQL,
			},
			{
				Version: operationChallengeStepVersion,
				SQL:     operationChallengeStepSQL,
			},
			{
				Version: webSessionStepVersion,
				SQL:     webSessionStepSQL,
			},
			{
				Version: pairingRoleMeshStepVersion,
				SQL:     pairingRoleMeshStepSQL,
			},
			{
				Version: webQRLoginStepVersion,
				SQL:     webQRLoginStepSQL,
			},
			{
				Version: pairingViaStepVersion,
				SQL:     pairingViaStepSQL,
			},
			{
				Version: pushEncryptedV2StepVersion,
				SQL:     pushEncryptedV2StepSQL,
			},
			{
				Version: webSignInV2StepVersion,
				SQL:     webSignInV2StepSQL,
			},
			{
				Version: notificationTierStepVersion,
				SQL:     notificationTierStepSQL,
			},
			{
				Version:            pushReminderEventStepVersion,
				SQL:                pushReminderEventStepSQL,
				DisableForeignKeys: true,
			},
			{
				Version: homeDismissedStepVersion,
				SQL:     homeDismissedStepSQL,
			},
		},
	}
}
