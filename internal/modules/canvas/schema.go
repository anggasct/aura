package canvas

import "github.com/anggasct/aura/internal/platform/sqlite"

const (
	canvasSchemaStepVersion          = 83
	canvasA2UISchemaStepVersion      = 110
	canvasSavedViewsStepVersion      = 185
	canvasMigratePinsStepVersion     = 189
	smarthomeExcludedCanvasPanelID   = "pnl_smarthome_status"
	migratedPinnedPanelTaintSource   = "migrated pinned panel"
	defaultViewMonthlyBudgetMicros   = 2000000
	highCostViewMonthlyThreshold     = 5000000
	maxSubdailySavedViewsPerOwner    = 5
	serverMCPBridgeRateLimitPerMin   = 5
	serverMCPBridgeRateWindowSeconds = 60
)

const schemaStep83SQL = `
CREATE TABLE canvas_panel (
    id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    session_id TEXT NOT NULL DEFAULT '',
    agent_id TEXT NOT NULL DEFAULT 'main',
    kind TEXT NOT NULL,
    title TEXT NOT NULL,
    subtitle TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    pinned INTEGER NOT NULL DEFAULT 0,
    version INTEGER NOT NULL DEFAULT 1,
    components_json TEXT NOT NULL CHECK (json_valid(components_json)),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    dismissed_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX idx_canvas_panel_owner_session_status
    ON canvas_panel(owner_id, session_id, status, pinned DESC, updated_at DESC);
`

const schemaStep110SQL = `
ALTER TABLE canvas_panel ADD COLUMN schema_version TEXT NOT NULL DEFAULT 'legacy'
    CHECK (schema_version IN ('legacy', 'a2ui.v1', 'mcp_app.v1'));
ALTER TABLE canvas_panel ADD COLUMN blueprint_json TEXT NOT NULL DEFAULT '{}'
    CHECK (json_valid(blueprint_json));
ALTER TABLE canvas_panel ADD COLUMN tainted INTEGER NOT NULL DEFAULT 0
    CHECK (tainted IN (0, 1));
ALTER TABLE canvas_panel ADD COLUMN mcp_server TEXT NOT NULL DEFAULT '';
ALTER TABLE canvas_panel ADD COLUMN resource_uri TEXT NOT NULL DEFAULT '';

CREATE TABLE canvas_interaction (
    id TEXT PRIMARY KEY,
    panel_id TEXT NOT NULL REFERENCES canvas_panel(id) ON DELETE CASCADE,
    owner_id TEXT NOT NULL,
    panel_version INTEGER NOT NULL CHECK (panel_version >= 1),
    action_id TEXT NOT NULL,
    idempotency_key TEXT NOT NULL DEFAULT '',
    request_digest TEXT NOT NULL DEFAULT '',
    payload_json TEXT NOT NULL CHECK (json_valid(payload_json)),
    result_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(result_json)),
    tainted INTEGER NOT NULL CHECK (tainted IN (0, 1)),
    taint_source TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE INDEX idx_canvas_interaction_panel_created
    ON canvas_interaction(panel_id, created_at DESC);

CREATE UNIQUE INDEX idx_canvas_interaction_owner_idempotency
    ON canvas_interaction(owner_id, idempotency_key)
    WHERE idempotency_key <> '';
`

const schemaStep185SQL = `
CREATE TABLE saved_view (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    title TEXT NOT NULL CHECK (length(trim(title)) > 0),
    subtitle TEXT NOT NULL DEFAULT '',
    schema_version TEXT NOT NULL CHECK (schema_version IN ('a2ui.v1', 'mcp_app.v1')),
    current_version INTEGER NOT NULL DEFAULT 1 CHECK (current_version >= 1),
    project_id TEXT NOT NULL DEFAULT '',
    origin_session_id TEXT REFERENCES session(id) ON DELETE SET NULL,
    source_label TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL DEFAULT 'active'
        CHECK (state IN ('active', 'updating', 'paused_budget', 'needs_check', 'error')),
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0, 1)),
    taint_source TEXT NOT NULL DEFAULT ''
        CHECK ((tainted = 0 AND taint_source = '') OR (tainted = 1 AND length(taint_source) BETWEEN 1 AND 120)),
    recipe_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(recipe_json)),
    pending_proposal_json TEXT NOT NULL DEFAULT ''
        CHECK (pending_proposal_json = '' OR json_valid(pending_proposal_json)),
    pending_proposal_summary TEXT NOT NULL DEFAULT '',
    mcp_server TEXT NOT NULL DEFAULT '',
    resource_uri TEXT NOT NULL DEFAULT '',
    mcp_consented_at TEXT NOT NULL DEFAULT '',
    mcp_last_snapshot_html TEXT NOT NULL DEFAULT '',
    updating_occurrence_id TEXT NOT NULL DEFAULT '',
    max_monthly_cost_micros INTEGER NOT NULL DEFAULT 2000000 CHECK (max_monthly_cost_micros > 0),
    consecutive_failures INTEGER NOT NULL DEFAULT 0 CHECK (consecutive_failures >= 0),
    last_error_code TEXT NOT NULL DEFAULT '',
    last_error_message TEXT NOT NULL DEFAULT '',
    last_refreshed_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX idx_saved_view_owner_updated
    ON saved_view(owner_id, updated_at DESC, id DESC);
CREATE INDEX idx_saved_view_owner_project
    ON saved_view(owner_id, project_id, updated_at DESC);

CREATE TABLE saved_view_version (
    id TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    view_id TEXT NOT NULL REFERENCES saved_view(id) ON DELETE CASCADE,
    version INTEGER NOT NULL CHECK (version >= 1),
    blueprint_json TEXT NOT NULL CHECK (json_valid(blueprint_json)),
    structural_skeleton_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(structural_skeleton_json)),
    summary TEXT NOT NULL DEFAULT '',
    source_kind TEXT NOT NULL CHECK (source_kind IN ('keep', 'renew', 'change', 'proposal_accept', 'restore', 'migrated_pin')),
    tainted INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0, 1)),
    taint_source TEXT NOT NULL DEFAULT '',
    cost_micros INTEGER NOT NULL DEFAULT 0 CHECK (cost_micros >= 0),
    created_at TEXT NOT NULL,
    UNIQUE (view_id, version)
);

CREATE INDEX idx_saved_view_version_view
    ON saved_view_version(view_id, version DESC);

CREATE TABLE saved_view_form_draft (
    view_id TEXT NOT NULL REFERENCES saved_view(id) ON DELETE CASCADE,
    owner_id TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    form_action_id TEXT NOT NULL CHECK (length(trim(form_action_id)) > 0),
    base_version INTEGER NOT NULL CHECK (base_version >= 1),
    values_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(values_json)),
    updated_at TEXT NOT NULL,
    PRIMARY KEY (view_id, owner_id, form_action_id)
);

CREATE TABLE saved_view_run (
    occurrence_id TEXT PRIMARY KEY CHECK (length(trim(occurrence_id)) > 0),
    view_id TEXT NOT NULL REFERENCES saved_view(id) ON DELETE CASCADE,
    cost_micros INTEGER NOT NULL DEFAULT 0 CHECK (cost_micros >= 0),
    created_at TEXT NOT NULL
);

CREATE INDEX saved_view_run_view_idx ON saved_view_run(view_id, created_at);
`

