package constitution

import "github.com/anggasct/aura/internal/platform/sqlite"

const (
	constitutionSchemaStepVersion    = 111
	constitutionSchemaStep172Version = 179
	estateContinuitySchemaVersion    = 192
)

// Policies written before this step have no people and cannot be verified or
// opened, so they are dropped and set up again.
const estateContinuitySchemaSQL = `
CREATE TABLE estate_person (
    id                   TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    owner_id             TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    policy_sha256        TEXT NOT NULL CHECK (length(policy_sha256) = 64),
    display_name         TEXT NOT NULL CHECK (length(trim(display_name)) BETWEEN 1 AND 120),
    delivery_kind        TEXT NOT NULL CHECK (delivery_kind IN ('email','manual')),
    delivery_target      TEXT NOT NULL DEFAULT '',
    share_index          INTEGER NOT NULL CHECK (share_index BETWEEN 1 AND 10),
    confirm_code_sha256  TEXT NOT NULL CHECK (length(confirm_code_sha256) = 64),
    confirmed_at         TEXT NOT NULL DEFAULT '',
    last_notified_at     TEXT NOT NULL DEFAULT '',
    created_at           TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    UNIQUE (owner_id, share_index)
);
CREATE INDEX estate_person_owner_idx ON estate_person(owner_id, share_index);

DROP TABLE estate_policy;
CREATE TABLE estate_policy (
    owner_id TEXT PRIMARY KEY CHECK (length(trim(owner_id)) > 0),
    constitution_version INTEGER NOT NULL CHECK (constitution_version >= 1),
    threshold_k INTEGER NOT NULL CHECK (threshold_k >= 2),
    total_n INTEGER NOT NULL CHECK (total_n >= threshold_k AND total_n <= 10),
    dead_man_window_days INTEGER NOT NULL CHECK (dead_man_window_days BETWEEN 14 AND 365),
    dead_man_state TEXT NOT NULL DEFAULT 'idle' CHECK (dead_man_state IN ('idle','challenge_pending','halted_awaiting_quorum','open_pending_shred','erasing','activated')),
    last_checkin_at TEXT NOT NULL CHECK (length(trim(last_checkin_at)) > 0),
    grace_started_at TEXT NOT NULL DEFAULT '',
    challenge_nonce TEXT NOT NULL DEFAULT '',
    preserve_circles_json TEXT NOT NULL CHECK (json_valid(preserve_circles_json)),
    shred_circles_json TEXT NOT NULL CHECK (json_valid(shred_circles_json)),
    keep_json TEXT NOT NULL CHECK (json_valid(keep_json)),
    key_check_tag_b64 TEXT NOT NULL CHECK (length(trim(key_check_tag_b64)) > 0),
    post_mortem_simulation TEXT NOT NULL DEFAULT 'forbid' CHECK (post_mortem_simulation IN ('forbid','archive_only')),
    keep_home_safety_rules INTEGER NOT NULL DEFAULT 1 CHECK (keep_home_safety_rules IN (0, 1)),
    owner_notice_text TEXT NOT NULL DEFAULT '',
    away_until TEXT NOT NULL DEFAULT '',
    challenge_attempts_sent INTEGER NOT NULL DEFAULT 0 CHECK (challenge_attempts_sent BETWEEN 0 AND 3),
    next_challenge_at TEXT NOT NULL DEFAULT '',
    stopped_at TEXT NOT NULL DEFAULT '',
    open_requested_at TEXT NOT NULL DEFAULT '',
    shred_due_at TEXT NOT NULL DEFAULT '',
    notifier_health_status TEXT NOT NULL DEFAULT 'unknown' CHECK (notifier_health_status IN ('unknown','ok','error','manual_only')),
    notifier_checked_at TEXT NOT NULL DEFAULT '',
    notifier_error TEXT NOT NULL DEFAULT '',
    policy_sha256 TEXT NOT NULL CHECK (length(policy_sha256) = 64),
    sig_alg TEXT NOT NULL CHECK (sig_alg IN ('ed25519','ecdsa_p256','ml_dsa_65')),
    signer_key_id TEXT NOT NULL CHECK (length(trim(signer_key_id)) > 0),
    signature_b64 TEXT NOT NULL CHECK (length(trim(signature_b64)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

ALTER TABLE circle_resource_binding RENAME TO circle_resource_binding_v111;
CREATE TABLE circle_resource_binding (
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    resource_kind TEXT NOT NULL CHECK (resource_kind IN ('project','session','kb_collection','memory_doc','media_album','goal','archive_stream')),
    resource_id TEXT NOT NULL CHECK (length(trim(resource_id)) > 0),
    circle TEXT NOT NULL CHECK (circle IN ('private_self','spouse_family','team_business','public_legacy')),
    bound_by_version INTEGER NOT NULL CHECK (bound_by_version >= 1),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    PRIMARY KEY (owner_id, resource_kind, resource_id)
);
INSERT INTO circle_resource_binding SELECT * FROM circle_resource_binding_v111;
DROP TABLE circle_resource_binding_v111;
CREATE INDEX circle_resource_binding_circle_idx ON circle_resource_binding(owner_id, circle, resource_kind);
`

