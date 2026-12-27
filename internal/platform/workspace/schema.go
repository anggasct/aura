package workspace

import (
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const taintStepVersion = 32
const checkpointStepVersion = 100
const projectsStepVersion = 126
const projectSecurityModesStepVersion = 131
const projectApprovalExpiryStepVersion = 151
const checkpointPinStepVersion = 175

const taintStepSQL = `
CREATE TABLE workspace_taint (
    id TEXT PRIMARY KEY,
    scope TEXT NOT NULL CHECK (scope IN ('file','workspace')),
    path TEXT,
    content_sha256 TEXT,
    device INTEGER,
    inode INTEGER,
    source TEXT NOT NULL,
    session_id TEXT,
    recorded_at TEXT NOT NULL,
    CHECK ((scope = 'file' AND path IS NOT NULL AND content_sha256 IS NOT NULL AND device IS NOT NULL AND inode IS NOT NULL)
        OR (scope = 'workspace' AND path IS NULL AND content_sha256 IS NULL AND device IS NULL AND inode IS NULL))
);

CREATE INDEX workspace_taint_path_idx ON workspace_taint(path);
CREATE INDEX workspace_taint_digest_idx ON workspace_taint(content_sha256);
CREATE INDEX workspace_taint_inode_idx ON workspace_taint(device, inode);
`

const checkpointStepSQL = `
CREATE TABLE workspace_checkpoint (
    id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
    turn_id TEXT NOT NULL DEFAULT '' CHECK (length(turn_id) <= 64),
    event_sequence INTEGER NOT NULL CHECK (event_sequence >= 0),
    kind TEXT NOT NULL CHECK (kind IN ('pre_turn', 'pre_rewind', 'pre_harvest')),
    workspace_root TEXT NOT NULL CHECK (length(workspace_root) > 0),
    shadow_repo TEXT NOT NULL CHECK (length(shadow_repo) > 0),
    tree_oid TEXT NOT NULL CHECK (length(tree_oid) = 40),
    git_head_oid TEXT NOT NULL DEFAULT '' CHECK (git_head_oid = '' OR length(git_head_oid) = 40),
    file_count INTEGER NOT NULL DEFAULT 0 CHECK (file_count >= 0),
    byte_size INTEGER NOT NULL DEFAULT 0 CHECK (byte_size >= 0),
    skipped_large_files INTEGER NOT NULL DEFAULT 0 CHECK (skipped_large_files >= 0),
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0, 1)),
    label TEXT NOT NULL DEFAULT '' CHECK (length(label) <= 256),
    created_at TEXT NOT NULL
);

CREATE INDEX workspace_checkpoint_session_idx
    ON workspace_checkpoint(session_id, created_at DESC, id DESC);
CREATE UNIQUE INDEX workspace_checkpoint_pre_turn_uniq
    ON workspace_checkpoint(session_id, turn_id)
    WHERE kind = 'pre_turn' AND turn_id <> '';
`

const projectsStepSQL = `
CREATE TABLE project (
    id                  TEXT PRIMARY KEY CHECK (length(trim(id)) BETWEEN 1 AND 64),
    owner_id            TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    slug                TEXT NOT NULL CHECK (length(trim(slug)) BETWEEN 1 AND 64),
    name                TEXT NOT NULL CHECK (length(trim(name)) BETWEEN 1 AND 120),
    instructions        TEXT NOT NULL DEFAULT '' CHECK (length(instructions) <= 8192),
    default_persona_id  TEXT NOT NULL DEFAULT '' CHECK (length(default_persona_id) <= 64),
    default_model_route TEXT NOT NULL DEFAULT '' CHECK (length(default_model_route) <= 128),
    color               TEXT NOT NULL DEFAULT '' CHECK (color IN ('', 'cobalt', 'emerald', 'amber', 'violet', 'rose', 'slate')),
    icon                TEXT NOT NULL DEFAULT '' CHECK (icon IN ('', 'folder', 'code', 'terminal', 'globe', 'cpu', 'book', 'layers')),
    pinned              INTEGER NOT NULL DEFAULT 0 CHECK (pinned IN (0, 1)),
    archived            INTEGER NOT NULL DEFAULT 0 CHECK (archived IN (0, 1)),
    created_at          TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at          TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    UNIQUE (owner_id, slug)
);

CREATE INDEX project_owner_list_idx
    ON project(owner_id, archived, pinned DESC, updated_at DESC, id ASC);

CREATE TABLE project_folder (
    id                  TEXT PRIMARY KEY CHECK (length(trim(id)) BETWEEN 1 AND 64),
    project_id          TEXT NOT NULL REFERENCES project(id) ON DELETE CASCADE,
    owner_id            TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    alias               TEXT NOT NULL CHECK (length(trim(alias)) BETWEEN 1 AND 64),
    location            TEXT NOT NULL CHECK (location IN ('station', 'node')),
    device_id           TEXT NOT NULL DEFAULT '' CHECK (length(device_id) <= 64),
    root_path           TEXT NOT NULL DEFAULT '' CHECK (length(root_path) <= 1024),
    workspace_alias     TEXT NOT NULL DEFAULT '' CHECK (length(workspace_alias) <= 64),
    read_only           INTEGER NOT NULL DEFAULT 0 CHECK (read_only IN (0, 1)),
    is_primary          INTEGER NOT NULL DEFAULT 0 CHECK (is_primary IN (0, 1)),
    owner_approved      INTEGER NOT NULL DEFAULT 0 CHECK (owner_approved IN (0, 1)),
    root_digest_sha256  TEXT NOT NULL DEFAULT '' CHECK (root_digest_sha256 = '' OR length(root_digest_sha256) = 64),
    approved_at         TEXT NOT NULL DEFAULT '',
    approved_by         TEXT NOT NULL DEFAULT '',
    sort_order          INTEGER NOT NULL DEFAULT 0 CHECK (sort_order >= 0),
    created_at          TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at          TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    UNIQUE (project_id, alias),
    CHECK (
        (location = 'station' AND length(trim(root_path)) > 0 AND device_id = '' AND workspace_alias = '')
        OR
        (location = 'node' AND length(trim(device_id)) > 0 AND length(trim(workspace_alias)) > 0 AND root_path = '')
    )
);

CREATE INDEX project_folder_project_idx
    ON project_folder(project_id, is_primary DESC, sort_order ASC, id ASC);

CREATE UNIQUE INDEX project_folder_primary_uniq
    ON project_folder(project_id)
    WHERE is_primary = 1;

CREATE UNIQUE INDEX project_folder_station_uniq
    ON project_folder(project_id, root_path)
    WHERE location = 'station';

CREATE UNIQUE INDEX project_folder_node_uniq
    ON project_folder(project_id, device_id, workspace_alias)
    WHERE location = 'node';

ALTER TABLE workspace_checkpoint ADD COLUMN project_id TEXT NOT NULL DEFAULT ''
    CHECK (length(project_id) <= 64);

ALTER TABLE workspace_checkpoint ADD COLUMN folder_id TEXT NOT NULL DEFAULT ''
    CHECK (length(folder_id) <= 64);

DROP INDEX IF EXISTS workspace_checkpoint_pre_turn_uniq;

CREATE UNIQUE INDEX workspace_checkpoint_pre_turn_uniq
    ON workspace_checkpoint(session_id, turn_id, folder_id)
    WHERE kind = 'pre_turn' AND turn_id <> '';

CREATE INDEX workspace_checkpoint_project_idx
    ON workspace_checkpoint(project_id, folder_id, created_at DESC, id DESC)
    WHERE project_id <> '';
`

const projectSecurityModesStepSQL = `
ALTER TABLE project ADD COLUMN default_approval_mode TEXT
    CHECK (default_approval_mode IS NULL OR default_approval_mode IN ('strict', 'auto_safe', 'bypass'));

ALTER TABLE project ADD COLUMN default_sandbox_mode TEXT
    CHECK (default_sandbox_mode IS NULL OR default_sandbox_mode IN ('enforce', 'none'));
`

const projectApprovalExpiryStepSQL = `
ALTER TABLE project ADD COLUMN approval_expires_at TEXT
    CHECK (approval_expires_at IS NULL OR length(trim(approval_expires_at)) > 0);
UPDATE project
SET approval_expires_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now', '+24 hours')
WHERE default_approval_mode = 'bypass' AND approval_expires_at IS NULL;
`

const checkpointPinStepSQL = `
ALTER TABLE workspace_checkpoint ADD COLUMN pinned_until TEXT NOT NULL DEFAULT '';
ALTER TABLE workspace_checkpoint ADD COLUMN skipped_symlinks INTEGER NOT NULL DEFAULT 0 CHECK (skipped_symlinks >= 0);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "workspace",
		Steps: []sqlite.Step{
			{Version: taintStepVersion, SQL: taintStepSQL},
			{Version: checkpointStepVersion, SQL: checkpointStepSQL},
			{Version: projectsStepVersion, SQL: projectsStepSQL},
			{Version: projectSecurityModesStepVersion, SQL: projectSecurityModesStepSQL},
			{Version: projectApprovalExpiryStepVersion, SQL: projectApprovalExpiryStepSQL},
			{Version: checkpointPinStepVersion, SQL: checkpointPinStepSQL},
		},
	}
}
