package nodes

import "github.com/anggasct/aura/internal/platform/sqlite"

const (
	schemaStepVersion         = 94
	meetingCaptureStepVersion = 115
	remoteExecStepVersion     = 124
	visionGrounderStepVersion = 137
)

const schemaStep94SQL = `
CREATE TABLE device_node (
    device_id                  TEXT PRIMARY KEY REFERENCES app_device(id) ON DELETE CASCADE,
    owner_id                   TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    protocol_version           TEXT NOT NULL DEFAULT 'node.v1' CHECK (protocol_version = 'node.v1'),
    node_class                 TEXT NOT NULL CHECK (node_class IN ('mobile', 'desktop', 'wearable', 'spatial_ar', 'smart_home', 'embodied_robot')),
    os_platform                TEXT NOT NULL CHECK (os_platform IN ('ios', 'android', 'macos', 'linux', 'windows')),
    os_version                 TEXT NOT NULL DEFAULT '',
    app_version                TEXT NOT NULL DEFAULT '',
    capabilities_manifest_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(capabilities_manifest_json)),
    capabilities_sha256        TEXT NOT NULL DEFAULT '' CHECK (capabilities_sha256 = '' OR length(capabilities_sha256) = 64),
    actions_sha256             TEXT NOT NULL DEFAULT '' CHECK (actions_sha256 = '' OR length(actions_sha256) = 64),
    edge_features_json         TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(edge_features_json)),
    app_foreground             INTEGER NOT NULL DEFAULT 0 CHECK (app_foreground IN (0, 1)),
    active_surface_at          TEXT NOT NULL DEFAULT '',
    online                     INTEGER NOT NULL DEFAULT 0 CHECK (online IN (0, 1)),
    last_hello_at              TEXT NOT NULL DEFAULT '',
    created_at                 TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    updated_at                 TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE INDEX device_node_owner_online_idx
    ON device_node(owner_id, online, app_foreground);

CREATE TABLE device_node_capability (
    device_id          TEXT NOT NULL REFERENCES device_node(device_id) ON DELETE CASCADE,
    capability_id      TEXT NOT NULL CHECK (capability_id IN (
        'camera.capture', 'screen.snapshot', 'location.current', 'location.places',
        'notifications.relay', 'contacts.search', 'calendar.read', 'calendar.write',
        'messages.search', 'messages.send', 'calls.search', 'health.summary',
        'commands.device', 'commands.desktop_action'
    )),
    os_supported       INTEGER NOT NULL DEFAULT 0 CHECK (os_supported IN (0, 1)),
    os_permission      TEXT NOT NULL DEFAULT 'unknown' CHECK (os_permission IN ('unknown', 'granted', 'denied', 'restricted', 'revoked')),
    owner_enabled      INTEGER NOT NULL DEFAULT 0 CHECK (owner_enabled IN (0, 1)),
    policy             TEXT NOT NULL CHECK (policy IN ('ask_each_time', 'while_in_use', 'allowed')),
    hazard_class       TEXT NOT NULL CHECK (hazard_class IN ('informational', 'reversible_env', 'security_critical', 'physical_irreversible')),
    config_json        TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(config_json)),
    manifest_sha256    TEXT NOT NULL DEFAULT '' CHECK (manifest_sha256 = '' OR length(manifest_sha256) = 64),
    approved_at        TEXT NOT NULL DEFAULT '',
    approved_by        TEXT NOT NULL DEFAULT '',
    approval_token_id  TEXT NOT NULL DEFAULT '',
    updated_at         TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    PRIMARY KEY (device_id, capability_id),
    CHECK (NOT (capability_id = 'messages.send' AND policy <> 'ask_each_time'))
);

CREATE INDEX device_node_capability_active_idx
    ON device_node_capability(capability_id, owner_enabled, os_permission);

CREATE TABLE device_node_enable_request (
    id                    TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    device_id             TEXT NOT NULL REFERENCES device_node(device_id) ON DELETE CASCADE,
    capability_id         TEXT NOT NULL CHECK (length(trim(capability_id)) > 0),
    requested_policy      TEXT NOT NULL CHECK (requested_policy IN ('ask_each_time', 'while_in_use', 'allowed')),
    requested_config_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(requested_config_json)),
    manifest_sha256       TEXT NOT NULL DEFAULT '' CHECK (manifest_sha256 = '' OR length(manifest_sha256) = 64),
    approval_token_id     TEXT NOT NULL DEFAULT '',
    state                 TEXT NOT NULL CHECK (state IN ('pending', 'approved', 'rejected', 'expired')),
    requested_by          TEXT NOT NULL CHECK (length(trim(requested_by)) > 0),
    expires_at            TEXT NOT NULL CHECK (length(trim(expires_at)) > 0),
    created_at            TEXT NOT NULL CHECK (length(trim(created_at)) > 0),
    decided_at            TEXT NOT NULL DEFAULT ''
);

CREATE INDEX device_node_enable_request_state_idx
    ON device_node_enable_request(state, expires_at);

CREATE TABLE device_node_usage_log (
    id                TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    owner_id          TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    device_id         TEXT NOT NULL REFERENCES device_node(device_id) ON DELETE CASCADE,
    capability_id     TEXT NOT NULL CHECK (length(trim(capability_id)) > 0),
    action            TEXT NOT NULL CHECK (length(trim(action)) > 0),
    intent_id         TEXT NOT NULL DEFAULT '',
    session_id        TEXT NOT NULL DEFAULT '',
    turn_id           TEXT NOT NULL DEFAULT '',
    persona_id        TEXT NOT NULL DEFAULT '',
    status            TEXT NOT NULL CHECK (status IN ('dispatched', 'succeeded', 'denied', 'timed_out', 'device_offline', 'unknown', 'failed')),
    visible_indicator INTEGER NOT NULL DEFAULT 0 CHECK (visible_indicator IN (0, 1)),
    tainted_output    INTEGER NOT NULL DEFAULT 0 CHECK (tainted_output IN (0, 1)),
    summary_redacted  TEXT NOT NULL DEFAULT '' CHECK (length(summary_redacted) <= 240),
    artifact_id       TEXT NOT NULL DEFAULT '',
    requested_at      TEXT NOT NULL CHECK (length(trim(requested_at)) > 0),
    completed_at      TEXT NOT NULL DEFAULT ''
);

CREATE INDEX device_node_usage_log_owner_time_idx
    ON device_node_usage_log(owner_id, requested_at DESC, id DESC);

CREATE INDEX device_node_usage_log_device_time_idx
    ON device_node_usage_log(device_id, requested_at DESC, id DESC);

CREATE TABLE device_node_event (
    id                    TEXT PRIMARY KEY CHECK (length(trim(id)) > 0),
    owner_id              TEXT NOT NULL CHECK (length(trim(owner_id)) > 0),
    device_id             TEXT NOT NULL REFERENCES device_node(device_id) ON DELETE CASCADE,
    event_kind            TEXT NOT NULL CHECK (event_kind IN ('location.arrive', 'location.leave', 'notification.relayed', 'device.state', 'desktop.action_event', 'device.edge_triage_result')),
    dedupe_key            TEXT NOT NULL CHECK (length(trim(dedupe_key)) > 0 AND length(dedupe_key) <= 128),
    occurred_at           TEXT NOT NULL CHECK (length(trim(occurred_at)) > 0),
    received_at           TEXT NOT NULL CHECK (length(trim(received_at)) > 0),
    payload_json          TEXT NOT NULL CHECK (json_valid(payload_json) AND length(CAST(payload_json AS BLOB)) <= 16384),
    payload_sha256        TEXT NOT NULL CHECK (length(payload_sha256) = 64),
    untrusted             INTEGER NOT NULL DEFAULT 1 CHECK (untrusted = 1),
    consumed_proactive_at TEXT NOT NULL DEFAULT '',
    expires_at            TEXT NOT NULL CHECK (length(trim(expires_at)) > 0),
    UNIQUE (device_id, dedupe_key)
);

CREATE INDEX device_node_event_unconsumed_idx
    ON device_node_event(owner_id, consumed_proactive_at, occurred_at ASC)
    WHERE consumed_proactive_at = '';

CREATE INDEX device_node_event_expires_idx
    ON device_node_event(expires_at);
`

