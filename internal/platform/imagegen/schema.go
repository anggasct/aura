package imagegen

import "github.com/anggasct/aura/internal/platform/sqlite"

const schemaStepVersion = 118

const schemaStep118SQL = `
CREATE TABLE generated_image (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    artifact_id TEXT NOT NULL UNIQUE REFERENCES artifact_ref(id) ON DELETE CASCADE,
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
    turn_id TEXT NOT NULL DEFAULT '',
    operation TEXT NOT NULL CHECK (operation IN ('generate', 'edit')),
    provider TEXT NOT NULL CHECK (length(trim(provider)) > 0),
    protocol TEXT NOT NULL CHECK (protocol IN ('gemini_imagen', 'openai_images', 'openai_compat_images', 'comfyui')),
    model_definition_id TEXT NOT NULL CHECK (length(trim(model_definition_id)) > 0),
    output_sha256 TEXT NOT NULL CHECK (length(output_sha256) = 71 AND output_sha256 LIKE 'sha256:%'),
    prompt_sha256 TEXT NOT NULL CHECK (length(prompt_sha256) = 71 AND prompt_sha256 LIKE 'sha256:%'),
    prompt_text TEXT NOT NULL DEFAULT '',
    mime TEXT NOT NULL CHECK (mime IN ('image/png', 'image/jpeg', 'image/webp')),
    width INTEGER NOT NULL CHECK (width > 0),
    height INTEGER NOT NULL CHECK (height > 0),
    encoded_bytes INTEGER NOT NULL CHECK (encoded_bytes > 0),
    params_json TEXT NOT NULL CHECK (json_valid(params_json)),
    parent_artifact_id TEXT NOT NULL DEFAULT '',
    mask_artifact_id TEXT NOT NULL DEFAULT '',
    reference_artifact_ids_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(reference_artifact_ids_json)),
    c2pa_status TEXT NOT NULL CHECK (c2pa_status IN ('provider_present', 'aura_signed_only')),
    provenance_sig_ed25519 TEXT NOT NULL CHECK (length(trim(provenance_sig_ed25519)) > 0),
    cost_micros INTEGER NOT NULL CHECK (cost_micros >= 0),
    reservation_id TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    deleted_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX generated_image_owner_created_idx
    ON generated_image(owner_id, deleted_at, created_at DESC, id DESC);
CREATE INDEX generated_image_session_created_idx
    ON generated_image(session_id, deleted_at, created_at DESC);
CREATE INDEX generated_image_parent_idx
    ON generated_image(parent_artifact_id) WHERE parent_artifact_id <> '';
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "imagegen",
		SQL:  "",
		Steps: []sqlite.Step{
			{Version: schemaStepVersion, SQL: schemaStep118SQL},
		},
	}
}