const schemaStep172SQL = `
CREATE TABLE constitution_pending_change (
    id                TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    owner_id          TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    base_version      INTEGER NOT NULL CHECK (base_version >= 0),
    proposed_json     TEXT NOT NULL CHECK (json_valid(proposed_json)),
    proposed_sha256   TEXT NOT NULL CHECK (length(proposed_sha256) = 64),
    change_kind       TEXT NOT NULL CHECK (change_kind IN ('loosening')),
    summary           TEXT NOT NULL CHECK (length(trim(summary)) BETWEEN 1 AND 500),
    sig_alg           TEXT NOT NULL CHECK (sig_alg IN ('ed25519','ecdsa_p256','ml_dsa_65')),
    signer_key_id     TEXT NOT NULL CHECK (length(trim(signer_key_id)) > 0),
    signature_b64     TEXT NOT NULL CHECK (length(trim(signature_b64)) > 0),
    effective_at      TEXT NOT NULL CHECK (length(trim(effective_at)) > 0),
    status            TEXT NOT NULL CHECK (status IN ('pending','promoted','cancelled','superseded')),
    cancelled_by      TEXT NOT NULL DEFAULT '',
    cancelled_at      TEXT NOT NULL DEFAULT '',
    promoted_version  INTEGER NOT NULL DEFAULT 0 CHECK (promoted_version >= 0),
    superseded_reason TEXT NOT NULL DEFAULT '',
    created_at        TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at        TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);
CREATE INDEX constitution_pending_owner_eff_idx ON constitution_pending_change(owner_id, status, effective_at);

CREATE TABLE constitution_sentence (
    owner_id              TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    constitution_version  INTEGER NOT NULL CHECK (constitution_version >= 1),
    rule_key              TEXT NOT NULL CHECK (length(trim(rule_key)) BETWEEN 1 AND 128),
    sentence              TEXT NOT NULL CHECK (length(trim(sentence)) BETWEEN 1 AND 500),
    created_at            TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    PRIMARY KEY (owner_id, constitution_version, rule_key)
);
CREATE INDEX constitution_sentence_owner_ver_idx ON constitution_sentence(owner_id, constitution_version);
`

