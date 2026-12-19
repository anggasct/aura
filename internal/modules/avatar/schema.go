package avatar

import "github.com/anggasct/aura/internal/platform/sqlite"

const avatarSchemaStepVersion = 114

const schemaStep114SQL = `
CREATE TABLE avatar_consent_record (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    subject_type TEXT NOT NULL CHECK (subject_type IN ('self_owner', 'consented_third_party')),
    subject_label TEXT NOT NULL,
    consent_statement_sha256 TEXT NOT NULL,
    owner_device_id TEXT NOT NULL,
    owner_signature_alg TEXT NOT NULL CHECK (owner_signature_alg IN ('ed25519', 'ecdsa_p256')),
    owner_signature_b64 TEXT NOT NULL,
    biometric_verified INTEGER NOT NULL DEFAULT 0 CHECK (biometric_verified IN (0, 1)),
    granted_at TEXT NOT NULL,
    revoked_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX idx_avatar_consent_owner_active
    ON avatar_consent_record(owner_id, revoked_at, granted_at DESC);

CREATE TABLE avatar_persona_profile (
    owner_id TEXT NOT NULL,
    agent_id TEXT NOT NULL,
    preset_id TEXT NOT NULL DEFAULT 'obsidian_orb'
        CHECK (preset_id IN ('obsidian_orb', 'cyan_prism', 'tactical_halo', 'geometric_glyph', 'minimal_waveform', 'custom_stylized', 'none')),
    display_scope TEXT NOT NULL DEFAULT 'talk_and_home'
        CHECK (display_scope IN ('off', 'talk_only', 'talk_and_home')),
    render_quality TEXT NOT NULL DEFAULT 'auto'
        CHECK (render_quality IN ('auto', 'standard', 'minimal')),
    accent_token TEXT NOT NULL DEFAULT 'electric_cyan'
        CHECK (accent_token IN ('electric_cyan', 'obsidian_silver', 'emerald_pulse', 'amber_signal', 'violet_prism')),
    likeness_class TEXT NOT NULL DEFAULT 'synthetic_ai'
        CHECK (likeness_class IN ('synthetic_ai', 'real_person')),
    consent_id TEXT NOT NULL DEFAULT '',
    rig_manifest_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(rig_manifest_json)),
    version INTEGER NOT NULL DEFAULT 1,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (owner_id, agent_id)
);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "avatar",
		Steps: []sqlite.Step{
			{Version: avatarSchemaStepVersion, SQL: schemaStep114SQL},
		},
	}
}