const schemaStep115SQL = `
CREATE TABLE device_node_capability_new (
    device_id          TEXT NOT NULL REFERENCES device_node(device_id) ON DELETE CASCADE,
    capability_id      TEXT NOT NULL CHECK (capability_id IN (
        'camera.capture', 'screen.snapshot', 'location.current', 'location.places',
        'notifications.relay', 'contacts.search', 'calendar.read', 'calendar.write',
        'messages.search', 'messages.send', 'calls.search', 'health.summary',
        'commands.device', 'commands.desktop_action', 'audio.meeting_capture'
    )),
    os_supported       INTEGER NOT NULL DEFAULT 0 CHECK (os_supported IN (0, 1)),
    os_permission      TEXT NOT NULL DEFAULT 'unknown' CHECK (os_permission IN ('unknown', 'granted', 'denied', 'restricted', 'revoked')),
    owner_enabled      INTEGER NOT NULL DEFAULT 0 CHECK (owner_enabled IN (0, 1)),
    policy             TEXT NOT NULL CHECK (policy IN ('ask_each_time', 'while_in_use', 'allowed')),
    hazard_class       TEXT NOT NULL CHECK (hazard_class IN ('informational', 'reversible_env', 'security_critical', 'physical_irreversible')),
    config_json        TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(config_json)),
    manifest_sha256    TEXT NOT NULL DEFAULT '' CHECK (manifest_sha256 = '' OR length(manifest_sha256) = 64),
    approved_at        TEXT NOT NULL DEFAULT '',
    approved_by        TEXT NOT NULL DEFAULT '',
    approval_token_id  TEXT NOT NULL DEFAULT '',
    updated_at         TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    PRIMARY KEY (device_id, capability_id),
    CHECK (NOT (capability_id = 'messages.send' AND policy <> 'ask_each_time')),
    CHECK (NOT (capability_id = 'audio.meeting_capture' AND policy = 'allowed'))
);

INSERT INTO device_node_capability_new (
    device_id, capability_id, os_supported, os_permission, owner_enabled,
    policy, hazard_class, config_json, manifest_sha256, approved_at,
    approved_by, approval_token_id, updated_at
)
SELECT
    device_id, capability_id, os_supported, os_permission, owner_enabled,
    policy, hazard_class, config_json, manifest_sha256, approved_at,
    approved_by, approval_token_id, updated_at
FROM device_node_capability;

DROP TABLE device_node_capability;
ALTER TABLE device_node_capability_new RENAME TO device_node_capability;

CREATE INDEX device_node_capability_active_idx
    ON device_node_capability(capability_id, owner_enabled, os_permission);
`

