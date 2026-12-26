package nodes

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	defaultEnableRequestTTL = 10 * time.Minute
	maxSummaryRunes         = 240
)

type Store struct {
	db               *sql.DB
	approvalCards    durable.ApprovalCardStore
	onApprovalOpened func(ctx context.Context, card *durable.ApprovalCard)
	clock            func() time.Time
	onPolicyUpdated  func(ctx context.Context, deviceID, reason string)
}

type StoreOptions struct {
	ApprovalCards    durable.ApprovalCardStore
	OnApprovalOpened func(ctx context.Context, card *durable.ApprovalCard)
	Clock            func() time.Time
	OnPolicyUpdated  func(ctx context.Context, deviceID, reason string)
}

func NewStore(db *sql.DB, opts StoreOptions) (*Store, error) {
	if db == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "nodes store requires a database")
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &Store{
		db:               db,
		approvalCards:    opts.ApprovalCards,
		onApprovalOpened: opts.OnApprovalOpened,
		clock:            clock,
		onPolicyUpdated:  opts.OnPolicyUpdated,
	}, nil
}

func (s *Store) nowUTC() time.Time {
	return s.clock().UTC()
}

func newID(prefix string) string {
	return prefix + strings.ToLower(rand.Text())[:20]
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen])
}

func classifyDBErr(detail string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return newErr(ErrorCodeNotFound, detail)
	}
	classified := dbsqlite.Classify(err)
	if fault.HasCode(classified, dbsqlite.ErrorCodeConstraintUnique) {
		return wrapErr(ErrorCodeConflict, detail, err)
	}
	if fault.HasCode(classified, dbsqlite.ErrorCodeConstraintCheck) || fault.HasCode(classified, dbsqlite.ErrorCodeConstraintForeignKey) {
		return wrapErr(ErrorCodeInvalidArgument, detail, err)
	}
	return wrapErr(ErrorCodeStorage, detail, err)
}

type HelloResult struct {
	Node            NodeRecord
	ManifestDrifted bool
}

func nodeClassForPlatform(platform string) string {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "ios", "android":
		return NodeClassMobile
	default:
		return NodeClassDesktop
	}
}