const schemaStep111SQL = `
CREATE TABLE constitution_version (
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    version INTEGER NOT NULL CHECK (version >= 1),
    prev_version_sha256 TEXT NOT NULL DEFAULT '',
    document_json TEXT NOT NULL CHECK (json_valid(document_json)),
    document_sha256 TEXT NOT NULL CHECK (length(document_sha256) = 64),
    sig_alg TEXT NOT NULL CHECK (sig_alg IN ('ed25519','ecdsa_p256','ml_dsa_65')),
    signer_key_id TEXT NOT NULL CHECK (length(trim(signer_key_id)) > 0),
    signature_b64 TEXT NOT NULL CHECK (length(trim(signature_b64)) > 0),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    PRIMARY KEY (owner_id, version)
);

CREATE TABLE constitution_halt_event (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    seq INTEGER NOT NULL CHECK (seq >= 1),
    event_kind TEXT NOT NULL CHECK (event_kind IN ('halt','resume')),
    halt_event_id TEXT NOT NULL DEFAULT '',
    challenge_nonce TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL DEFAULT '',
    sig_alg TEXT NOT NULL DEFAULT '' CHECK (sig_alg IN ('','ed25519','ecdsa_p256','ml_dsa_65')),
    signer_key_id TEXT NOT NULL DEFAULT '',
    signature_b64 TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    UNIQUE (owner_id, seq)
);

CREATE TABLE trust_ladder_state (
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    operation_class TEXT NOT NULL CHECK (length(trim(operation_class)) > 0),
    level TEXT NOT NULL CHECK (level IN ('L0','L1','L2')),
    constitution_version INTEGER NOT NULL DEFAULT 0 CHECK (constitution_version >= 0),
    clean_runs INTEGER NOT NULL DEFAULT 0 CHECK (clean_runs >= 0),
    violation_count INTEGER NOT NULL DEFAULT 0 CHECK (violation_count >= 0),
    promoted_at TEXT NOT NULL DEFAULT '',
    sig_alg TEXT NOT NULL DEFAULT '' CHECK (sig_alg IN ('','ed25519','ecdsa_p256','ml_dsa_65')),
    signer_key_id TEXT NOT NULL DEFAULT '',
    signature_b64 TEXT NOT NULL DEFAULT '',
    last_evaluated_at TEXT NOT NULL CHECK (length(trim(last_evaluated_at)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    PRIMARY KEY (owner_id, operation_class)
);

CREATE TABLE access_circle (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    circle TEXT NOT NULL CHECK (circle IN ('private_self','spouse_family','team_business','public_legacy')),
    member_principal_id TEXT NOT NULL CHECK (length(trim(member_principal_id)) > 0),
    granted_by_version INTEGER NOT NULL CHECK (granted_by_version >= 1),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    UNIQUE (owner_id, circle, member_principal_id)
);

CREATE TABLE circle_resource_binding (
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    resource_kind TEXT NOT NULL CHECK (resource_kind IN ('memory_doc','goal','kb_collection','archive_stream')),
    resource_id TEXT NOT NULL CHECK (length(trim(resource_id)) > 0),
    circle TEXT NOT NULL CHECK (circle IN ('private_self','spouse_family','team_business','public_legacy')),
    bound_by_version INTEGER NOT NULL CHECK (bound_by_version >= 1),
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    PRIMARY KEY (owner_id, resource_kind, resource_id)
);

CREATE TABLE estate_policy (
    owner_id TEXT PRIMARY KEY CHECK (length(trim(owner_id)) > 0),
    constitution_version INTEGER NOT NULL CHECK (constitution_version >= 1),
    threshold_k INTEGER NOT NULL CHECK (threshold_k >= 2),
    total_n INTEGER NOT NULL CHECK (total_n >= threshold_k AND total_n <= 10),
    dead_man_window_days INTEGER NOT NULL DEFAULT 0 CHECK (dead_man_window_days = 0 OR dead_man_window_days >= 14),
    dead_man_state TEXT NOT NULL DEFAULT 'idle' CHECK (dead_man_state IN ('idle','challenge_pending','halted_awaiting_quorum','activated')),
    last_checkin_at TEXT NOT NULL DEFAULT '',
    grace_started_at TEXT NOT NULL DEFAULT '',
    challenge_nonce TEXT NOT NULL DEFAULT '',
    preserve_circles_json TEXT NOT NULL CHECK (json_valid(preserve_circles_json)),
    shred_circles_json TEXT NOT NULL CHECK (json_valid(shred_circles_json)),
    key_check_tag_b64 TEXT NOT NULL CHECK (length(trim(key_check_tag_b64)) > 0),
    post_mortem_simulation TEXT NOT NULL DEFAULT 'forbid' CHECK (post_mortem_simulation IN ('forbid','archive_only')),
    policy_sha256 TEXT NOT NULL CHECK (length(policy_sha256) = 64),
    sig_alg TEXT NOT NULL CHECK (sig_alg IN ('ed25519','ecdsa_p256','ml_dsa_65')),
    signer_key_id TEXT NOT NULL CHECK (length(trim(signer_key_id)) > 0),
    signature_b64 TEXT NOT NULL CHECK (length(trim(signature_b64)) > 0),
    updated_at TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE INDEX constitution_halt_event_owner_seq_idx ON constitution_halt_event(owner_id, seq DESC);
CREATE INDEX access_circle_owner_member_idx ON access_circle(owner_id, member_principal_id);
CREATE INDEX circle_resource_binding_circle_idx ON circle_resource_binding(owner_id, circle, resource_kind);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "constitution",
		Steps: []sqlite.Step{
			{Version: constitutionSchemaStepVersion, SQL: schemaStep111SQL},
			{Version: constitutionSchemaStep172Version, SQL: schemaStep172SQL},
			{Version: estateContinuitySchemaVersion, SQL: estateContinuitySchemaSQL},
		},
	}
}