const schemaStep124SQL = `
ALTER TABLE device_node ADD COLUMN device_role TEXT NOT NULL DEFAULT 'companion'
    CHECK (device_role IN ('companion', 'executor', 'standalone'));
ALTER TABLE device_node ADD COLUMN remote_exec_enabled INTEGER NOT NULL DEFAULT 0
    CHECK (remote_exec_enabled IN (0, 1));
ALTER TABLE device_node ADD COLUMN execution_profile_json TEXT NOT NULL DEFAULT '{}'
    CHECK (json_valid(execution_profile_json));
ALTER TABLE device_node ADD COLUMN execution_manifest_sha256 TEXT NOT NULL DEFAULT ''
    CHECK (execution_manifest_sha256 = '' OR length(execution_manifest_sha256) = 64);
ALTER TABLE device_node ADD COLUMN panic_halted INTEGER NOT NULL DEFAULT 0
    CHECK (panic_halted IN (0, 1));
ALTER TABLE device_node ADD COLUMN lease_expires_at TEXT NOT NULL DEFAULT '';
ALTER TABLE device_node ADD COLUMN last_heartbeat_at TEXT NOT NULL DEFAULT '';
ALTER TABLE device_node ADD COLUMN mesh_node_id TEXT NOT NULL DEFAULT '';

CREATE INDEX device_node_remote_exec_idx
    ON device_node(owner_id, remote_exec_enabled, online, panic_halted);

CREATE TABLE device_node_capability_v124 (
    device_id          TEXT NOT NULL REFERENCES device_node(device_id) ON DELETE CASCADE,
    capability_id      TEXT NOT NULL CHECK (capability_id IN (
        'camera.capture', 'screen.snapshot', 'location.current', 'location.places',
        'notifications.relay', 'contacts.search', 'calendar.read', 'calendar.write',
        'messages.search', 'messages.send', 'calls.search', 'health.summary',
        'commands.device', 'commands.desktop_action', 'audio.meeting_capture',
        'remote.workspace_read', 'remote.workspace_write', 'remote.exec', 'remote.browser_desktop'
    )),
    os_supported       INTEGER NOT NULL DEFAULT 0 CHECK (os_supported IN (0, 1)),
    os_permission      TEXT NOT NULL DEFAULT 'unknown' CHECK (os_permission IN ('unknown', 'granted', 'denied', 'restricted', 'revoked')),
    owner_enabled      INTEGER NOT NULL DEFAULT 0 CHECK (owner_enabled IN (0, 1)),
    policy             TEXT NOT NULL CHECK (policy IN ('ask_each_time', 'while_in_use', 'allowed')),
    hazard_class       TEXT NOT NULL CHECK (hazard_class IN ('informational', 'reversible_env', 'security_critical', 'physical_irreversible')),
    config_json        TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(config_json)),
    manifest_sha256    TEXT NOT NULL DEFAULT '' CHECK (manifest_sha256 = '' OR length(manifest_sha256) = 64),
    approved_at        TEXT NOT NULL DEFAULT '',
    approved_by        TEXT NOT NULL DEFAULT '',
    approval_token_id  TEXT NOT NULL DEFAULT '',
    updated_at         TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    PRIMARY KEY (device_id, capability_id),
    CHECK (NOT (capability_id = 'messages.send' AND policy <> 'ask_each_time')),
    CHECK (NOT (capability_id = 'audio.meeting_capture' AND policy = 'allowed')),
    CHECK (NOT (capability_id = 'remote.browser_desktop' AND policy = 'allowed'))
);

INSERT INTO device_node_capability_v124 (
    device_id, capability_id, os_supported, os_permission, owner_enabled,
    policy, hazard_class, config_json, manifest_sha256, approved_at,
    approved_by, approval_token_id, updated_at
)
SELECT
    device_id, capability_id, os_supported, os_permission, owner_enabled,
    policy, hazard_class, config_json, manifest_sha256, approved_at,
    approved_by, approval_token_id, updated_at
FROM device_node_capability;

DROP TABLE device_node_capability;
ALTER TABLE device_node_capability_v124 RENAME TO device_node_capability;

CREATE INDEX device_node_capability_active_idx
    ON device_node_capability(capability_id, owner_enabled, os_permission);

CREATE TABLE device_node_workspace (
    device_id          TEXT NOT NULL REFERENCES device_node(device_id) ON DELETE CASCADE,
    workspace_alias    TEXT NOT NULL CHECK (length(trim(workspace_alias)) > 0 AND length(workspace_alias) <= 64),
    label              TEXT NOT NULL CHECK (length(trim(label)) > 0 AND length(label) <= 120),
    root_path          TEXT NOT NULL CHECK (length(trim(root_path)) > 0 AND length(root_path) <= 1024),
    read_only          INTEGER NOT NULL DEFAULT 0 CHECK (read_only IN (0, 1)),
    sandbox_posture    TEXT NOT NULL CHECK (sandbox_posture IN ('linux_landlock', 'host_os_core')),
    owner_enabled      INTEGER NOT NULL DEFAULT 0 CHECK (owner_enabled IN (0, 1)),
    manifest_sha256    TEXT NOT NULL DEFAULT '' CHECK (manifest_sha256 = '' OR length(manifest_sha256) = 64),
    approved_at        TEXT NOT NULL DEFAULT '',
    approved_by        TEXT NOT NULL DEFAULT '',
    approval_token_id  TEXT NOT NULL DEFAULT '',
    updated_at         TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    PRIMARY KEY (device_id, workspace_alias)
);

CREATE INDEX device_node_workspace_enabled_idx
    ON device_node_workspace(device_id, owner_enabled);
`