func (s *Store) SeedPairedNode(ctx context.Context, deviceID, ownerID, platform, deviceRole, meshNodeID string) error {
	if s == nil || s.db == nil {
		return newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	deviceID = strings.TrimSpace(deviceID)
	ownerID = strings.TrimSpace(ownerID)
	if deviceID == "" || ownerID == "" {
		return newErr(ErrorCodeInvalidArgument, "device_id and owner_id are required")
	}
	role := strings.TrimSpace(deviceRole)
	if role == "" {
		role = RoleCompanion
	}
	if !ValidDeviceRole(role) {
		return errorf(ErrorCodeInvalidArgument, "unsupported device_role %q", role)
	}
	osPlatform := strings.ToLower(strings.TrimSpace(platform))
	if !ValidOSPlatform(osPlatform) {
		return nil
	}
	remoteExec := 0
	if role == RoleExecutor {
		remoteExec = 1
	}
	nowStr := formatUTCNano(s.nowUTC())
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO device_node (
			device_id, owner_id, protocol_version, node_class, os_platform, os_version, app_version,
			device_role, remote_exec_enabled, execution_profile_json, execution_manifest_sha256,
			panic_halted, lease_expires_at, last_heartbeat_at, mesh_node_id,
			capabilities_manifest_json, capabilities_sha256, actions_sha256, edge_features_json,
			app_foreground, active_surface_at, online, last_hello_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, '', '', ?, ?, '{}', '', 0, '', '', ?, '{}', '', '', '{}', 0, '', 0, '', ?, ?)
		ON CONFLICT(device_id) DO UPDATE SET
			device_role = excluded.device_role,
			remote_exec_enabled = CASE WHEN excluded.remote_exec_enabled = 1 THEN 1 ELSE device_node.remote_exec_enabled END,
			mesh_node_id = CASE WHEN excluded.mesh_node_id <> '' THEN excluded.mesh_node_id ELSE device_node.mesh_node_id END,
			updated_at = excluded.updated_at`,
		deviceID, ownerID, ProtocolVersionV1, nodeClassForPlatform(osPlatform), osPlatform,
		role, remoteExec, strings.TrimSpace(meshNodeID), nowStr, nowStr,
	)
	if err != nil {
		return classifyDBErr("seed paired device node", err)
	}
	return nil
}

func (s *Store) UpsertHello(ctx context.Context, deviceID, ownerID string, manifest *NodeManifest) (HelloResult, error) {
	if s == nil || s.db == nil {
		return HelloResult{}, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	if manifest == nil {
		return HelloResult{}, newErr(ErrorCodeInvalidArgument, "manifest must not be nil")
	}
	deviceID = strings.TrimSpace(deviceID)
	ownerID = strings.TrimSpace(ownerID)
	if deviceID == "" || ownerID == "" {
		return HelloResult{}, newErr(ErrorCodeInvalidArgument, "device_id and owner_id are required")
	}
	if manifest.ProtocolVersion != ProtocolVersionV1 {
		return HelloResult{}, errorf(ErrorCodeInvalidArgument, "unsupported protocol_version %q", manifest.ProtocolVersion)
	}
	if !ValidNodeClass(manifest.NodeClass) {
		return HelloResult{}, errorf(ErrorCodeInvalidArgument, "unsupported node_class %q", manifest.NodeClass)
	}
	if !ValidOSPlatform(manifest.OSPlatform) {
		return HelloResult{}, errorf(ErrorCodeInvalidArgument, "unsupported os_platform %q", manifest.OSPlatform)
	}
	deviceRole := strings.TrimSpace(manifest.DeviceRole)
	if deviceRole != "" && !ValidDeviceRole(deviceRole) {
		return HelloResult{}, errorf(ErrorCodeInvalidArgument, "unsupported device_role %q", deviceRole)
	}
	if deviceRole == "" {
		deviceRole = RoleCompanion
	}

	capDigest, err := CanonicalCapabilitiesDigest(manifest)
	if err != nil {
		return HelloResult{}, err
	}
	actionsDigest, err := CanonicalActionsDigest(manifest.DesktopActions)
	if err != nil {
		return HelloResult{}, err
	}
	execDigest, err := CanonicalExecutionManifestDigest(manifest)
	if err != nil {
		return HelloResult{}, err
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		return HelloResult{}, fmt.Errorf("encode node manifest: %w", err)
	}
	edgeJSON, err := json.Marshal(manifest.NormalizedEdgeFeatures())
	if err != nil {
		return HelloResult{}, fmt.Errorf("encode edge features: %w", err)
	}
	execProfileJSON := "{}"
	if manifest.ExecutionProfile != nil {
		rawExec, mErr := json.Marshal(manifest.ExecutionProfile)
		if mErr != nil {
			return HelloResult{}, fmt.Errorf("encode execution profile: %w", mErr)
		}
		execProfileJSON = string(rawExec)
	}

	now := s.nowUTC()
	nowStr := formatUTCNano(now)
	leaseExpStr := formatUTCNano(now.Add(DefaultHeartbeatLeaseTTL))
	activeSurface := ""
	if manifest.AppForeground {
		activeSurface = nowStr
	}

	var drifted bool
	err = dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var existingRole, existingMeshNodeID string
		existingErr := conn.QueryRowContext(txCtx, `
			SELECT device_role, mesh_node_id
			FROM device_node
			WHERE device_id = ?`, deviceID,
		).Scan(&existingRole, &existingMeshNodeID)
		if existingErr != nil && !errors.Is(existingErr, sql.ErrNoRows) {
			return classifyDBErr("load existing device role", existingErr)
		}
		effectiveRole := deviceRole
		if existingErr == nil {
			if strings.TrimSpace(manifest.DeviceRole) == "" {
				effectiveRole = existingRole
			} else if appdevice.DeviceRoleRank(effectiveRole) > appdevice.DeviceRoleRank(existingRole) {
				return newErr(ErrorCodeToolTierDenied, "node.hello cannot escalate device_role above paired role")
			}
		}
		effectiveRemoteExec := manifest.RemoteExecEnabled
		if effectiveRole == RoleCompanion && effectiveRemoteExec {
			return newErr(ErrorCodeToolTierDenied, "companion role cannot enable remote execution")
		}
		reqMeshNodeID := strings.TrimSpace(manifest.MeshNodeID)
		if reqMeshNodeID != "" && effectiveRole != RoleStandalone {
			return newErr(ErrorCodeToolTierDenied, "only standalone nodes may declare mesh_node_id")
		}
		if existingErr == nil && existingMeshNodeID != "" && reqMeshNodeID != "" && reqMeshNodeID != existingMeshNodeID {
			return newErr(ErrorCodeToolTierDenied, "node.hello cannot overwrite pinned mesh_node_id")
		}
		effectiveMeshNodeID := existingMeshNodeID
		if effectiveMeshNodeID == "" {
			effectiveMeshNodeID = reqMeshNodeID
		}

		if _, execErr := conn.ExecContext(txCtx, `
			INSERT INTO device_node (
				device_id, owner_id, protocol_version, node_class, os_platform, os_version, app_version,
				device_role, remote_exec_enabled, execution_profile_json, execution_manifest_sha256,
				panic_halted, lease_expires_at, last_heartbeat_at, mesh_node_id,
				capabilities_manifest_json, capabilities_sha256, actions_sha256, edge_features_json,
				app_foreground, active_surface_at, online, last_hello_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?)
			ON CONFLICT(device_id) DO UPDATE SET
				owner_id = excluded.owner_id,
				protocol_version = excluded.protocol_version,
				node_class = excluded.node_class,
				os_platform = excluded.os_platform,
				os_version = excluded.os_version,
				app_version = excluded.app_version,
				device_role = excluded.device_role,
				remote_exec_enabled = excluded.remote_exec_enabled,
				execution_profile_json = excluded.execution_profile_json,
				execution_manifest_sha256 = excluded.execution_manifest_sha256,
				lease_expires_at = excluded.lease_expires_at,
				last_heartbeat_at = excluded.last_heartbeat_at,
				mesh_node_id = excluded.mesh_node_id,
				capabilities_manifest_json = excluded.capabilities_manifest_json,
				capabilities_sha256 = excluded.capabilities_sha256,
				actions_sha256 = excluded.actions_sha256,
				edge_features_json = excluded.edge_features_json,
				app_foreground = excluded.app_foreground,
				active_surface_at = CASE WHEN excluded.app_foreground = 1 THEN excluded.active_surface_at ELSE device_node.active_surface_at END,
				online = 1,
				last_hello_at = excluded.last_hello_at,
				updated_at = excluded.updated_at`,
			deviceID, ownerID, manifest.ProtocolVersion, manifest.NodeClass, manifest.OSPlatform,
			strings.TrimSpace(manifest.OSVersion), strings.TrimSpace(manifest.AppVersion),
			effectiveRole, boolToInt(effectiveRemoteExec), execProfileJSON, execDigest,
			leaseExpStr, nowStr, effectiveMeshNodeID,
			string(manifestJSON), capDigest, actionsDigest, string(edgeJSON),
			boolToInt(manifest.AppForeground), activeSurface, nowStr, nowStr, nowStr,
		); execErr != nil {
			return classifyDBErr("upsert device node", execErr)
		}

		syncDrifted, syncErr := s.syncCapabilitiesTx(txCtx, deviceID, manifest.Capabilities, actionsDigest, execDigest, nowStr)
		if syncErr != nil {
			return syncErr
		}
		wsDrifted, wsErr := s.syncWorkspacesTx(txCtx, deviceID, manifest.OSPlatform, manifest.ExecutionProfile, execDigest, nowStr)
		if wsErr != nil {
			return wsErr
		}
		drifted = syncDrifted || wsDrifted
		return nil
	})
	if err != nil {
		return HelloResult{}, err
	}
	node, found, err := s.GetNode(ctx, deviceID)
	if err != nil {
		return HelloResult{}, err
	}
	if !found {
		return HelloResult{}, newErr(ErrorCodeNotFound, "device node not found after hello")
	}
	return HelloResult{Node: node, ManifestDrifted: drifted}, nil
}

func (s *Store) UpdateCapabilities(ctx context.Context, deviceID string, caps []ManifestCapability, actions []DesktopAction, edge *EdgeFeatures) (bool, error) {
	if s == nil || s.db == nil {
		return false, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return false, newErr(ErrorCodeInvalidArgument, "device_id is required")
	}
	node, found, err := s.GetNode(ctx, deviceID)
	if err != nil {
		return false, err
	}
	if !found {
		return false, newErr(ErrorCodeNotFound, "device node not found")
	}
	var manifest NodeManifest
	if len(node.CapabilitiesManifestJSON) > 0 {
		_ = json.Unmarshal(node.CapabilitiesManifestJSON, &manifest)
	}
	manifest.ProtocolVersion = ProtocolVersionV1
	manifest.NodeClass = node.NodeClass
	manifest.OSPlatform = node.OSPlatform
	manifest.Capabilities = caps
	if actions != nil {
		manifest.DesktopActions = actions
	}
	if edge != nil {
		manifest.EdgeFeatures = *edge
	}
	capDigest, err := CanonicalCapabilitiesDigest(&manifest)
	if err != nil {
		return false, err
	}
	actionsDigest, err := CanonicalActionsDigest(manifest.DesktopActions)
	if err != nil {
		return false, err
	}
	execDigest, err := CanonicalExecutionManifestDigest(&manifest)
	if err != nil {
		return false, err
	}
	manifestJSON, err := json.Marshal(&manifest)
	if err != nil {
		return false, fmt.Errorf("encode node manifest: %w", err)
	}
	edgeJSON, err := json.Marshal(manifest.NormalizedEdgeFeatures())
	if err != nil {
		return false, fmt.Errorf("encode edge features: %w", err)
	}
	nowStr := formatUTCNano(s.nowUTC())
	var drifted bool
	err = dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		if _, execErr := conn.ExecContext(txCtx, `
			UPDATE device_node
			SET capabilities_manifest_json = ?, capabilities_sha256 = ?, actions_sha256 = ?,
			    execution_manifest_sha256 = ?, edge_features_json = ?, updated_at = ?
			WHERE device_id = ?`,
			string(manifestJSON), capDigest, actionsDigest, execDigest, string(edgeJSON), nowStr, deviceID,
		); execErr != nil {
			return classifyDBErr("update device node capabilities", execErr)
		}
		syncDrifted, syncErr := s.syncCapabilitiesTx(txCtx, deviceID, caps, actionsDigest, execDigest, nowStr)
		if syncErr != nil {
			return syncErr
		}
		wsRes, wsErr := conn.ExecContext(txCtx, `
			UPDATE device_node_workspace
			SET owner_enabled = 0, updated_at = ?
			WHERE device_id = ? AND owner_enabled = 1 AND manifest_sha256 <> ?`,
			nowStr, deviceID, execDigest,
		)
		if wsErr != nil {
			return classifyDBErr("disable drifted workspaces on capability update", wsErr)
		}
		wsDrifted := false
		if n, _ := wsRes.RowsAffected(); n > 0 {
			wsDrifted = true
		}
		drifted = syncDrifted || wsDrifted
		return nil
	})
	return drifted, err
}

func (s *Store) syncCapabilitiesTx(ctx context.Context, deviceID string, caps []ManifestCapability, actionsDigest, execDigest, nowStr string) (bool, error) {
	conn := dbsqlite.Conn(ctx, s.db)
	seen := make(map[string]bool, len(caps))
	for _, c := range caps {
		spec, ok := LookupCapability(c.ID)
		if !ok {
			continue
		}
		seen[c.ID] = true
		perm := c.OSPermission
		if !ValidOSPermission(perm) {
			perm = OSPermUnknown
		}
		hazard := c.HazardClass
		if !ValidHazardClass(hazard) {
			hazard = spec.HazardClass
		}
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO device_node_capability (
				device_id, capability_id, os_supported, os_permission, owner_enabled,
				policy, hazard_class, config_json, manifest_sha256, approved_at, approved_by, approval_token_id, updated_at
			) VALUES (?, ?, ?, ?, 0, ?, ?, '{}', '', '', '', '', ?)
			ON CONFLICT(device_id, capability_id) DO UPDATE SET
				os_supported = excluded.os_supported,
				os_permission = excluded.os_permission,
				hazard_class = excluded.hazard_class,
				updated_at = excluded.updated_at`,
			deviceID, c.ID, boolToInt(c.OSSupported), perm, spec.DefaultPolicy, hazard, nowStr,
		); err != nil {
			return false, classifyDBErr("upsert device capability", err)
		}
	}

	absent, err := s.absentCapabilitiesTx(ctx, deviceID, seen)
	if err != nil {
		return false, err
	}

	for _, capID := range absent {
		if _, execErr := conn.ExecContext(ctx, `
			UPDATE device_node_capability
			SET os_supported = 0, os_permission = 'unknown', updated_at = ?
			WHERE device_id = ? AND capability_id = ?`,
			nowStr, deviceID, capID,
		); execErr != nil {
			return false, classifyDBErr("mark absent capability unsupported", execErr)
		}
	}

	drifted := false
	var ownerEnabled int
	var pinnedDigest string
	err = conn.QueryRowContext(ctx, `
		SELECT owner_enabled, manifest_sha256
		FROM device_node_capability
		WHERE device_id = ? AND capability_id = ?`,
		deviceID, CapCommandsDesktopAction,
	).Scan(&ownerEnabled, &pinnedDigest)
	if err == nil && ownerEnabled == 1 && pinnedDigest != actionsDigest {
		if _, execErr := conn.ExecContext(ctx, `
			UPDATE device_node_capability
			SET owner_enabled = 0, updated_at = ?
			WHERE device_id = ? AND capability_id = ?`,
			nowStr, deviceID, CapCommandsDesktopAction,
		); execErr != nil {
			return false, classifyDBErr("disable drifted desktop action capability", execErr)
		}
		drifted = true
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, classifyDBErr("check desktop action drift", err)
	}

	res, execErr := conn.ExecContext(ctx, `
		UPDATE device_node_capability
		SET owner_enabled = 0, updated_at = ?
		WHERE device_id = ?
		  AND capability_id IN ('remote.workspace_read', 'remote.workspace_write', 'remote.exec', 'remote.browser_desktop')
		  AND owner_enabled = 1
		  AND manifest_sha256 <> ?`,
		nowStr, deviceID, execDigest,
	)
	if execErr != nil {
		return false, classifyDBErr("disable drifted remote execution capabilities", execErr)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		drifted = true
	}
	return drifted, nil
}