const schemaStep189SQL = `
INSERT OR IGNORE INTO saved_view (
    id, owner_id, title, subtitle, schema_version, current_version,
    project_id, origin_session_id, source_label, state, tainted, taint_source,
    recipe_json, pending_proposal_json, pending_proposal_summary,
    mcp_server, resource_uri, mcp_consented_at, mcp_last_snapshot_html,
    updating_occurrence_id, max_monthly_cost_micros, consecutive_failures,
    last_error_code, last_error_message, last_refreshed_at, created_at, updated_at
)
SELECT
    'sv_' || cp.id,
    cp.owner_id,
    CASE WHEN length(trim(cp.title)) > 0 THEN trim(cp.title) ELSE 'Saved view' END,
    cp.subtitle,
    CASE WHEN cp.schema_version = 'mcp_app.v1' THEN 'mcp_app.v1' ELSE 'a2ui.v1' END,
    1,
    '',
    (SELECT s.id FROM session s WHERE s.id = trim(cp.session_id)),
    CASE WHEN cp.mcp_server <> '' THEN cp.mcp_server ELSE 'Pinned view' END,
    CASE WHEN cp.tainted = 1 OR cp.schema_version = 'mcp_app.v1' THEN 'needs_check' ELSE 'active' END,
    CASE WHEN cp.tainted = 1 OR cp.schema_version = 'mcp_app.v1' THEN 1 ELSE 0 END,
    CASE WHEN cp.tainted = 1 OR cp.schema_version = 'mcp_app.v1' THEN '` + migratedPinnedPanelTaintSource + `' ELSE '' END,
    '{}',
    '',
    '',
    cp.mcp_server,
    cp.resource_uri,
    '',
    '',
    '',
    2000000,
    0,
    '',
    '',
    cp.updated_at,
    cp.created_at,
    cp.updated_at
FROM canvas_panel cp
WHERE cp.pinned = 1
  AND cp.status <> 'dismissed'
  AND cp.id <> '` + smarthomeExcludedCanvasPanelID + `';

INSERT OR IGNORE INTO saved_view_version (
    id, view_id, version, blueprint_json, structural_skeleton_json,
    summary, source_kind, tainted, taint_source, cost_micros, created_at
)
SELECT
    'svv_' || cp.id || '_1',
    'sv_' || cp.id,
    1,
    CASE
        WHEN cp.schema_version = 'legacy' THEN json_object('schema_version', 'legacy', 'components', json(cp.components_json))
        ELSE cp.blueprint_json
    END,
    '{}',
    'Migrated pinned panel',
    'migrated_pin',
    CASE WHEN cp.tainted = 1 OR cp.schema_version = 'mcp_app.v1' THEN 1 ELSE 0 END,
    CASE WHEN cp.tainted = 1 OR cp.schema_version = 'mcp_app.v1' THEN '` + migratedPinnedPanelTaintSource + `' ELSE '' END,
    0,
    cp.updated_at
FROM canvas_panel cp
WHERE cp.pinned = 1
  AND cp.status <> 'dismissed'
  AND cp.id <> '` + smarthomeExcludedCanvasPanelID + `';

UPDATE canvas_panel
SET pinned = 0
WHERE pinned = 1
  AND status <> 'dismissed'
  AND id <> '` + smarthomeExcludedCanvasPanelID + `';
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "canvas",
		Steps: []sqlite.Step{
			{Version: canvasSchemaStepVersion, SQL: schemaStep83SQL},
			{Version: canvasA2UISchemaStepVersion, SQL: schemaStep110SQL},
			{Version: canvasSavedViewsStepVersion, SQL: schemaStep185SQL},
			{Version: canvasMigratePinsStepVersion, SQL: schemaStep189SQL},
		},
	}
}
