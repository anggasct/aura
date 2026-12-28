package canvas

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

type SQLiteStore struct {
	db *sql.DB
}

func NewSQLiteStore(db *sql.DB) (*SQLiteStore, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "canvas store requires a database")
	}
	return &SQLiteStore{db: db}, nil
}

func (s *SQLiteStore) DB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}

func storageErr(detail string, err error) error {
	if err == nil {
		return nil
	}
	return wrapError(ErrorCodeStorageFailed, detail, sqlite.Classify(err))
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(raw string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, raw)
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (s *SQLiteStore) Upsert(ctx context.Context, panel *Panel) (Panel, error) {
	cfg := DefaultConfig()
	return s.UpsertWithConfig(ctx, panel, &cfg)
}

func (s *SQLiteStore) UpsertWithConfig(ctx context.Context, panel *Panel, cfg *Config) (Panel, error) {
	if s == nil || s.db == nil {
		return Panel{}, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if panel == nil {
		return Panel{}, errorf(ErrorCodeInvalidArgument, "panel must not be nil")
	}
	if err := ValidatePanelID(panel.ID); err != nil {
		return Panel{}, err
	}
	copyPanel := *panel
	rawComponents, err := ValidatePanelWithConfig(&copyPanel, cfg)
	if err != nil {
		return Panel{}, err
	}
	if copyPanel.AgentID == "" {
		copyPanel.AgentID = "main"
	}
	blueprintJSON := "{}"
	switch copyPanel.SchemaVersion {
	case SchemaVersionLegacy:
	case SchemaVersionA2UI:
		if len(copyPanel.Blueprint) > 0 {
			blueprintJSON = string(copyPanel.Blueprint)
		}
	case SchemaVersionMCPApp:
		if copyPanel.MCPApp != nil {
			rawDesc, mErr := json.Marshal(copyPanel.MCPApp)
			if mErr != nil {
				return Panel{}, wrapError(ErrorCodeInvalidSpec, "failed to encode mcp_app descriptor", mErr)
			}
			blueprintJSON = string(rawDesc)
		}
	}
	now := copyPanel.UpdatedAt.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowStr := formatTime(now)
	dismissedAt := ""
	if copyPanel.Status == PanelStatusDismissed {
		dismissedAt = nowStr
	}

	var saved Panel
	txErr := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var existingOwner string
		var existingVersion int64
		var existingCreated string
		rowErr := conn.QueryRowContext(txCtx, `SELECT owner_id, version, created_at FROM canvas_panel WHERE id = ?`, copyPanel.ID).
			Scan(&existingOwner, &existingVersion, &existingCreated)
		switch {
		case errors.Is(rowErr, sql.ErrNoRows):
			createdAt := copyPanel.CreatedAt.UTC()
			if createdAt.IsZero() {
				createdAt = now
			}
			createdStr := formatTime(createdAt)
			_, execErr := conn.ExecContext(txCtx, `
				INSERT INTO canvas_panel (
					id, owner_id, session_id, agent_id, kind, title, subtitle,
					status, pinned, version, components_json, created_at, updated_at, dismissed_at,
					schema_version, blueprint_json, tainted, mcp_server, resource_uri
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				copyPanel.ID, copyPanel.OwnerID, copyPanel.SessionID, copyPanel.AgentID,
				string(copyPanel.Kind), copyPanel.Title, copyPanel.Subtitle,
				string(copyPanel.Status), boolToInt(copyPanel.Pinned), int64(1),
				string(rawComponents), createdStr, nowStr, dismissedAt,
				string(copyPanel.SchemaVersion), blueprintJSON, boolToInt(copyPanel.Tainted),
				copyPanel.MCPServer, copyPanel.ResourceURI,
			)
			if execErr != nil {
				return storageErr("insert canvas panel", execErr)
			}
			copyPanel.Version = 1
			copyPanel.CreatedAt = createdAt
			copyPanel.UpdatedAt = now
			saved = copyPanel
			return nil
		case rowErr != nil:
			return storageErr("load canvas panel for upsert", rowErr)
		default:
			if existingOwner != copyPanel.OwnerID {
				return errorf(ErrorCodeForbidden, "canvas panel belongs to another owner")
			}
			createdAt, parseErr := parseTime(existingCreated)
			if parseErr != nil {
				return storageErr("parse canvas panel created_at", parseErr)
			}
			nextVersion := existingVersion + 1
			_, execErr := conn.ExecContext(txCtx, `
				UPDATE canvas_panel
				SET session_id = ?, agent_id = ?, kind = ?, title = ?, subtitle = ?,
				    status = ?, pinned = ?, version = ?, components_json = ?,
				    updated_at = ?, dismissed_at = ?,
				    schema_version = ?, blueprint_json = ?, tainted = ?, mcp_server = ?, resource_uri = ?
				WHERE id = ? AND owner_id = ?`,
				copyPanel.SessionID, copyPanel.AgentID, string(copyPanel.Kind),
				copyPanel.Title, copyPanel.Subtitle, string(copyPanel.Status),
				boolToInt(copyPanel.Pinned), nextVersion, string(rawComponents),
				nowStr, dismissedAt,
				string(copyPanel.SchemaVersion), blueprintJSON, boolToInt(copyPanel.Tainted),
				copyPanel.MCPServer, copyPanel.ResourceURI,
				copyPanel.ID, copyPanel.OwnerID,
			)
			if execErr != nil {
				return storageErr("update canvas panel on upsert", execErr)
			}
			copyPanel.Version = nextVersion
			copyPanel.CreatedAt = createdAt
			copyPanel.UpdatedAt = now
			saved = copyPanel
			return nil
		}
	})
	if txErr != nil {
		return Panel{}, txErr
	}
	return saved, nil
}

func (s *SQLiteStore) Get(ctx context.Context, ownerID, panelID string) (Panel, error) {
	if s == nil || s.db == nil {
		return Panel{}, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if strings.TrimSpace(ownerID) == "" || strings.TrimSpace(panelID) == "" {
		return Panel{}, errorf(ErrorCodeInvalidArgument, "owner_id and panel_id are required")
	}
	return getPanelConn(ctx, sqlite.Conn(ctx, s.db), ownerID, panelID)
}

func hydratePanelPayload(panel *Panel, rawComponents, rawBlueprint string) error {
	var components []Component
	if err := json.Unmarshal([]byte(rawComponents), &components); err != nil {
		return storageErr("decode canvas panel components", err)
	}
	if components == nil {
		components = []Component{}
	}
	panel.Components = components
	switch panel.SchemaVersion {
	case SchemaVersionLegacy:
	case SchemaVersionA2UI:
		if strings.TrimSpace(rawBlueprint) != "" && strings.TrimSpace(rawBlueprint) != "{}" {
			panel.Blueprint = json.RawMessage(rawBlueprint)
		}
	case SchemaVersionMCPApp:
		panel.Blueprint = nil
		if strings.TrimSpace(rawBlueprint) != "" && strings.TrimSpace(rawBlueprint) != "{}" {
			var desc MCPAppDescriptor
			if err := json.Unmarshal([]byte(rawBlueprint), &desc); err != nil {
				return storageErr("decode canvas mcp_app descriptor", err)
			}
			panel.MCPApp = &desc
		}
	}
	return nil
}

func getPanelConn(ctx context.Context, conn sqlite.Querier, ownerID, panelID string) (Panel, error) {
	var (
		panel         Panel
		kind          string
		status        string
		pinnedInt     int
		rawJSON       string
		createdRaw    string
		updatedRaw    string
		dismissedAt   string
		schemaVersion string
		blueprintRaw  string
		taintedInt    int
	)
	err := conn.QueryRowContext(ctx, `
		SELECT id, owner_id, session_id, agent_id, kind, title, subtitle,
		       status, pinned, version, components_json, created_at, updated_at, dismissed_at,
		       schema_version, blueprint_json, tainted, mcp_server, resource_uri
		FROM canvas_panel
		WHERE id = ?`, panelID).Scan(
		&panel.ID, &panel.OwnerID, &panel.SessionID, &panel.AgentID,
		&kind, &panel.Title, &panel.Subtitle,
		&status, &pinnedInt, &panel.Version, &rawJSON, &createdRaw, &updatedRaw, &dismissedAt,
		&schemaVersion, &blueprintRaw, &taintedInt, &panel.MCPServer, &panel.ResourceURI,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Panel{}, errorf(ErrorCodeNotFound, "canvas panel %q not found", panelID)
	}
	if err != nil {
		return Panel{}, storageErr("load canvas panel", err)
	}
	if panel.OwnerID != ownerID {
		return Panel{}, errorf(ErrorCodeForbidden, "canvas panel belongs to another owner")
	}
	panel.Kind = PanelKind(kind)
	panel.Status = PanelStatus(status)
	panel.Pinned = pinnedInt != 0
	panel.SchemaVersion = SchemaVersion(schemaVersion)
	if panel.SchemaVersion == "" {
		panel.SchemaVersion = SchemaVersionLegacy
	}
	panel.Tainted = taintedInt != 0
	createdAt, err := parseTime(createdRaw)
	if err != nil {
		return Panel{}, storageErr("parse canvas panel created_at", err)
	}
	updatedAt, err := parseTime(updatedRaw)
	if err != nil {
		return Panel{}, storageErr("parse canvas panel updated_at", err)
	}
	panel.CreatedAt = createdAt
	panel.UpdatedAt = updatedAt
	if err := hydratePanelPayload(&panel, rawJSON, blueprintRaw); err != nil {
		return Panel{}, err
	}
	return panel, nil
}

func (s *SQLiteStore) List(ctx context.Context, filter ListFilter) ([]Panel, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if strings.TrimSpace(filter.OwnerID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	query := `
		SELECT id, owner_id, session_id, agent_id, kind, title, subtitle,
		       status, pinned, version, components_json, created_at, updated_at,
		       schema_version, blueprint_json, tainted, mcp_server, resource_uri
		FROM canvas_panel
		WHERE owner_id = ?`
	args := []any{filter.OwnerID}
	if !filter.IncludeDismissed {
		query += ` AND status != 'dismissed'`
	}
	sessionID := strings.TrimSpace(filter.SessionID)
	if sessionID != "" {
		query += ` AND (session_id = ? OR session_id = '')`
		args = append(args, sessionID)
	}
	query += ` ORDER BY pinned DESC, updated_at DESC, id ASC`

	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, storageErr("list canvas panels", err)
	}
	defer func() { _ = rows.Close() }()

	panels := make([]Panel, 0)
	for rows.Next() {
		var (
			panel         Panel
			kind          string
			status        string
			pinnedInt     int
			rawJSON       string
			createdRaw    string
			updatedRaw    string
			schemaVersion string
			blueprintRaw  string
			taintedInt    int
		)
		if scanErr := rows.Scan(
			&panel.ID, &panel.OwnerID, &panel.SessionID, &panel.AgentID,
			&kind, &panel.Title, &panel.Subtitle,
			&status, &pinnedInt, &panel.Version, &rawJSON, &createdRaw, &updatedRaw,
			&schemaVersion, &blueprintRaw, &taintedInt, &panel.MCPServer, &panel.ResourceURI,
		); scanErr != nil {
			return nil, storageErr("scan canvas panel row", scanErr)
		}
		panel.Kind = PanelKind(kind)
		panel.Status = PanelStatus(status)
		panel.Pinned = pinnedInt != 0
		panel.SchemaVersion = SchemaVersion(schemaVersion)
		if panel.SchemaVersion == "" {
			panel.SchemaVersion = SchemaVersionLegacy
		}
		panel.Tainted = taintedInt != 0
		createdAt, parseErr := parseTime(createdRaw)
		if parseErr != nil {
			return nil, storageErr("parse canvas panel created_at", parseErr)
		}
		updatedAt, parseErr := parseTime(updatedRaw)
		if parseErr != nil {
			return nil, storageErr("parse canvas panel updated_at", parseErr)
		}
		panel.CreatedAt = createdAt
		panel.UpdatedAt = updatedAt
		if hydrateErr := hydratePanelPayload(&panel, rawJSON, blueprintRaw); hydrateErr != nil {
			return nil, hydrateErr
		}
		panels = append(panels, panel)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr("iterate canvas panel rows", err)
	}
	return panels, nil
}

func (s *SQLiteStore) Update(ctx context.Context, panel *Panel, expectedVersion int64) (Panel, error) {
	cfg := DefaultConfig()
	return s.UpdateWithConfig(ctx, panel, expectedVersion, &cfg)
}

func (s *SQLiteStore) UpdateWithConfig(ctx context.Context, panel *Panel, expectedVersion int64, cfg *Config) (Panel, error) {
	if s == nil || s.db == nil {
		return Panel{}, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if panel == nil {
		return Panel{}, errorf(ErrorCodeInvalidArgument, "panel must not be nil")
	}
	copyPanel := *panel
	rawComponents, err := ValidatePanelWithConfig(&copyPanel, cfg)
	if err != nil {
		return Panel{}, err
	}
	now := copyPanel.UpdatedAt.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowStr := formatTime(now)
	dismissedAt := ""
	if copyPanel.Status == PanelStatusDismissed {
		dismissedAt = nowStr
	}

	var saved Panel
	txErr := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		existing, loadErr := getPanelConn(txCtx, conn, copyPanel.OwnerID, copyPanel.ID)
		if loadErr != nil {
			return loadErr
		}
		if expectedVersion > 0 && existing.Version != expectedVersion {
			return errorf(ErrorCodeInvalidSpec, "canvas panel version conflict: expected %d, actual %d", expectedVersion, existing.Version)
		}
		nextVersion := existing.Version + 1
		res, execErr := conn.ExecContext(txCtx, `
			UPDATE canvas_panel
			SET session_id = ?, agent_id = ?, kind = ?, title = ?, subtitle = ?,
			    status = ?, pinned = ?, version = ?, components_json = ?,
			    updated_at = ?, dismissed_at = ?
			WHERE id = ? AND owner_id = ? AND version = ?`,
			copyPanel.SessionID, copyPanel.AgentID, string(copyPanel.Kind),
			copyPanel.Title, copyPanel.Subtitle, string(copyPanel.Status),
			boolToInt(copyPanel.Pinned), nextVersion, string(rawComponents),
			nowStr, dismissedAt, copyPanel.ID, copyPanel.OwnerID, existing.Version,
		)
		if execErr != nil {
			return storageErr("update canvas panel", execErr)
		}
		affected, rowsErr := res.RowsAffected()
		if rowsErr != nil {
			return storageErr("canvas panel rows affected", rowsErr)
		}
		if affected == 0 {
			return errorf(ErrorCodeNotFound, "canvas panel %q not found", copyPanel.ID)
		}
		copyPanel.Version = nextVersion
		copyPanel.CreatedAt = existing.CreatedAt
		copyPanel.UpdatedAt = now
		saved = copyPanel
		return nil
	})
	if txErr != nil {
		return Panel{}, txErr
	}
	return saved, nil
}

func (s *SQLiteStore) Dismiss(ctx context.Context, ownerID, panelID string, now time.Time) (Panel, error) {
	if s == nil || s.db == nil {
		return Panel{}, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if strings.TrimSpace(ownerID) == "" || strings.TrimSpace(panelID) == "" {
		return Panel{}, errorf(ErrorCodeInvalidArgument, "owner_id and panel_id are required")
	}
	ts := now.UTC()
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	tsStr := formatTime(ts)

	var dismissed Panel
	txErr := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		existing, loadErr := getPanelConn(txCtx, conn, ownerID, panelID)
		if loadErr != nil {
			return loadErr
		}
		nextVersion := existing.Version + 1
		_, execErr := conn.ExecContext(txCtx, `
			UPDATE canvas_panel
			SET status = ?, version = ?, updated_at = ?, dismissed_at = ?
			WHERE id = ? AND owner_id = ? AND version = ?`,
			string(PanelStatusDismissed), nextVersion, tsStr, tsStr,
			existing.ID, existing.OwnerID, existing.Version,
		)
		if execErr != nil {
			return storageErr("dismiss canvas panel", execErr)
		}
		existing.Status = PanelStatusDismissed
		existing.Version = nextVersion
		existing.UpdatedAt = ts
		dismissed = existing
		return nil
	})
	if txErr != nil {
		return Panel{}, txErr
	}
	return dismissed, nil
}

func (s *SQLiteStore) ToggleChecklistItem(
	ctx context.Context,
	ownerID, panelID, checklistID, itemID string,
	checked bool,
	now time.Time,
) (Panel, error) {
	if s == nil || s.db == nil {
		return Panel{}, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if strings.TrimSpace(ownerID) == "" || strings.TrimSpace(panelID) == "" {
		return Panel{}, errorf(ErrorCodeInvalidArgument, "owner_id and panel_id are required")
	}
	cid := strings.TrimSpace(checklistID)
	iid := strings.TrimSpace(itemID)
	if cid == "" || iid == "" {
		return Panel{}, errorf(ErrorCodeInvalidSpec, "checklist_id and item_id are required")
	}
	ts := now.UTC()
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	tsStr := formatTime(ts)

	var updated Panel
	txErr := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		existing, loadErr := getPanelConn(txCtx, conn, ownerID, panelID)
		if loadErr != nil {
			return loadErr
		}
		if err := applyChecklistToggle(existing.Components, cid, iid, checked); err != nil {
			return err
		}
		rawComponents, valErr := ValidateComponents(existing.Components)
		if valErr != nil {
			return valErr
		}
		nextVersion := existing.Version + 1
		_, execErr := conn.ExecContext(txCtx, `
			UPDATE canvas_panel
			SET version = ?, components_json = ?, updated_at = ?
			WHERE id = ? AND owner_id = ? AND version = ?`,
			nextVersion, string(rawComponents), tsStr,
			existing.ID, existing.OwnerID, existing.Version,
		)
		if execErr != nil {
			return storageErr("toggle canvas checklist item", execErr)
		}
		existing.Version = nextVersion
		existing.UpdatedAt = ts
		updated = existing
		return nil
	})
	if txErr != nil {
		return Panel{}, txErr
	}
	return updated, nil
}

func applyChecklistToggle(components []Component, checklistID, itemID string, checked bool) error {
	for i := range components {
		comp := &components[i]
		if comp.Type != ComponentChecklist || comp.ID != checklistID {
			continue
		}
		if !comp.Interactive {
			return errorf(ErrorCodeForbidden, "checklist %q is not interactive", checklistID)
		}
		for j := range comp.ChecklistItems {
			item := &comp.ChecklistItems[j]
			if item.ID != itemID {
				continue
			}
			item.Checked = checked
			if checked {
				item.Status = ChecklistItemStatusDone
			} else {
				item.Status = ChecklistItemStatusTodo
			}
			return nil
		}
		return errorf(ErrorCodeNotFound, "checklist item %q not found in checklist %q", itemID, checklistID)
	}
	return errorf(ErrorCodeNotFound, "checklist %q not found", checklistID)
}