func (s *Store) syncWorkspacesTx(ctx context.Context, deviceID, osPlatform string, profile *ExecutionProfile, execDigest, nowStr string) (bool, error) {
	conn := dbsqlite.Conn(ctx, s.db)
	posture := SandboxPostureHostOSCore
	var workspaces []ExecutionWorkspace
	if profile != nil {
		if osPlatform == "linux" && strings.TrimSpace(profile.Containment) == ContainmentLocked && strings.TrimSpace(profile.ContainmentAt) != "" {
			posture = SandboxPostureLinuxLandlock
		}
		workspaces = profile.Workspaces
	}
	drifted := false
	seen := make(map[string]bool, len(workspaces))
	for _, ws := range workspaces {
		alias := strings.TrimSpace(ws.Alias)
		label := strings.TrimSpace(ws.Label)
		rootPath := strings.TrimSpace(ws.RootPath)
		if alias == "" || rootPath == "" {
			continue
		}
		if label == "" {
			label = alias
		}
		seen[alias] = true
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO device_node_workspace (
				device_id, workspace_alias, label, root_path, read_only, sandbox_posture,
				owner_enabled, manifest_sha256, approved_at, approved_by, approval_token_id, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, 0, '', '', '', '', ?)
			ON CONFLICT(device_id, workspace_alias) DO UPDATE SET
				label = excluded.label,
				root_path = excluded.root_path,
				read_only = excluded.read_only,
				sandbox_posture = excluded.sandbox_posture,
				updated_at = excluded.updated_at`,
			deviceID, alias, label, rootPath, boolToInt(ws.ReadOnly), posture, nowStr,
		); err != nil {
			return false, classifyDBErr("upsert device workspace", err)
		}
	}

	existing, err := s.listExistingWorkspacesTx(ctx, deviceID)
	if err != nil {
		return false, err
	}

	for _, item := range existing {
		if !seen[item.alias] {
			if item.enabled {
				drifted = true
			}
			if _, delErr := conn.ExecContext(ctx, `DELETE FROM device_node_workspace WHERE device_id = ? AND workspace_alias = ?`, deviceID, item.alias); delErr != nil {
				return false, classifyDBErr("delete removed workspace", delErr)
			}
			continue
		}
		if item.enabled && item.manifestSHA != execDigest {
			drifted = true
			if _, updErr := conn.ExecContext(ctx, `
				UPDATE device_node_workspace
				SET owner_enabled = 0, updated_at = ?
				WHERE device_id = ? AND workspace_alias = ?`,
				nowStr, deviceID, item.alias,
			); updErr != nil {
				return false, classifyDBErr("disable drifted workspace", updErr)
			}
		}
	}
	return drifted, nil
}

type existingWorkspaceState struct {
	alias       string
	enabled     bool
	manifestSHA string
}

func (s *Store) listExistingWorkspacesTx(ctx context.Context, deviceID string) ([]existingWorkspaceState, error) {
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, `SELECT workspace_alias, owner_enabled, manifest_sha256 FROM device_node_workspace WHERE device_id = ?`, deviceID)
	if err != nil {
		return nil, classifyDBErr("list device workspaces for sync", err)
	}
	defer func() { _ = rows.Close() }()

	var existing []existingWorkspaceState
	for rows.Next() {
		var item existingWorkspaceState
		var en int
		if scanErr := rows.Scan(&item.alias, &en, &item.manifestSHA); scanErr != nil {
			return nil, classifyDBErr("scan existing workspace", scanErr)
		}
		item.enabled = en == 1
		existing = append(existing, item)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate existing workspaces", err)
	}
	return existing, nil
}

func (s *Store) SetForeground(ctx context.Context, deviceID string, foreground bool, activeSurfaceAt string) error {
	if s == nil || s.db == nil {
		return newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	nowStr := formatUTCNano(s.nowUTC())
	if foreground && strings.TrimSpace(activeSurfaceAt) == "" {
		activeSurfaceAt = nowStr
	}
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE device_node
		SET app_foreground = ?,
		    active_surface_at = CASE WHEN ? = 1 THEN ? ELSE active_surface_at END,
		    updated_at = ?
		WHERE device_id = ?`,
		boolToInt(foreground), boolToInt(foreground), activeSurfaceAt, nowStr, strings.TrimSpace(deviceID),
	)
	if err != nil {
		return classifyDBErr("update node foreground", err)
	}
	return nil
}

func (s *Store) SetOnline(ctx context.Context, deviceID string, online bool) error {
	if s == nil || s.db == nil {
		return newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	nowStr := formatUTCNano(s.nowUTC())
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE device_node
		SET online = ?,
		    app_foreground = CASE WHEN ? = 0 THEN 0 ELSE app_foreground END,
		    updated_at = ?
		WHERE device_id = ?`,
		boolToInt(online), boolToInt(online), nowStr, strings.TrimSpace(deviceID),
	)
	if err != nil {
		return classifyDBErr("update node online state", err)
	}
	return nil
}

func (s *Store) ResetAllOnline(ctx context.Context) error {
	if s == nil || s.db == nil {
		return newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	nowStr := formatUTCNano(s.nowUTC())
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE device_node SET online = 0, app_foreground = 0, updated_at = ? WHERE online = 1 OR app_foreground = 1`,
		nowStr,
	)
	if err != nil {
		return classifyDBErr("reset online nodes", err)
	}
	return nil
}

func (s *Store) RecordHeartbeat(ctx context.Context, deviceID string, leaseTTL time.Duration) (NodeRecord, error) {
	if s == nil || s.db == nil {
		return NodeRecord{}, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return NodeRecord{}, newErr(ErrorCodeInvalidArgument, "device_id is required")
	}
	if leaseTTL <= 0 {
		leaseTTL = DefaultHeartbeatLeaseTTL
	}
	now := s.nowUTC()
	nowStr := formatUTCNano(now)
	leaseExpStr := formatUTCNano(now.Add(leaseTTL))
	res, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE device_node
		SET online = 1, last_heartbeat_at = ?, lease_expires_at = ?, updated_at = ?
		WHERE device_id = ?`,
		nowStr, leaseExpStr, nowStr, deviceID,
	)
	if err != nil {
		return NodeRecord{}, classifyDBErr("record node heartbeat", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return NodeRecord{}, newErr(ErrorCodeNotFound, "device node not found")
	}
	node, _, err := s.GetNode(ctx, deviceID)
	return node, err
}

func (s *Store) listExpiredLeasesTx(ctx context.Context, nowStr string) ([]NodeRecord, error) {
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT `+nodeSelectColumns+`
		FROM device_node
		WHERE online = 1 AND lease_expires_at <> '' AND lease_expires_at <= ?`,
		nowStr,
	)
	if err != nil {
		return nil, classifyDBErr("query expired node leases", err)
	}
	defer func() { _ = rows.Close() }()

	var expired []NodeRecord
	for rows.Next() {
		rec, scanErr := scanNodeRecord(rows)
		if scanErr != nil {
			return nil, classifyDBErr("scan expired node lease", scanErr)
		}
		expired = append(expired, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate expired node leases", err)
	}
	return expired, nil
}

func (s *Store) ExpireStaleLeases(ctx context.Context) ([]NodeRecord, error) {
	if s == nil || s.db == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	nowStr := formatUTCNano(s.nowUTC())
	var expired []NodeRecord
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		found, qErr := s.listExpiredLeasesTx(txCtx, nowStr)
		if qErr != nil {
			return qErr
		}
		expired = found
		for i := range expired {
			if _, uErr := conn.ExecContext(txCtx, `
				UPDATE device_node
				SET online = 0, app_foreground = 0, updated_at = ?
				WHERE device_id = ? AND online = 1`,
				nowStr, expired[i].DeviceID,
			); uErr != nil {
				return classifyDBErr("expire stale node lease", uErr)
			}
			expired[i].Online = false
			expired[i].AppForeground = false
			expired[i].UpdatedAt = nowStr
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return expired, nil
}

func (s *Store) SetPanicHalted(ctx context.Context, deviceID string, halted bool) (NodeRecord, error) {
	if s == nil || s.db == nil {
		return NodeRecord{}, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return NodeRecord{}, newErr(ErrorCodeInvalidArgument, "device_id is required")
	}
	nowStr := formatUTCNano(s.nowUTC())
	res, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE device_node
		SET panic_halted = ?, updated_at = ?
		WHERE device_id = ?`,
		boolToInt(halted), nowStr, deviceID,
	)
	if err != nil {
		return NodeRecord{}, classifyDBErr("update node panic state", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return NodeRecord{}, newErr(ErrorCodeNotFound, "device node not found")
	}
	node, _, err := s.GetNode(ctx, deviceID)
	return node, err
}

const nodeSelectColumns = `
	device_id, owner_id, protocol_version, node_class, os_platform, os_version, app_version,
	device_role, remote_exec_enabled, execution_profile_json, execution_manifest_sha256,
	panic_halted, lease_expires_at, last_heartbeat_at, mesh_node_id,
	capabilities_manifest_json, capabilities_sha256, actions_sha256, edge_features_json,
	app_foreground, active_surface_at, online, last_hello_at, created_at, updated_at`

func scanNodeRecord(scanner interface{ Scan(dest ...any) error }) (NodeRecord, error) {
	var rec NodeRecord
	var execProfStr, manifestStr, edgeStr string
	var remoteExec, panicHalted, fg, online int
	if err := scanner.Scan(
		&rec.DeviceID, &rec.OwnerID, &rec.ProtocolVersion, &rec.NodeClass, &rec.OSPlatform,
		&rec.OSVersion, &rec.AppVersion,
		&rec.DeviceRole, &remoteExec, &execProfStr, &rec.ExecutionManifestSHA256,
		&panicHalted, &rec.LeaseExpiresAt, &rec.LastHeartbeatAt, &rec.MeshNodeID,
		&manifestStr, &rec.CapabilitiesSHA256, &rec.ActionsSHA256,
		&edgeStr, &fg, &rec.ActiveSurfaceAt, &online, &rec.LastHelloAt, &rec.CreatedAt, &rec.UpdatedAt,
	); err != nil {
		return NodeRecord{}, err
	}
	rec.RemoteExecEnabled = remoteExec == 1
	rec.PanicHalted = panicHalted == 1
	rec.ExecutionProfileJSON = json.RawMessage(execProfStr)
	rec.CapabilitiesManifestJSON = json.RawMessage(manifestStr)
	rec.EdgeFeaturesJSON = json.RawMessage(edgeStr)
	rec.AppForeground = fg == 1
	rec.Online = online == 1
	return rec, nil
}

func (s *Store) GetNode(ctx context.Context, deviceID string) (NodeRecord, bool, error) {
	if s == nil || s.db == nil {
		return NodeRecord{}, false, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	row := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT `+nodeSelectColumns+`
		FROM device_node
		WHERE device_id = ?`,
		strings.TrimSpace(deviceID),
	)
	rec, err := scanNodeRecord(row)
	if errors.Is(err, sql.ErrNoRows) {
		return NodeRecord{}, false, nil
	}
	if err != nil {
		return NodeRecord{}, false, classifyDBErr("get device node", err)
	}
	return rec, true, nil
}

