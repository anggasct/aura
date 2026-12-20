package diagnostics

import "github.com/anggasct/aura/internal/platform/sqlite"

const schemaStepVersion = 128

const schemaStepSQL = `
CREATE TABLE client_error_group (
    id                  TEXT PRIMARY KEY CHECK (length(trim(id)) BETWEEN 1 AND 64),
    fingerprint         TEXT NOT NULL UNIQUE CHECK (length(fingerprint) = 64),
    client_platform     TEXT NOT NULL CHECK (client_platform IN ('web', 'desktop', 'android', 'ios')),
    kind                TEXT NOT NULL CHECK (kind IN (
                            'uncaught_exception',
                            'render_crash',
                            'api_error',
                            'operation_error',
                            'ws_error',
                            'rust_panic'
                        )),
    severity            TEXT NOT NULL CHECK (severity IN ('warn', 'error', 'fatal')),
    status              TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'resolved', 'ignored')),
    title               TEXT NOT NULL CHECK (length(trim(title)) BETWEEN 1 AND 240),
    component           TEXT NOT NULL DEFAULT '' CHECK (length(component) <= 128),
    error_code          TEXT NOT NULL DEFAULT '' CHECK (length(error_code) <= 64),
    route_or_screen     TEXT NOT NULL DEFAULT '' CHECK (length(route_or_screen) <= 160),
    sample_message      TEXT NOT NULL DEFAULT '' CHECK (length(sample_message) <= 1024),
    sample_stack        TEXT NOT NULL DEFAULT '' CHECK (length(sample_stack) <= 8192),
    sample_app_version  TEXT NOT NULL DEFAULT '' CHECK (length(sample_app_version) <= 64),
    occurrence_count    INTEGER NOT NULL DEFAULT 1 CHECK (occurrence_count >= 1),
    affected_devices    INTEGER NOT NULL DEFAULT 1 CHECK (affected_devices >= 0),
    last_device_id      TEXT NOT NULL DEFAULT '' CHECK (length(last_device_id) <= 64),
    limitation_entry_id TEXT NOT NULL DEFAULT '' CHECK (length(limitation_entry_id) <= 64),
    first_seen_at       TEXT NOT NULL CHECK (length(trim(first_seen_at)) > 0),
    last_seen_at        TEXT NOT NULL CHECK (length(trim(last_seen_at)) > 0),
    resolved_at         TEXT NOT NULL DEFAULT '',
    updated_at          TEXT NOT NULL CHECK (length(trim(updated_at)) > 0)
);

CREATE INDEX client_error_group_status_seen_idx
    ON client_error_group(status, last_seen_at DESC, id DESC);

CREATE INDEX client_error_group_platform_status_idx
    ON client_error_group(client_platform, status, last_seen_at DESC, id DESC);

CREATE INDEX client_error_group_severity_seen_idx
    ON client_error_group(severity, status, last_seen_at DESC);

CREATE TABLE client_error_event (
    id               TEXT PRIMARY KEY CHECK (length(trim(id)) BETWEEN 1 AND 64),
    group_id         TEXT NOT NULL REFERENCES client_error_group(id) ON DELETE CASCADE,
    device_id        TEXT NOT NULL CHECK (length(trim(device_id)) BETWEEN 1 AND 64),
    client_platform  TEXT NOT NULL CHECK (client_platform IN ('web', 'desktop', 'android', 'ios')),
    app_version      TEXT NOT NULL DEFAULT '' CHECK (length(app_version) <= 64),
    os_version       TEXT NOT NULL DEFAULT '' CHECK (length(os_version) <= 64),
    route_or_screen  TEXT NOT NULL DEFAULT '' CHECK (length(route_or_screen) <= 160),
    kind             TEXT NOT NULL CHECK (kind IN (
                         'uncaught_exception',
                         'render_crash',
                         'api_error',
                         'operation_error',
                         'ws_error',
                         'rust_panic'
                     )),
    severity         TEXT NOT NULL CHECK (severity IN ('warn', 'error', 'fatal')),
    error_code       TEXT NOT NULL DEFAULT '' CHECK (length(error_code) <= 64),
    http_status      INTEGER NOT NULL DEFAULT 0 CHECK (http_status >= 0 AND http_status <= 599),
    operation_id     TEXT NOT NULL DEFAULT '' CHECK (length(operation_id) <= 128),
    message          TEXT NOT NULL DEFAULT '' CHECK (length(message) <= 1024),
    stack_trace      TEXT NOT NULL DEFAULT '' CHECK (length(stack_trace) <= 8192),
    breadcrumbs_json TEXT NOT NULL DEFAULT '[]' CHECK (length(breadcrumbs_json) <= 4096 AND json_valid(breadcrumbs_json)),
    request_id       TEXT NOT NULL DEFAULT '' CHECK (length(request_id) <= 64),
    created_at       TEXT NOT NULL CHECK (length(trim(created_at)) > 0)
);

CREATE INDEX client_error_event_group_created_idx
    ON client_error_event(group_id, created_at DESC, id DESC);

CREATE INDEX client_error_event_created_idx
    ON client_error_event(created_at);

CREATE INDEX client_error_event_group_device_idx
    ON client_error_event(group_id, device_id);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "diagnostics",
		Steps: []sqlite.Step{
			{Version: schemaStepVersion, SQL: schemaStepSQL},
		},
	}
}
