package workspace

import (
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const taintStepVersion = 32
const checkpointStepVersion = 100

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

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "workspace",
		Steps: []sqlite.Step{
			{Version: taintStepVersion, SQL: taintStepSQL},
			{Version: checkpointStepVersion, SQL: checkpointStepSQL},
		},
	}
}