const schemaStep137SQL = `
CREATE TABLE device_node_capability_v137 (
    device_id          TEXT NOT NULL REFERENCES device_node(device_id) ON DELETE CASCADE,
    capability_id      TEXT NOT NULL CHECK (capability_id IN (
        'camera.capture', 'screen.snapshot', 'location.current', 'location.places',
        'notifications.relay', 'contacts.search', 'calendar.read', 'calendar.write',
        'messages.search', 'messages.send', 'calls.search', 'health.summary',
        'commands.device', 'commands.desktop_action', 'audio.meeting_capture',
        'remote.workspace_read', 'remote.workspace_write', 'remote.exec', 'remote.browser_desktop',
        'vision.grounder'
    )),
    os_supported       INTEGER NOT NULL DEFAULT 0 CHECK (os_supported IN (0, 1)),
    os_permission      TEXT NOT NULL DEFAULT 'unknown' CHECK (os_permission IN ('unknown', 'granted', 'denied', 'restricted', 'revoked')),
    owner_enabled      INTEGER NOT NULL DEFAULT 0 CHECK (owner_enabled IN (0, 1)),
    policy             TEXT NOT NULL CHECK (policy IN ('ask_each_time', 'while_in_use', 'allowed')),
    hazard_class       TEXT NOT NULL CHECK (hazard_class IN ('informational', 'reversible_env', 'security_critical', 'physical_irreversible')),
    config_json        TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(config_json)),
    manifest_sha256    TEXT NOT NULL DEFAULT '' CHECK (manifest_sha256 = '' OR length(manifest_sha256) = 64),
    approved_at        TEXT NOT NULL DEFAULT '',
    approved_by        TEXT NOT NULL DEFAULT '',
    approval_token_id  TEXT NOT NULL DEFAULT '',
    updated_at         TEXT NOT NULL CHECK (length(trim(updated_at)) > 0),
    PRIMARY KEY (device_id, capability_id),
    CHECK (NOT (capability_id = 'messages.send' AND policy <> 'ask_each_time')),
    CHECK (NOT (capability_id = 'audio.meeting_capture' AND policy = 'allowed')),
    CHECK (NOT (capability_id = 'remote.browser_desktop' AND policy = 'allowed'))
);

INSERT INTO device_node_capability_v137 (
    device_id, capability_id, os_supported, os_permission, owner_enabled,
    policy, hazard_class, config_json, manifest_sha256, approved_at,
    approved_by, approval_token_id, updated_at
)
SELECT
    device_id, capability_id, os_supported, os_permission, owner_enabled,
    policy, hazard_class, config_json, manifest_sha256, approved_at,
    approved_by, approval_token_id, updated_at
FROM device_node_capability;

DROP TABLE device_node_capability;
ALTER TABLE device_node_capability_v137 RENAME TO device_node_capability;

CREATE INDEX device_node_capability_active_idx
    ON device_node_capability(capability_id, owner_enabled, os_permission);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "nodes",
		Steps: []sqlite.Step{
			{Version: schemaStepVersion, SQL: schemaStep94SQL},
			{Version: meetingCaptureStepVersion, SQL: schemaStep115SQL, DisableForeignKeys: true},
			{Version: remoteExecStepVersion, SQL: schemaStep124SQL, DisableForeignKeys: true},
			{Version: visionGrounderStepVersion, SQL: schemaStep137SQL, DisableForeignKeys: true},
		},
	}
}