func (s *Store) ListNodes(ctx context.Context, ownerID string) ([]NodeRecord, error) {
	if s == nil || s.db == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT `+nodeSelectColumns+`
		FROM device_node
		WHERE owner_id = ?
		ORDER BY online DESC, app_foreground DESC, device_id ASC`,
		strings.TrimSpace(ownerID),
	)
	if err != nil {
		return nil, classifyDBErr("list device nodes", err)
	}
	defer func() { _ = rows.Close() }()

	var out []NodeRecord
	for rows.Next() {
		rec, scanErr := scanNodeRecord(rows)
		if scanErr != nil {
			return nil, classifyDBErr("scan device node", scanErr)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate device nodes", err)
	}
	return out, nil
}

func (s *Store) GetCapability(ctx context.Context, deviceID, capabilityID string) (CapabilityRecord, bool, error) {
	if s == nil || s.db == nil {
		return CapabilityRecord{}, false, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	var rec CapabilityRecord
	var osSupp, ownerEn int
	var cfgStr string
	var actionsSHA, execSHA string
	err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT c.device_id, c.capability_id, c.os_supported, c.os_permission, c.owner_enabled,
		       c.policy, c.hazard_class, c.config_json, c.manifest_sha256, c.approved_at,
		       c.approved_by, c.approval_token_id, c.updated_at, n.actions_sha256, n.execution_manifest_sha256
		FROM device_node_capability c
		JOIN device_node n ON n.device_id = c.device_id
		WHERE c.device_id = ? AND c.capability_id = ?`,
		strings.TrimSpace(deviceID), strings.TrimSpace(capabilityID),
	).Scan(
		&rec.DeviceID, &rec.CapabilityID, &osSupp, &rec.OSPermission, &ownerEn,
		&rec.Policy, &rec.HazardClass, &cfgStr, &rec.ManifestSHA256, &rec.ApprovedAt,
		&rec.ApprovedBy, &rec.ApprovalTokenID, &rec.UpdatedAt, &actionsSHA, &execSHA,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return CapabilityRecord{}, false, nil
	}
	if err != nil {
		return CapabilityRecord{}, false, classifyDBErr("get device capability", err)
	}
	spec, _ := LookupCapability(rec.CapabilityID)
	rec.OSSupported = osSupp == 1
	rec.OwnerEnabled = ownerEn == 1
	rec.DefaultPolicy = spec.DefaultPolicy
	rec.ConfigJSON = json.RawMessage(cfgStr)
	if rec.CapabilityID == CapCommandsDesktopAction && rec.ManifestSHA256 != "" && rec.ManifestSHA256 != actionsSHA {
		rec.ManifestDrift = true
	}
	if IsRemoteExecutionCapability(rec.CapabilityID) && rec.ManifestSHA256 != "" && rec.ManifestSHA256 != execSHA {
		rec.ManifestDrift = true
	}
	return rec, true, nil
}

