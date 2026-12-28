package imagegen

import "github.com/anggasct/aura/internal/platform/sqlite"

const (
	schemaStepVersion    = 118
	schemaStep188Version = 188
)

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

const schemaStep188SQL = `
CREATE TABLE generated_image_new (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    artifact_id TEXT UNIQUE REFERENCES artifact_ref(id) ON DELETE SET NULL,
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    session_id TEXT REFERENCES session(id) ON DELETE SET NULL,
    project_id TEXT NOT NULL DEFAULT '',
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
    deleted_at TEXT NOT NULL DEFAULT '',
    retired_artifact_id TEXT NOT NULL DEFAULT ''
);

INSERT INTO generated_image_new (
    id, artifact_id, owner_id, session_id, project_id, turn_id, operation,
    provider, protocol, model_definition_id, output_sha256, prompt_sha256, prompt_text,
    mime, width, height, encoded_bytes, params_json, parent_artifact_id, mask_artifact_id,
    reference_artifact_ids_json, c2pa_status, provenance_sig_ed25519, cost_micros,
    reservation_id, created_at, deleted_at
)
SELECT
    gi.id, NULLIF(gi.artifact_id, ''), gi.owner_id, NULLIF(gi.session_id, ''),
    COALESCE(s.project_id, ''), gi.turn_id, gi.operation,
    gi.provider, gi.protocol, gi.model_definition_id, gi.output_sha256, gi.prompt_sha256, gi.prompt_text,
    gi.mime, gi.width, gi.height, gi.encoded_bytes, gi.params_json, gi.parent_artifact_id, gi.mask_artifact_id,
    gi.reference_artifact_ids_json, gi.c2pa_status, gi.provenance_sig_ed25519, gi.cost_micros,
    gi.reservation_id, gi.created_at, gi.deleted_at
FROM generated_image gi
LEFT JOIN session s ON s.id = gi.session_id;

DROP TABLE generated_image;
ALTER TABLE generated_image_new RENAME TO generated_image;

CREATE INDEX generated_image_owner_created_idx ON generated_image(owner_id, deleted_at, created_at DESC, id DESC);
CREATE INDEX generated_image_owner_project_idx ON generated_image(owner_id, project_id, deleted_at, created_at DESC);
CREATE INDEX generated_image_session_created_idx ON generated_image(session_id, deleted_at, created_at DESC);
CREATE INDEX generated_image_parent_idx ON generated_image(parent_artifact_id) WHERE parent_artifact_id <> '';

CREATE VIRTUAL TABLE generated_image_fts USING fts5(
    prompt_text,
    content='generated_image',
    content_rowid='rowid',
    tokenize='unicode61'
);

INSERT INTO generated_image_fts(rowid, prompt_text)
SELECT rowid, prompt_text FROM generated_image WHERE deleted_at = '';

CREATE TRIGGER generated_image_fts_ai AFTER INSERT ON generated_image WHEN NEW.deleted_at = '' BEGIN
    INSERT INTO generated_image_fts(rowid, prompt_text) VALUES (NEW.rowid, NEW.prompt_text);
END;

CREATE TRIGGER generated_image_fts_ad AFTER DELETE ON generated_image WHEN OLD.deleted_at = '' BEGIN
    INSERT INTO generated_image_fts(generated_image_fts, rowid, prompt_text) VALUES('delete', OLD.rowid, OLD.prompt_text);
END;

CREATE TRIGGER generated_image_fts_au_del AFTER UPDATE OF prompt_text, deleted_at ON generated_image WHEN OLD.deleted_at = '' BEGIN
    INSERT INTO generated_image_fts(generated_image_fts, rowid, prompt_text) VALUES('delete', OLD.rowid, OLD.prompt_text);
END;

CREATE TRIGGER generated_image_fts_au_ins AFTER UPDATE OF prompt_text, deleted_at ON generated_image WHEN NEW.deleted_at = '' BEGIN
    INSERT INTO generated_image_fts(rowid, prompt_text) VALUES (NEW.rowid, NEW.prompt_text);
END;

CREATE TRIGGER session_erase_artifacts BEFORE DELETE ON session BEGIN
    DELETE FROM artifact_ref
    WHERE session_id = OLD.id
      AND id NOT IN (
          SELECT artifact_id FROM generated_image WHERE deleted_at = '' AND artifact_id IS NOT NULL
      )
      AND id NOT IN (
          SELECT gone.retired_artifact_id
          FROM generated_image gone
          JOIN generated_image live
            ON live.deleted_at = ''
           AND (live.parent_artifact_id = gone.retired_artifact_id
                OR live.mask_artifact_id = gone.retired_artifact_id
                OR EXISTS (SELECT 1 FROM json_each(live.reference_artifact_ids_json) WHERE value = gone.retired_artifact_id))
          WHERE gone.retired_artifact_id <> ''
      );
END;
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "imagegen",
		SQL:  "",
		Steps: []sqlite.Step{
			{Version: schemaStepVersion, SQL: schemaStep118SQL},
			{Version: schemaStep188Version, SQL: schemaStep188SQL, DisableForeignKeys: true},
		},
	}
}