func (s *Store) ListCapabilities(ctx context.Context, deviceID string) ([]CapabilityRecord, error) {
	if s == nil || s.db == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	deviceID = strings.TrimSpace(deviceID)
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT c.device_id, c.capability_id, c.os_supported, c.os_permission, c.owner_enabled,
		       c.policy, c.hazard_class, c.config_json, c.manifest_sha256, c.approved_at,
		       c.approved_by, c.approval_token_id, c.updated_at, n.actions_sha256, n.execution_manifest_sha256,
		       COALESCE((
		           SELECT r.approval_token_id
		           FROM device_node_enable_request r
		           WHERE r.device_id = c.device_id AND r.capability_id = c.capability_id AND r.state = 'pending'
		           ORDER BY r.created_at DESC
		           LIMIT 1
		       ), '')
		FROM device_node_capability c
		JOIN device_node n ON n.device_id = c.device_id
		WHERE c.device_id = ?
		ORDER BY c.capability_id ASC`,
		deviceID,
	)
	if err != nil {
		return nil, classifyDBErr("list device capabilities", err)
	}
	defer func() { _ = rows.Close() }()

	var out []CapabilityRecord
	for rows.Next() {
		var rec CapabilityRecord
		var osSupp, ownerEn int
		var cfgStr, actionsSHA, execSHA string
		if scanErr := rows.Scan(
			&rec.DeviceID, &rec.CapabilityID, &osSupp, &rec.OSPermission, &ownerEn,
			&rec.Policy, &rec.HazardClass, &cfgStr, &rec.ManifestSHA256, &rec.ApprovedAt,
			&rec.ApprovedBy, &rec.ApprovalTokenID, &rec.UpdatedAt, &actionsSHA, &execSHA, &rec.PendingTokenID,
		); scanErr != nil {
			return nil, classifyDBErr("scan device capability", scanErr)
		}
		spec, _ := LookupCapability(rec.CapabilityID)
		rec.OSSupported = osSupp == 1
		rec.OwnerEnabled = ownerEn == 1
		rec.DefaultPolicy = spec.DefaultPolicy
		rec.ConfigJSON = json.RawMessage(cfgStr)
		if rec.CapabilityID == CapCommandsDesktopAction && rec.ManifestSHA256 != "" && rec.ManifestSHA256 != actionsSHA {
			rec.ManifestDrift = true
		}
		if IsRemoteExecutionCapability(rec.CapabilityID) && rec.ManifestSHA256 != "" && rec.ManifestSHA256 != execSHA {
			rec.ManifestDrift = true
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate device capabilities", err)
	}
	return out, nil
}

func (s *Store) absentCapabilitiesTx(ctx context.Context, deviceID string, seen map[string]bool) ([]string, error) {
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, `SELECT capability_id FROM device_node_capability WHERE device_id = ?`, deviceID)
	if err != nil {
		return nil, classifyDBErr("list existing capabilities", err)
	}
	defer func() { _ = rows.Close() }()
	var absent []string
	for rows.Next() {
		var capID string
		if scanErr := rows.Scan(&capID); scanErr != nil {
			return nil, classifyDBErr("scan existing capability", scanErr)
		}
		if !seen[capID] {
			absent = append(absent, capID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate existing capabilities", err)
	}
	return absent, nil
}

func validateCapabilityEnableInput(capID, policy string, cfgRaw json.RawMessage) (resolvedPolicy, resolvedCfg string, err error) {
	spec, ok := LookupCapability(capID)
	if !ok {
		return "", "", errorf(ErrorCodeInvalidArgument, "unknown capability %q", capID)
	}
	if strings.TrimSpace(policy) == "" {
		policy = spec.DefaultPolicy
	}
	if !ValidPolicy(policy) {
		return "", "", errorf(ErrorCodeInvalidArgument, "invalid policy %q", policy)
	}
	if spec.PolicyLocked && policy != PolicyAskEachTime {
		return "", "", errorf(ErrorCodeInvalidArgument, "capability %q policy is locked to %q", capID, PolicyAskEachTime)
	}
	if spec.ForbidAllowedPolicy && policy == PolicyAllowed {
		return "", "", errorf(ErrorCodeInvalidArgument, "capability %q forbids policy %q", capID, PolicyAllowed)
	}
	cfgStr := "{}"
	if len(cfgRaw) > 0 && strings.TrimSpace(string(cfgRaw)) != "" {
		if !json.Valid(cfgRaw) {
			return "", "", newErr(ErrorCodeInvalidArgument, "capability config must be valid JSON")
		}
		cfgStr = string(normalizeRawJSON(cfgRaw))
	}
	return policy, cfgStr, nil
}

func manifestDigestForCapability(node *NodeRecord, capID string) string {
	if capID == CapCommandsDesktopAction {
		return node.ActionsSHA256
	}
	if IsRemoteExecutionCapability(capID) {
		return node.ExecutionManifestSHA256
	}
	return node.CapabilitiesSHA256
}

type enableDigestPayload struct {
	DeviceID       string `json:"device_id"`
	CapabilityID   string `json:"capability_id"`
	Policy         string `json:"policy"`
	ConfigSHA256   string `json:"config_sha256"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

func EnableApprovalDigest(deviceID, capabilityID, policy, cfgJSON, manifestSHA string) (digest, rawJSON string, err error) {
	raw, err := json.Marshal(enableDigestPayload{
		DeviceID:       deviceID,
		CapabilityID:   capabilityID,
		Policy:         policy,
		ConfigSHA256:   sha256Hex([]byte(cfgJSON)),
		ManifestSHA256: manifestSHA,
	})
	if err != nil {
		return "", "", fmt.Errorf("encode enable approval digest: %w", err)
	}
	return sha256Hex(raw), string(raw), nil
}

func (s *Store) CreateEnableRequest(ctx context.Context, deviceID, capabilityID, policy string, cfgRaw json.RawMessage, requestedBy string) (*EnableRequestRecord, *durable.ApprovalCard, error) {
	if s == nil || s.db == nil {
		return nil, nil, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	deviceID = strings.TrimSpace(deviceID)
	requestedBy = strings.TrimSpace(requestedBy)
	if deviceID == "" || requestedBy == "" {
		return nil, nil, newErr(ErrorCodeInvalidArgument, "device_id and requested_by are required")
	}
	policy, cfgStr, err := validateCapabilityEnableInput(capabilityID, policy, cfgRaw)
	if err != nil {
		return nil, nil, err
	}
	node, found, err := s.GetNode(ctx, deviceID)
	if err != nil {
		return nil, nil, err
	}
	if !found {
		return nil, nil, newErr(ErrorCodeNotFound, "device node not found")
	}
	capRec, capFound, err := s.GetCapability(ctx, deviceID, capabilityID)
	if err != nil {
		return nil, nil, err
	}
	if !capFound || !capRec.OSSupported {
		return nil, nil, errorf(ErrorCodeCapabilityUnsupported, "capability %q is not supported by device %q", capabilityID, deviceID)
	}
	manifestSHA := manifestDigestForCapability(&node, capabilityID)
	if capabilityID == CapCommandsDesktopAction && manifestSHA == "" {
		return nil, nil, errorf(ErrorCodeCapabilityUnsupported, "device %q has no declared desktop_actions", deviceID)
	}
	argsDigest, fullArgs, err := EnableApprovalDigest(deviceID, capabilityID, policy, cfgStr, manifestSHA)
	if err != nil {
		return nil, nil, err
	}
	reqID := newID("nreq_")
	tokenID := newID("aprncap_")
	now := s.nowUTC()
	expiresAt := now.Add(defaultEnableRequestTTL)

	card := &durable.ApprovalCard{
		TokenID:           tokenID,
		ApprovalID:        ApprovalToolPrefix + reqID,
		Kind:              durable.ApprovalKindDeviceGrant,
		RiskClass:         durable.ApprovalRiskTrustGrant,
		FreshApproval:     true,
		SignalName:        ApprovalToolPrefix + reqID,
		SessionID:         "system/node_cap/" + reqID,
		TurnID:            reqID,
		ToolName:          ApprovalToolPrefix + capabilityID,
		ToolVersion:       "v1",
		ArgumentsDigest:   argsDigest,
		Requester:         node.OwnerID,
		RequesterClass:    string(principal.ClassOwner),
		PersonaID:         "main",
		Channel:           durable.ApprovalChannelApp,
		CardText:          fmt.Sprintf("Enable capability %s (%s) on device %s", capabilityID, policy, deviceID),
		FullArgumentsText: &fullArgs,
		State:             durable.ApprovalCardStatePending,
		CreatedAt:         now,
		ExpiresAt:         expiresAt,
	}

	nowStr := formatUTCNano(now)
	expStr := formatUTCNano(expiresAt)
	err = dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		if _, execErr := conn.ExecContext(txCtx, `
			UPDATE device_node_enable_request
			SET state = 'expired', decided_at = ?
			WHERE device_id = ? AND capability_id = ? AND state = 'pending'`,
			nowStr, deviceID, capabilityID,
		); execErr != nil {
			return classifyDBErr("expire prior enable request", execErr)
		}
		if _, execErr := conn.ExecContext(txCtx, `
			INSERT INTO device_node_enable_request (
				id, device_id, capability_id, requested_policy, requested_config_json,
				manifest_sha256, approval_token_id, state, requested_by, expires_at, created_at, decided_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?, ?, '')`,
			reqID, deviceID, capabilityID, policy, cfgStr, manifestSHA, tokenID, requestedBy, expStr, nowStr,
		); execErr != nil {
			return classifyDBErr("insert enable request", execErr)
		}
		if s.approvalCards != nil {
			if cardErr := s.approvalCards.CreateCard(txCtx, card); cardErr != nil {
				return cardErr
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if s.onApprovalOpened != nil && s.approvalCards != nil {
		s.onApprovalOpened(ctx, card)
	}
	return &EnableRequestRecord{
		ID:                  reqID,
		DeviceID:            deviceID,
		CapabilityID:        capabilityID,
		RequestedPolicy:     policy,
		RequestedConfigJSON: json.RawMessage(cfgStr),
		ManifestSHA256:      manifestSHA,
		ApprovalTokenID:     tokenID,
		State:               EnableStatePending,
		RequestedBy:         requestedBy,
		ExpiresAt:           expStr,
		CreatedAt:           nowStr,
	}, card, nil
}

func (s *Store) EnableCapabilitySync(ctx context.Context, deviceID, capabilityID, policy string, cfgRaw json.RawMessage, approvedBy string) (CapabilityRecord, error) {
	if s == nil || s.db == nil {
		return CapabilityRecord{}, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	deviceID = strings.TrimSpace(deviceID)
	approvedBy = strings.TrimSpace(approvedBy)
	if deviceID == "" || approvedBy == "" {
		return CapabilityRecord{}, newErr(ErrorCodeInvalidArgument, "device_id and approved_by are required")
	}
	policy, cfgStr, err := validateCapabilityEnableInput(capabilityID, policy, cfgRaw)
	if err != nil {
		return CapabilityRecord{}, err
	}
	node, found, err := s.GetNode(ctx, deviceID)
	if err != nil {
		return CapabilityRecord{}, err
	}
	if !found {
		return CapabilityRecord{}, newErr(ErrorCodeNotFound, "device node not found")
	}
	capRec, capFound, err := s.GetCapability(ctx, deviceID, capabilityID)
	if err != nil {
		return CapabilityRecord{}, err
	}
	if !capFound || !capRec.OSSupported {
		return CapabilityRecord{}, errorf(ErrorCodeCapabilityUnsupported, "capability %q is not supported by device %q", capabilityID, deviceID)
	}
	manifestSHA := manifestDigestForCapability(&node, capabilityID)
	if capabilityID == CapCommandsDesktopAction && manifestSHA == "" {
		return CapabilityRecord{}, errorf(ErrorCodeCapabilityUnsupported, "device %q has no declared desktop_actions", deviceID)
	}
	nowStr := formatUTCNano(s.nowUTC())
	err = dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		if _, execErr := conn.ExecContext(txCtx, `
			UPDATE device_node_capability
			SET owner_enabled = 1, policy = ?, config_json = ?, manifest_sha256 = ?,
			    approved_at = ?, approved_by = ?, approval_token_id = '', updated_at = ?
			WHERE device_id = ? AND capability_id = ?`,
			policy, cfgStr, manifestSHA, nowStr, approvedBy, nowStr, deviceID, capabilityID,
		); execErr != nil {
			return classifyDBErr("enable capability", execErr)
		}
		if _, execErr := conn.ExecContext(txCtx, `
			UPDATE device_node_enable_request
			SET state = 'expired', decided_at = ?
			WHERE device_id = ? AND capability_id = ? AND state = 'pending'`,
			nowStr, deviceID, capabilityID,
		); execErr != nil {
			return classifyDBErr("cancel stale enable request", execErr)
		}
		return nil
	})
	if err != nil {
		return CapabilityRecord{}, err
	}
	if s.onPolicyUpdated != nil {
		s.onPolicyUpdated(ctx, deviceID, "approved")
	}
	updated, _, err := s.GetCapability(ctx, deviceID, capabilityID)
	return updated, err
}

func (s *Store) UpdatePolicySync(ctx context.Context, deviceID, capabilityID, policy string, cfgRaw json.RawMessage, approvedBy string) (CapabilityRecord, error) {
	if s == nil || s.db == nil {
		return CapabilityRecord{}, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	deviceID = strings.TrimSpace(deviceID)
	approvedBy = strings.TrimSpace(approvedBy)
	if deviceID == "" || approvedBy == "" {
		return CapabilityRecord{}, newErr(ErrorCodeInvalidArgument, "device_id and approved_by are required")
	}
	policy, cfgStr, err := validateCapabilityEnableInput(capabilityID, policy, cfgRaw)
	if err != nil {
		return CapabilityRecord{}, err
	}
	node, found, err := s.GetNode(ctx, deviceID)
	if err != nil {
		return CapabilityRecord{}, err
	}
	if !found {
		return CapabilityRecord{}, newErr(ErrorCodeNotFound, "device node not found")
	}
	capRec, capFound, err := s.GetCapability(ctx, deviceID, capabilityID)
	if err != nil {
		return CapabilityRecord{}, err
	}
	if !capFound || !capRec.OSSupported {
		return CapabilityRecord{}, errorf(ErrorCodeCapabilityUnsupported, "capability %q is not supported by device %q", capabilityID, deviceID)
	}
	if len(cfgRaw) == 0 && len(capRec.ConfigJSON) > 0 {
		cfgStr = string(capRec.ConfigJSON)
	}
	manifestSHA := manifestDigestForCapability(&node, capabilityID)
	nowStr := formatUTCNano(s.nowUTC())
	if _, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE device_node_capability
		SET policy = ?, config_json = ?, manifest_sha256 = ?,
		    approved_at = ?, approved_by = ?, updated_at = ?
		WHERE device_id = ? AND capability_id = ?`,
		policy, cfgStr, manifestSHA, nowStr, approvedBy, nowStr, deviceID, capabilityID,
	); err != nil {
		return CapabilityRecord{}, classifyDBErr("update capability policy", err)
	}
	if s.onPolicyUpdated != nil {
		s.onPolicyUpdated(ctx, deviceID, "approved")
	}
	updated, _, err := s.GetCapability(ctx, deviceID, capabilityID)
	return updated, err
}

func (s *Store) DisableCapability(ctx context.Context, deviceID, capabilityID string) error {
	if s == nil || s.db == nil {
		return newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	deviceID = strings.TrimSpace(deviceID)
	capabilityID = strings.TrimSpace(capabilityID)
	if _, ok := LookupCapability(capabilityID); !ok {
		return errorf(ErrorCodeInvalidArgument, "unknown capability %q", capabilityID)
	}
	nowStr := formatUTCNano(s.nowUTC())
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		res, execErr := conn.ExecContext(txCtx, `
			UPDATE device_node_capability
			SET owner_enabled = 0, updated_at = ?
			WHERE device_id = ? AND capability_id = ?`,
			nowStr, deviceID, capabilityID,
		)
		if execErr != nil {
			return classifyDBErr("disable capability", execErr)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return newErr(ErrorCodeNotFound, "device capability not found")
		}
		if _, execErr := conn.ExecContext(txCtx, `
			UPDATE device_node_enable_request
			SET state = 'rejected', decided_at = ?
			WHERE device_id = ? AND capability_id = ? AND state = 'pending'`,
			nowStr, deviceID, capabilityID,
		); execErr != nil {
			return classifyDBErr("cancel pending enable request", execErr)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if s.onPolicyUpdated != nil {
		s.onPolicyUpdated(ctx, deviceID, "disabled")
	}
	return nil
}

type workspaceDigestPayload struct {
	DeviceID       string `json:"device_id"`
	WorkspaceAlias string `json:"workspace_alias"`
	RootPath       string `json:"root_path"`
	ReadOnly       bool   `json:"read_only"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

func WorkspaceApprovalDigest(deviceID, alias, rootPath string, readOnly bool, manifestSHA string) (digest, rawJSON string, err error) {
	raw, err := json.Marshal(workspaceDigestPayload{
		DeviceID:       deviceID,
		WorkspaceAlias: alias,
		RootPath:       rootPath,
		ReadOnly:       readOnly,
		ManifestSHA256: manifestSHA,
	})
	if err != nil {
		return "", "", fmt.Errorf("encode workspace approval digest: %w", err)
	}
	return sha256Hex(raw), string(raw), nil
}

func (s *Store) GetWorkspace(ctx context.Context, deviceID, alias string) (WorkspaceRecord, bool, error) {
	if s == nil || s.db == nil {
		return WorkspaceRecord{}, false, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	var rec WorkspaceRecord
	var ro, en int
	var execSHA string
	err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT w.device_id, w.workspace_alias, w.label, w.root_path, w.read_only, w.sandbox_posture,
		       w.owner_enabled, w.manifest_sha256, w.approved_at, w.approved_by, w.approval_token_id,
		       w.updated_at, n.execution_manifest_sha256
		FROM device_node_workspace w
		JOIN device_node n ON n.device_id = w.device_id
		WHERE w.device_id = ? AND w.workspace_alias = ?`,
		strings.TrimSpace(deviceID), strings.TrimSpace(alias),
	).Scan(
		&rec.DeviceID, &rec.WorkspaceAlias, &rec.Label, &rec.RootPath, &ro, &rec.SandboxPosture,
		&en, &rec.ManifestSHA256, &rec.ApprovedAt, &rec.ApprovedBy, &rec.ApprovalTokenID,
		&rec.UpdatedAt, &execSHA,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return WorkspaceRecord{}, false, nil
	}
	if err != nil {
		return WorkspaceRecord{}, false, classifyDBErr("get device workspace", err)
	}
	rec.ReadOnly = ro == 1
	rec.OwnerEnabled = en == 1
	if rec.ManifestSHA256 != "" && rec.ManifestSHA256 != execSHA {
		rec.ManifestDrift = true
	}
	return rec, true, nil
}

func (s *Store) ListWorkspaces(ctx context.Context, deviceID string) ([]WorkspaceRecord, error) {
	if s == nil || s.db == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT w.device_id, w.workspace_alias, w.label, w.root_path, w.read_only, w.sandbox_posture,
		       w.owner_enabled, w.manifest_sha256, w.approved_at, w.approved_by, w.approval_token_id,
		       w.updated_at, n.execution_manifest_sha256
		FROM device_node_workspace w
		JOIN device_node n ON n.device_id = w.device_id
		WHERE w.device_id = ?
		ORDER BY w.workspace_alias ASC`,
		strings.TrimSpace(deviceID),
	)
	if err != nil {
		return nil, classifyDBErr("list device workspaces", err)
	}
	defer func() { _ = rows.Close() }()

	var out []WorkspaceRecord
	for rows.Next() {
		var rec WorkspaceRecord
		var ro, en int
		var execSHA string
		if scanErr := rows.Scan(
			&rec.DeviceID, &rec.WorkspaceAlias, &rec.Label, &rec.RootPath, &ro, &rec.SandboxPosture,
			&en, &rec.ManifestSHA256, &rec.ApprovedAt, &rec.ApprovedBy, &rec.ApprovalTokenID,
			&rec.UpdatedAt, &execSHA,
		); scanErr != nil {
			return nil, classifyDBErr("scan device workspace", scanErr)
		}
		rec.ReadOnly = ro == 1
		rec.OwnerEnabled = en == 1
		if rec.ManifestSHA256 != "" && rec.ManifestSHA256 != execSHA {
			rec.ManifestDrift = true
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate device workspaces", err)
	}
	return out, nil
}

func (s *Store) CreateWorkspaceApprovalRequest(ctx context.Context, deviceID, alias, requestedBy string) (*WorkspaceRecord, *durable.ApprovalCard, error) {
	if s == nil || s.db == nil {
		return nil, nil, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	deviceID = strings.TrimSpace(deviceID)
	alias = strings.TrimSpace(alias)
	requestedBy = strings.TrimSpace(requestedBy)
	if deviceID == "" || alias == "" || requestedBy == "" {
		return nil, nil, newErr(ErrorCodeInvalidArgument, "device_id, alias, and requested_by are required")
	}
	node, found, err := s.GetNode(ctx, deviceID)
	if err != nil {
		return nil, nil, err
	}
	if !found {
		return nil, nil, newErr(ErrorCodeNotFound, "device node not found")
	}
	ws, wsFound, err := s.GetWorkspace(ctx, deviceID, alias)
	if err != nil {
		return nil, nil, err
	}
	if !wsFound {
		return nil, nil, newErr(ErrorCodeNotFound, "device workspace not found")
	}
	argsDigest, fullArgs, err := WorkspaceApprovalDigest(deviceID, alias, ws.RootPath, ws.ReadOnly, node.ExecutionManifestSHA256)
	if err != nil {
		return nil, nil, err
	}
	reqID := newID("nws_")
	tokenID := newID("aprnws_")
	now := s.nowUTC()
	expiresAt := now.Add(defaultEnableRequestTTL)
	modeStr := "read-write"
	if ws.ReadOnly {
		modeStr = "read-only"
	}
	containment, containmentReason, _ := containmentFromNode(&node)
	card := &durable.ApprovalCard{
		TokenID:           tokenID,
		ApprovalID:        WorkspaceApprovalToolPrefix + reqID,
		Kind:              durable.ApprovalKindDeviceGrant,
		RiskClass:         durable.ApprovalRiskTrustGrant,
		FreshApproval:     true,
		SignalName:        WorkspaceApprovalToolPrefix + reqID,
		SessionID:         "system/node_ws/" + reqID,
		TurnID:            reqID,
		ToolName:          WorkspaceApprovalToolPrefix + alias,
		ToolVersion:       "v1",
		ArgumentsDigest:   argsDigest,
		Requester:         node.OwnerID,
		RequesterClass:    string(principal.ClassOwner),
		PersonaID:         "main",
		Channel:           durable.ApprovalChannelApp,
		CardText:          fmt.Sprintf("Approve workspace %s (%s, %s) on device %s\nContainment: %s", alias, ws.RootPath, modeStr, deviceID, containmentDisplay(containment, containmentReason)),
		FullArgumentsText: &fullArgs,
		State:             durable.ApprovalCardStatePending,
		CreatedAt:         now,
		ExpiresAt:         expiresAt,
	}
	nowStr := formatUTCNano(now)
	err = dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		if _, execErr := conn.ExecContext(txCtx, `
			UPDATE device_node_workspace
			SET approval_token_id = ?, updated_at = ?
			WHERE device_id = ? AND workspace_alias = ?`,
			tokenID, nowStr, deviceID, alias,
		); execErr != nil {
			return classifyDBErr("attach workspace approval token", execErr)
		}
		if s.approvalCards != nil {
			if cardErr := s.approvalCards.CreateCard(txCtx, card); cardErr != nil {
				return cardErr
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if s.onApprovalOpened != nil && s.approvalCards != nil {
		s.onApprovalOpened(ctx, card)
	}
	ws.ApprovalTokenID = tokenID
	ws.UpdatedAt = nowStr
	return &ws, card, nil
}

func (s *Store) ApproveWorkspaceSync(ctx context.Context, deviceID, alias, approvedBy string) (WorkspaceRecord, error) {
	if s == nil || s.db == nil {
		return WorkspaceRecord{}, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	deviceID = strings.TrimSpace(deviceID)
	alias = strings.TrimSpace(alias)
	approvedBy = strings.TrimSpace(approvedBy)
	if deviceID == "" || alias == "" || approvedBy == "" {
		return WorkspaceRecord{}, newErr(ErrorCodeInvalidArgument, "device_id, alias, and approved_by are required")
	}
	node, found, err := s.GetNode(ctx, deviceID)
	if err != nil {
		return WorkspaceRecord{}, err
	}
	if !found {
		return WorkspaceRecord{}, newErr(ErrorCodeNotFound, "device node not found")
	}
	nowStr := formatUTCNano(s.nowUTC())
	res, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE device_node_workspace
		SET owner_enabled = 1, manifest_sha256 = ?, approved_at = ?, approved_by = ?, approval_token_id = '', updated_at = ?
		WHERE device_id = ? AND workspace_alias = ?`,
		node.ExecutionManifestSHA256, nowStr, approvedBy, nowStr, deviceID, alias,
	)
	if err != nil {
		return WorkspaceRecord{}, classifyDBErr("approve device workspace", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return WorkspaceRecord{}, newErr(ErrorCodeNotFound, "device workspace not found")
	}
	if s.onPolicyUpdated != nil {
		s.onPolicyUpdated(ctx, deviceID, "workspace_approved")
	}
	ws, _, err := s.GetWorkspace(ctx, deviceID, alias)
	return ws, err
}

func (s *Store) DisableWorkspace(ctx context.Context, deviceID, alias string) (WorkspaceRecord, error) {
	if s == nil || s.db == nil {
		return WorkspaceRecord{}, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	deviceID = strings.TrimSpace(deviceID)
	alias = strings.TrimSpace(alias)
	if deviceID == "" || alias == "" {
		return WorkspaceRecord{}, newErr(ErrorCodeInvalidArgument, "device_id and alias are required")
	}
	nowStr := formatUTCNano(s.nowUTC())
	res, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE device_node_workspace
		SET owner_enabled = 0, updated_at = ?
		WHERE device_id = ? AND workspace_alias = ?`,
		nowStr, deviceID, alias,
	)
	if err != nil {
		return WorkspaceRecord{}, classifyDBErr("disable device workspace", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return WorkspaceRecord{}, newErr(ErrorCodeNotFound, "device workspace not found")
	}
	if s.onPolicyUpdated != nil {
		s.onPolicyUpdated(ctx, deviceID, "workspace_disabled")
	}
	ws, _, err := s.GetWorkspace(ctx, deviceID, alias)
	return ws, err
}

func (s *Store) OnResolved(ctx context.Context, card *durable.ApprovalCard, decision string) error {
	if s == nil || s.db == nil {
		return newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	if card == nil {
		return nil
	}
	if card.EffectiveKind() != durable.ApprovalKindDeviceGrant {
		return nil
	}
	if strings.HasPrefix(card.ApprovalID, WorkspaceApprovalToolPrefix) || strings.HasPrefix(card.ToolName, WorkspaceApprovalToolPrefix) {
		return s.onWorkspaceApprovalResolved(ctx, card, decision)
	}
	nowStr := formatUTCNano(s.nowUTC())
	actor := strings.TrimSpace(card.ResolvedBy)
	if actor == "" {
		actor = principal.OwnerID
	}

	var targetDeviceID string
	var notifyApproved bool
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var reqID, deviceID, capID, policy, cfgStr, manifestSHA, state string
		scanErr := conn.QueryRowContext(txCtx, `
			SELECT id, device_id, capability_id, requested_policy, requested_config_json, manifest_sha256, state
			FROM device_node_enable_request
			WHERE approval_token_id = ?`,
			card.TokenID,
		).Scan(&reqID, &deviceID, &capID, &policy, &cfgStr, &manifestSHA, &state)
		if errors.Is(scanErr, sql.ErrNoRows) {
			return nil
		}
		if scanErr != nil {
			return classifyDBErr("load enable request for settlement", scanErr)
		}
		if state != EnableStatePending {
			return nil
		}
		targetDeviceID = deviceID
		approved := strings.EqualFold(decision, "approve") ||
			strings.EqualFold(decision, "always") ||
			strings.EqualFold(decision, "approved")
		newState := EnableStateRejected
		if approved {
			newState = EnableStateApproved
		}
		if _, execErr := conn.ExecContext(txCtx, `
			UPDATE device_node_enable_request
			SET state = ?, decided_at = ?
			WHERE id = ? AND state = 'pending'`,
			newState, nowStr, reqID,
		); execErr != nil {
			return classifyDBErr("settle enable request", execErr)
		}
		if !approved {
			return nil
		}
		if _, execErr := conn.ExecContext(txCtx, `
			UPDATE device_node_capability
			SET owner_enabled = 1, policy = ?, config_json = ?, manifest_sha256 = ?,
			    approved_at = ?, approved_by = ?, approval_token_id = ?, updated_at = ?
			WHERE device_id = ? AND capability_id = ?`,
			policy, cfgStr, manifestSHA, nowStr, actor, card.TokenID, nowStr, deviceID, capID,
		); execErr != nil {
			return classifyDBErr("activate approved capability", execErr)
		}
		notifyApproved = true
		return nil
	})
	if err != nil {
		return err
	}
	if notifyApproved && targetDeviceID != "" && s.onPolicyUpdated != nil {
		s.onPolicyUpdated(ctx, targetDeviceID, "approved")
	}
	return nil
}

func (s *Store) onWorkspaceApprovalResolved(ctx context.Context, card *durable.ApprovalCard, decision string) error {
	nowStr := formatUTCNano(s.nowUTC())
	actor := strings.TrimSpace(card.ResolvedBy)
	if actor == "" {
		actor = principal.OwnerID
	}
	approved := strings.EqualFold(decision, "approve") ||
		strings.EqualFold(decision, "always") ||
		strings.EqualFold(decision, "approved")
	var payload workspaceDigestPayload
	if card.FullArgumentsText != nil && strings.TrimSpace(*card.FullArgumentsText) != "" {
		_ = json.Unmarshal([]byte(*card.FullArgumentsText), &payload)
	}
	var targetDeviceID string
	var drifted bool
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var deviceID, alias string
		scanErr := conn.QueryRowContext(txCtx, `
			SELECT device_id, workspace_alias
			FROM device_node_workspace
			WHERE approval_token_id = ?`,
			card.TokenID,
		).Scan(&deviceID, &alias)
		if errors.Is(scanErr, sql.ErrNoRows) {
			return nil
		}
		if scanErr != nil {
			return classifyDBErr("load workspace approval for settlement", scanErr)
		}
		targetDeviceID = deviceID
		if !approved {
			_, execErr := conn.ExecContext(txCtx, `
				UPDATE device_node_workspace
				SET approval_token_id = '', updated_at = ?
				WHERE device_id = ? AND workspace_alias = ?`,
				nowStr, deviceID, alias,
			)
			if execErr != nil {
				return classifyDBErr("reject workspace approval", execErr)
			}
			return nil
		}
		var currentExecSHA string
		if qErr := conn.QueryRowContext(txCtx, `SELECT execution_manifest_sha256 FROM device_node WHERE device_id = ?`, deviceID).Scan(&currentExecSHA); qErr != nil {
			return classifyDBErr("load node manifest digest for workspace settlement", qErr)
		}
		if payload.ManifestSHA256 == "" || currentExecSHA != payload.ManifestSHA256 {
			if _, clrErr := conn.ExecContext(txCtx, `
				UPDATE device_node_workspace
				SET approval_token_id = '', updated_at = ?
				WHERE device_id = ? AND workspace_alias = ?`,
				nowStr, deviceID, alias,
			); clrErr != nil {
				return classifyDBErr("clear drifted workspace approval", clrErr)
			}
			drifted = true
			return nil
		}
		if _, execErr := conn.ExecContext(txCtx, `
			UPDATE device_node_workspace
			SET owner_enabled = 1, manifest_sha256 = ?, approved_at = ?, approved_by = ?, approval_token_id = ?, updated_at = ?
			WHERE device_id = ? AND workspace_alias = ?`,
			payload.ManifestSHA256, nowStr, actor, card.TokenID, nowStr, deviceID, alias,
		); execErr != nil {
			return classifyDBErr("activate approved workspace", execErr)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if drifted {
		return newErr(ErrorCodeManifestDrift, "workspace execution manifest changed while approval was pending")
	}
	if approved && targetDeviceID != "" && s.onPolicyUpdated != nil {
		s.onPolicyUpdated(ctx, targetDeviceID, "workspace_approved")
	}
	return nil
}

func (s *Store) OnTerminal(ctx context.Context, card *durable.ApprovalCard, state string) error {
	if s == nil || s.db == nil {
		return newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	if card == nil {
		return nil
	}
	if card.EffectiveKind() != durable.ApprovalKindDeviceGrant {
		return nil
	}
	if strings.HasPrefix(card.ApprovalID, WorkspaceApprovalToolPrefix) || strings.HasPrefix(card.ToolName, WorkspaceApprovalToolPrefix) {
		nowStr := formatUTCNano(s.nowUTC())
		_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
			UPDATE device_node_workspace
			SET approval_token_id = '', updated_at = ?
			WHERE approval_token_id = ? AND owner_enabled = 0`,
			nowStr, card.TokenID,
		)
		if err != nil {
			return classifyDBErr("clear terminal workspace approval token", err)
		}
		return nil
	}
	targetState := EnableStateExpired
	if strings.EqualFold(state, durable.ApprovalCardStateCancelled) {
		targetState = EnableStateRejected
	}
	nowStr := formatUTCNano(s.nowUTC())
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE device_node_enable_request
		SET state = ?, decided_at = ?
		WHERE approval_token_id = ? AND state = 'pending'`,
		targetState, nowStr, card.TokenID,
	)
	if err != nil {
		return classifyDBErr("mark terminal enable request", err)
	}
	return nil
}

func (s *Store) RecordUsageLog(ctx context.Context, rec *UsageLogRecord) (string, error) {
	if s == nil || s.db == nil || rec == nil {
		return "", newErr(ErrorCodeInvalidArgument, "nodes store and usage log record are required")
	}
	id := rec.ID
	if id == "" {
		id = newID("nlog_")
	}
	reqAt := rec.RequestedAt
	if reqAt == "" {
		reqAt = formatUTCNano(s.nowUTC())
	}
	summary := truncateRunes(rec.SummaryRedacted, maxSummaryRunes)
	if _, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO device_node_usage_log (
			id, owner_id, device_id, capability_id, action, intent_id, session_id, turn_id,
			persona_id, status, visible_indicator, tainted_output, summary_redacted, artifact_id,
			requested_at, completed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, rec.OwnerID, rec.DeviceID, rec.CapabilityID, rec.Action, rec.IntentID, rec.SessionID,
		rec.TurnID, rec.PersonaID, rec.Status, boolToInt(rec.VisibleIndicator), boolToInt(rec.TaintedOutput),
		summary, rec.ArtifactID, reqAt, rec.CompletedAt,
	); err != nil {
		return "", classifyDBErr("insert usage log", err)
	}
	return id, nil
}

func (s *Store) CompleteUsageLog(ctx context.Context, id, status string, tainted bool, summary, artifactID string) error {
	if s == nil || s.db == nil {
		return newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	nowStr := formatUTCNano(s.nowUTC())
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE device_node_usage_log
		SET status = ?, tainted_output = ?, summary_redacted = ?, artifact_id = ?, completed_at = ?
		WHERE id = ?`,
		status, boolToInt(tainted), truncateRunes(summary, maxSummaryRunes), artifactID, nowStr, id,
	)
	if err != nil {
		return classifyDBErr("complete usage log", err)
	}
	return nil
}

func (s *Store) AnonymizeMeetingUsageLogs(ctx context.Context, ownerID, meetingID string) error {
	if s == nil || s.db == nil {
		return newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	meetingID = strings.TrimSpace(meetingID)
	if ownerID == "" || meetingID == "" {
		return nil
	}
	sessionKey := "meeting:" + meetingID
	likePattern := "%" + meetingID + "%"
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE device_node_usage_log
		SET session_id = '', summary_redacted = 'erased'
		WHERE owner_id = ?
		  AND (session_id = ? OR summary_redacted LIKE ?)`,
		ownerID, sessionKey, likePattern,
	)
	if err != nil {
		return classifyDBErr("anonymize meeting usage logs", err)
	}
	return nil
}

type UsageLogFilter struct {
	OwnerID      string
	DeviceID     string
	CapabilityID string
	Status       string
	Limit        int
}

func (s *Store) ListUsageLogs(ctx context.Context, filter UsageLogFilter) ([]UsageLogRecord, error) {
	if s == nil || s.db == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	if filter.Limit < 0 {
		return nil, newErr(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if filter.Limit == 0 {
		filter.Limit = 50
	}
	if filter.Limit > 200 {
		filter.Limit = 200
	}
	query := `
		SELECT id, owner_id, device_id, capability_id, action, intent_id, session_id, turn_id,
		       persona_id, status, visible_indicator, tainted_output, summary_redacted, artifact_id,
		       requested_at, completed_at
		FROM device_node_usage_log
		WHERE owner_id = ?`
	args := []any{strings.TrimSpace(filter.OwnerID)}
	if d := strings.TrimSpace(filter.DeviceID); d != "" {
		query += " AND device_id = ?"
		args = append(args, d)
	}
	if c := strings.TrimSpace(filter.CapabilityID); c != "" {
		query += " AND capability_id = ?"
		args = append(args, c)
	}
	if st := strings.TrimSpace(filter.Status); st != "" {
		query += " AND status = ?"
		args = append(args, st)
	}
	query += " ORDER BY requested_at DESC, id DESC LIMIT ?"
	args = append(args, filter.Limit)

	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, classifyDBErr("list usage logs", err)
	}
	defer func() { _ = rows.Close() }()

	var out []UsageLogRecord
	for rows.Next() {
		var rec UsageLogRecord
		var vis, tainted int
		if scanErr := rows.Scan(
			&rec.ID, &rec.OwnerID, &rec.DeviceID, &rec.CapabilityID, &rec.Action,
			&rec.IntentID, &rec.SessionID, &rec.TurnID, &rec.PersonaID, &rec.Status,
			&vis, &tainted, &rec.SummaryRedacted, &rec.ArtifactID, &rec.RequestedAt, &rec.CompletedAt,
		); scanErr != nil {
			return nil, classifyDBErr("scan usage log", scanErr)
		}
		rec.VisibleIndicator = vis == 1
		rec.TaintedOutput = tainted == 1
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate usage logs", err)
	}
	return out, nil
}

func (s *Store) InsertEvent(ctx context.Context, ownerID, deviceID string, ev *EventFrame, retention time.Duration) (duplicate bool, err error) {
	if s == nil || s.db == nil || ev == nil {
		return false, newErr(ErrorCodeInvalidArgument, "nodes store and event are required")
	}
	if !ValidEventKind(ev.EventKind) {
		return false, errorf(ErrorCodeInvalidArgument, "unsupported event_kind %q", ev.EventKind)
	}
	dedupe := strings.TrimSpace(ev.DedupeKey)
	if dedupe == "" || len(dedupe) > 128 {
		return false, newErr(ErrorCodeInvalidArgument, "dedupe_key must be 1..128 bytes")
	}
	payload := ev.Payload
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	if !json.Valid(payload) || len(payload) > MaxEventPayloadLen {
		return false, newErr(ErrorCodeInvalidArgument, "event payload must be valid JSON <= 16384 bytes")
	}
	occurredAt := strings.TrimSpace(ev.OccurredAt)
	if occurredAt == "" {
		occurredAt = formatUTCNano(s.nowUTC())
	} else if _, pErr := parseUTCNano(occurredAt); pErr != nil {
		return false, newErr(ErrorCodeInvalidArgument, "invalid occurred_at timestamp")
	}
	now := s.nowUTC()
	if retention <= 0 {
		retention = 168 * time.Hour
	}
	res, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO device_node_event (
			id, owner_id, device_id, event_kind, dedupe_key, occurred_at, received_at,
			payload_json, payload_sha256, untrusted, consumed_proactive_at, expires_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, '', ?)
		ON CONFLICT(device_id, dedupe_key) DO NOTHING`,
		newID("nevt_"), strings.TrimSpace(ownerID), strings.TrimSpace(deviceID),
		ev.EventKind, dedupe, occurredAt, formatUTCNano(now),
		string(payload), sha256Hex(payload), formatUTCNano(now.Add(retention)),
	)
	if err != nil {
		return false, classifyDBErr("insert node event", err)
	}
	n, _ := res.RowsAffected()
	return n == 0, nil
}

func (s *Store) ListUnconsumedEvents(ctx context.Context, ownerID string, limit int) ([]EventRecord, error) {
	if s == nil || s.db == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	if limit < 0 {
		return nil, newErr(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = 100
	}
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, owner_id, device_id, event_kind, dedupe_key, occurred_at, received_at,
		       payload_json, payload_sha256, untrusted, consumed_proactive_at, expires_at
		FROM device_node_event
		WHERE owner_id = ? AND consumed_proactive_at = ''
		ORDER BY occurred_at ASC, id ASC
		LIMIT ?`,
		strings.TrimSpace(ownerID), limit,
	)
	if err != nil {
		return nil, classifyDBErr("list unconsumed events", err)
	}
	defer func() { _ = rows.Close() }()

	var out []EventRecord
	for rows.Next() {
		var rec EventRecord
		var payloadStr string
		var untrusted int
		if scanErr := rows.Scan(
			&rec.ID, &rec.OwnerID, &rec.DeviceID, &rec.EventKind, &rec.DedupeKey,
			&rec.OccurredAt, &rec.ReceivedAt, &payloadStr, &rec.PayloadSHA256,
			&untrusted, &rec.ConsumedProactiveAt, &rec.ExpiresAt,
		); scanErr != nil {
			return nil, classifyDBErr("scan node event", scanErr)
		}
		rec.PayloadJSON = json.RawMessage(payloadStr)
		rec.Untrusted = untrusted == 1
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyDBErr("iterate node events", err)
	}
	return out, nil
}

func (s *Store) MarkEventsConsumed(ctx context.Context, ids []string) error {
	if s == nil || s.db == nil {
		return newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	if len(ids) == 0 {
		return nil
	}
	nowStr := formatUTCNano(s.nowUTC())
	return dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		for _, id := range ids {
			if _, err := conn.ExecContext(txCtx, `
				UPDATE device_node_event
				SET consumed_proactive_at = ?
				WHERE id = ? AND consumed_proactive_at = ''`,
				nowStr, id,
			); err != nil {
				return classifyDBErr("mark event consumed", err)
			}
		}
		return nil
	})
}

func (s *Store) PurgeExpired(ctx context.Context, auditRetention time.Duration) error {
	if s == nil || s.db == nil {
		return newErr(ErrorCodeInvalidArgument, "nodes store must not be nil")
	}
	now := s.nowUTC()
	nowStr := formatUTCNano(now)
	auditCutoff := formatUTCNano(now.Add(-auditRetention))
	return dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		if _, err := conn.ExecContext(txCtx, `DELETE FROM device_node_event WHERE expires_at <= ?`, nowStr); err != nil {
			return classifyDBErr("purge expired node events", err)
		}
		if auditRetention > 0 {
			if _, err := conn.ExecContext(txCtx, `DELETE FROM device_node_usage_log WHERE requested_at <= ?`, auditCutoff); err != nil {
				return classifyDBErr("purge expired node usage logs", err)
			}
		}
		return nil
	})
}
