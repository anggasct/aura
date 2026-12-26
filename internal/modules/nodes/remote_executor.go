package nodes

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type PreflightResult struct {
	DeviceID   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	Reason     string `json:"reason,omitempty"`
}

func RemoteCapabilityForTool(toolName string) string {
	trimmed := strings.TrimSpace(toolName)
	switch trimmed {
	case "read_file", "list_dir", "grep_search", "find_files", "inspect_image",
		"git_status", "git_diff", "git_log", "lsp_query":
		return CapRemoteWorkspaceRead
	case "write_file", "edit_file", "multi_edit", "delete_file", "move_file",
		"git_branch", "git_commit", "git_push":
		return CapRemoteWorkspaceWrite
	case "exec", "code_execute":
		return CapRemoteExec
	}
	if strings.HasPrefix(trimmed, "browser_") || strings.HasPrefix(trimmed, "desktop_") ||
		strings.HasPrefix(trimmed, "aura_browser_") || strings.HasPrefix(trimmed, "aura_desktop_") {
		return CapRemoteBrowserDesktop
	}
	return ""
}

func RemoteCapabilityForDefinition(def *tools.Definition) string {
	if def == nil {
		return ""
	}
	if capID := RemoteCapabilityForTool(def.Name); capID != "" {
		return capID
	}
	if strings.HasPrefix(def.Operation, "browser.") || strings.HasPrefix(def.Operation, "desktop.") {
		return CapRemoteBrowserDesktop
	}
	return ""
}

func (s *Service) deviceDisplayName(ctx context.Context, deviceID string) string {
	if s != nil && s.devices != nil {
		if dev, found, err := s.devices.GetDevice(ctx, deviceID); err == nil && found && dev != nil && strings.TrimSpace(dev.Name) != "" {
			return dev.Name
		}
	}
	return deviceID
}

func (s *Service) PreflightTarget(ctx context.Context, ownerID, deviceID, workspaceAlias string) (*PreflightResult, error) {
	if s == nil || s.store == nil {
		return &PreflightResult{DeviceID: deviceID, DeviceName: deviceID, Reason: "nodes service is unavailable"},
			newErr(ErrorCodeRemoteNodeOffline, "nodes service is unavailable")
	}
	devID := strings.TrimSpace(deviceID)
	name := s.deviceDisplayName(ctx, devID)
	node, found, err := s.store.GetNode(ctx, devID)
	if err != nil {
		return &PreflightResult{DeviceID: devID, DeviceName: name, Reason: "node lookup failed"}, err
	}
	if !found || node.OwnerID != strings.TrimSpace(ownerID) {
		return &PreflightResult{DeviceID: devID, DeviceName: name, Reason: "target node not found"},
			errorf(ErrorCodeRemoteNodeOffline, "target node %q not found", devID)
	}
	active, aErr := s.isDeviceActive(ctx, node.DeviceID)
	if aErr != nil || !active {
		return &PreflightResult{DeviceID: node.DeviceID, DeviceName: name, Reason: "device is revoked or inactive"},
			errorf(ErrorCodeRemoteNodeOffline, "device %q is revoked or inactive", node.DeviceID)
	}
	if node.PanicHalted {
		return &PreflightResult{DeviceID: node.DeviceID, DeviceName: name, Reason: "node is panic halted"},
			errorf(ErrorCodeNodeHalted, "device %q is panic halted", node.DeviceID)
	}
	if !node.RemoteExecEnabled {
		return &PreflightResult{DeviceID: node.DeviceID, DeviceName: name, Reason: "remote execution is disabled on this node"},
			errorf(ErrorCodeRemoteNodeCapabilityDisabled, "remote execution is disabled on device %q", node.DeviceID)
	}
	if !s.isOnline(&node) {
		return &PreflightResult{DeviceID: node.DeviceID, DeviceName: name, Reason: "node is offline or heartbeat lease expired"},
			errorf(ErrorCodeRemoteNodeOffline, "device %q is offline or heartbeat lease expired", node.DeviceID)
	}
	if wsAlias := strings.TrimSpace(workspaceAlias); wsAlias != "" {
		workspaces, wErr := s.store.ListWorkspaces(ctx, node.DeviceID)
		if wErr != nil {
			return &PreflightResult{DeviceID: node.DeviceID, DeviceName: name, Reason: "workspace lookup failed"}, wErr
		}
		matched := false
		for i := range workspaces {
			ws := &workspaces[i]
			if ws.WorkspaceAlias == wsAlias {
				if ws.ManifestDrift || node.ExecutionManifestSHA256 == "" || ws.ManifestSHA256 != node.ExecutionManifestSHA256 {
					return &PreflightResult{DeviceID: node.DeviceID, DeviceName: name, Reason: "workspace manifest drifted"},
						errorf(ErrorCodeRemoteNodeManifestDrift, "workspace %q manifest drifted on device %q", wsAlias, node.DeviceID)
				}
				if ws.OwnerEnabled {
					matched = true
				}
				break
			}
		}
		if !matched {
			return &PreflightResult{DeviceID: node.DeviceID, DeviceName: name, Reason: "workspace is not approved"},
				errorf(ErrorCodeRemoteWorkspaceUnapproved, "workspace %q is not approved on device %q", wsAlias, node.DeviceID)
		}
	}
	return &PreflightResult{DeviceID: node.DeviceID, DeviceName: name}, nil
}

type serviceRemoteExecutor struct {
	svc *Service
}

func (s *Service) RemoteExecutor() toolbroker.RemoteExecutor {
	return &serviceRemoteExecutor{svc: s}
}

func (e *serviceRemoteExecutor) EvaluateTarget(ctx context.Context, req *toolbroker.ToolRequest, def *tools.Definition) (toolbroker.RemoteTargetDecision, error) {
	if e == nil || e.svc == nil || e.svc.store == nil {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeRemoteNodeOffline, newErr(ErrorCodeRemoteNodeOffline, "nodes service is unavailable"))
	}
	if req == nil || !req.ExecutionTarget.IsNode() || !toolbroker.IsRemoteRoutableTool(def) {
		return toolbroker.RemoteTargetDecision{Routed: false}, nil
	}
	capID := RemoteCapabilityForDefinition(def)
	if capID == "" {
		return toolbroker.RemoteTargetDecision{Routed: false}, nil
	}
	if req.PrincipalClass != principal.ClassOwner || strings.TrimSpace(req.PrincipalID) == "" {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeToolTierDenied, newErr(ErrorCodeToolTierDenied, "remote node execution is restricted to authenticated owner principals"))
	}
	if err := e.svc.checkPersonaOwnerAudience(req.AgentID); err != nil {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeToolTierDenied, newErr(ErrorCodeToolTierDenied, err.Error()))
	}
	ownerID := strings.TrimSpace(req.PrincipalID)
	if e.svc.haltGate != nil {
		halted, hErr := e.svc.haltGate.IsHalted(ctx, ownerID)
		if hErr != nil || halted {
			return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeNodeHalted, newErr(ErrorCodeNodeHalted, "remote execution blocked: owner constitution is halted"))
		}
	}

	deviceID := strings.TrimSpace(req.ExecutionTarget.DeviceID)
	node, found, err := e.svc.store.GetNode(ctx, deviceID)
	if err != nil {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeRemoteNodeOffline, err)
	}
	if !found || node.OwnerID != ownerID {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeRemoteNodeOffline, errorf(ErrorCodeRemoteNodeOffline, "target node %q not found", deviceID))
	}
	active, aErr := e.svc.isDeviceActive(ctx, node.DeviceID)
	if aErr != nil || !active {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeRemoteNodeOffline, errorf(ErrorCodeRemoteNodeOffline, "target node %q is revoked or inactive", node.DeviceID))
	}
	if node.PanicHalted {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeNodeHalted, errorf(ErrorCodeNodeHalted, "target node %q is panic halted", node.DeviceID))
	}
	if !node.RemoteExecEnabled {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeRemoteNodeCapabilityDisabled, errorf(ErrorCodeRemoteNodeCapabilityDisabled, "remote execution is disabled on node %q", node.DeviceID))
	}
	if !e.svc.isOnline(&node) {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeRemoteNodeOffline, errorf(ErrorCodeRemoteNodeOffline, "target node %q is offline or heartbeat lease expired", node.DeviceID))
	}

	capRec, capFound, err := e.svc.store.GetCapability(ctx, node.DeviceID, capID)
	if err != nil {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeRemoteNodeCapabilityDisabled, err)
	}
	if !capFound || !capRec.OSSupported || capRec.OSPermission != OSPermGranted {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeRemoteNodeCapabilityDisabled, errorf(ErrorCodeRemoteNodeCapabilityDisabled, "capability %q is unavailable on node %q", capID, node.DeviceID))
	}
	if node.ExecutionManifestSHA256 == "" || capRec.ManifestDrift || capRec.ManifestSHA256 != node.ExecutionManifestSHA256 {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeRemoteNodeManifestDrift, errorf(ErrorCodeRemoteNodeManifestDrift, "execution manifest drifted on node %q; re-approval required", node.DeviceID))
	}
	if !capRec.OwnerEnabled {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeRemoteNodeCapabilityDisabled, errorf(ErrorCodeRemoteNodeCapabilityDisabled, "capability %q is disabled on node %q", capID, node.DeviceID))
	}
	if !ValidPolicy(capRec.Policy) {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeRemoteNodeCapabilityDisabled, errorf(ErrorCodeRemoteNodeCapabilityDisabled, "capability %q has invalid policy on node %q", capID, node.DeviceID))
	}
	if capRec.Policy == PolicyWhileInUse && !node.AppForeground {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeNodeNotInUse, errorf(ErrorCodeNodeNotInUse, "node %q app is not currently in use", node.DeviceID))
	}

	var resolvedWS *WorkspaceRecord
	requestedAlias := strings.TrimSpace(req.ExecutionTarget.WorkspaceAlias)
	workspaces, wErr := e.svc.store.ListWorkspaces(ctx, node.DeviceID)
	if wErr != nil {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeRemoteWorkspaceUnapproved, wErr)
	}
	approved := make([]WorkspaceRecord, 0, len(workspaces))
	for i := range workspaces {
		ws := workspaces[i]
		drifted := ws.ManifestDrift || (node.ExecutionManifestSHA256 != "" && ws.ManifestSHA256 != node.ExecutionManifestSHA256)
		if requestedAlias != "" && ws.WorkspaceAlias == requestedAlias {
			if drifted {
				return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeRemoteNodeManifestDrift, errorf(ErrorCodeRemoteNodeManifestDrift, "workspace %q manifest drifted on node %q", requestedAlias, node.DeviceID))
			}
			if !ws.OwnerEnabled {
				return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeRemoteWorkspaceUnapproved, errorf(ErrorCodeRemoteWorkspaceUnapproved, "workspace %q is not approved on node %q", requestedAlias, node.DeviceID))
			}
			cp := ws
			resolvedWS = &cp
			break
		}
		if ws.OwnerEnabled && !drifted {
			approved = append(approved, ws)
		}
	}

	requiresWorkspace := capID != CapRemoteBrowserDesktop
	if requestedAlias != "" && resolvedWS == nil {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeRemoteWorkspaceUnapproved, errorf(ErrorCodeRemoteWorkspaceUnapproved, "workspace %q is not approved on node %q", requestedAlias, node.DeviceID))
	}
	if resolvedWS == nil {
		switch len(approved) {
		case 1:
			cp := approved[0]
			resolvedWS = &cp
		case 0:
			if requiresWorkspace {
				return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeRemoteWorkspaceUnapproved, errorf(ErrorCodeRemoteWorkspaceUnapproved, "no approved workspace on node %q", node.DeviceID))
			}
		default:
			if requiresWorkspace {
				aliases := make([]string, 0, len(approved))
				for i := range approved {
					aliases = append(aliases, approved[i].WorkspaceAlias)
				}
				slices.Sort(aliases)
				return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeRemoteWorkspaceAmbiguous, errorf(ErrorCodeRemoteWorkspaceAmbiguous, "multiple approved workspaces on node %q (%s); specify workspace_alias", node.DeviceID, strings.Join(aliases, ", ")))
			}
		}
	}
	if resolvedWS != nil && capID == CapRemoteWorkspaceWrite && resolvedWS.ReadOnly {
		return toolbroker.RemoteTargetDecision{}, operation.NotPerformed(ErrorCodeRemoteWorkspaceUnapproved, errorf(ErrorCodeRemoteWorkspaceUnapproved, "workspace %q on node %q is read-only", resolvedWS.WorkspaceAlias, node.DeviceID))
	}

	deviceName := e.svc.deviceDisplayName(ctx, node.DeviceID)
	containment, containmentReason, _ := containmentFromNode(&node)
	accessMode := accessModeFromNode(&node)
	posture := sandboxPostureFromNode(&node)
	protocolMajor := protocolMajorFromNode(&node)
	wsAlias := ""
	wsRoot := ""
	if resolvedWS != nil {
		wsAlias = resolvedWS.WorkspaceAlias
		wsRoot = resolvedWS.RootPath
	}
	previewLines := []string{
		fmt.Sprintf("Target Node: %s (%s, %s)", deviceName, node.DeviceID, node.OSPlatform),
	}
	if wsAlias != "" {
		previewLines = append(previewLines, fmt.Sprintf("Workspace: %s (%s)", wsAlias, wsRoot))
	}
	previewLines = append(previewLines, "Containment: "+containmentDisplay(containment, containmentReason))
	isCommandCap := capID == CapRemoteExec
	if containment == ContainmentOpen && isCommandCap {
		previewLines = append(previewLines, fmt.Sprintf("This command can reach everything of your account on %s, not only your folders.", deviceName))
	}

	spec, _ := LookupCapability(capID)
	highRiskExec := isCommandCap && isHighRiskRemoteExecArgs(req.Arguments)
	openCommandRequiresAsk := containment == ContainmentOpen && isCommandCap
	wholeCommandRequiresAsk := accessMode == AccessModeWhole && isCommandCap
	requireApproval := capRec.Policy == PolicyAskEachTime ||
		capID == CapRemoteBrowserDesktop ||
		highRiskExec ||
		req.Tainted ||
		openCommandRequiresAsk ||
		wholeCommandRequiresAsk
	noStandingGrant := requireApproval
	exactDisplay := noStandingGrant || requireApproval

	return toolbroker.RemoteTargetDecision{
		Routed:                  true,
		DeviceID:                node.DeviceID,
		DeviceName:              deviceName,
		OSPlatform:              node.OSPlatform,
		WorkspaceAlias:          wsAlias,
		WorkspaceRootPath:       wsRoot,
		SandboxPosture:          posture,
		Containment:             containment,
		ContainmentReason:       containmentReason,
		AccessMode:              accessMode,
		ProtocolMajor:           protocolMajor,
		ExecutionManifestSHA256: node.ExecutionManifestSHA256,
		CapabilityID:            capID,
		PolicyMode:              capRec.Policy,
		VisibleIndicator:        spec.VisibleIndicator || capID == CapRemoteBrowserDesktop,
		RequireApproval:         requireApproval,
		NoStandingGrant:         noStandingGrant,
		ExactDisplay:            exactDisplay,
		PreviewLines:            previewLines,
	}, nil
}

var highRiskExecPattern = regexp.MustCompile(`(?i)(?:^|[\s;&|("'` + "`" + `])(?:rm\s+-[a-z]*[rf]|mkfs\b|dd\s+if=|curl\b|wget\b|nc\b|ncat\b|ssh\b|scp\b|sftp\b|chmod\b|chown\b|sudo\b|su\b)`)

func isHighRiskRemoteExecArgs(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	return highRiskExecPattern.Match(raw)
}

func (e *serviceRemoteExecutor) ExecuteRemote(
	ctx context.Context,
	req *toolbroker.ToolRequest,
	decision *toolbroker.RemoteTargetDecision,
	constraints approval.Constraints,
) (toolbroker.ToolResult, error) {
	if e == nil || e.svc == nil || e.svc.store == nil || req == nil || decision == nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeRemoteNodeOffline), newErr(ErrorCodeRemoteNodeOffline, "remote execution context is unavailable"))
	}
	s := e.svc
	start := s.clock()
	ownerID := strings.TrimSpace(req.PrincipalID)
	if ownerID == "" {
		ownerID = principal.OwnerID
	}
	if decision.Containment == ContainmentOpen && decision.CapabilityID == CapRemoteExec && !decision.OpenContainmentAllowed {
		_, _ = s.store.RecordUsageLog(ctx, &UsageLogRecord{
			OwnerID:          ownerID,
			DeviceID:         decision.DeviceID,
			CapabilityID:     decision.CapabilityID,
			Action:           req.ToolName,
			IntentID:         req.EffectIntentID,
			SessionID:        req.SessionID,
			TurnID:           req.TurnID,
			PersonaID:        req.AgentID,
			Status:           UsageStatusDenied,
			VisibleIndicator: decision.VisibleIndicator,
			SummaryRedacted:  "open containment command rejected without explicit authorization",
			CompletedAt:      formatUTCNano(s.clock()),
		})
		return toolbroker.ToolResult{}, toolbroker.NotPerformed("approval_required", errorf(ErrorCodeToolTierDenied, "open containment command on device %q requires explicit owner confirmation, Full access, or whole-device access", decision.DeviceID))
	}
	if s.transport == nil || !s.transport.IsDeviceOnline(decision.DeviceID) {
		_, _ = s.store.RecordUsageLog(ctx, &UsageLogRecord{
			OwnerID:          ownerID,
			DeviceID:         decision.DeviceID,
			CapabilityID:     decision.CapabilityID,
			Action:           req.ToolName,
			IntentID:         req.EffectIntentID,
			SessionID:        req.SessionID,
			TurnID:           req.TurnID,
			PersonaID:        req.AgentID,
			Status:           UsageStatusDeviceOffline,
			VisibleIndicator: decision.VisibleIndicator,
			SummaryRedacted:  "device offline before remote exec dispatch",
			CompletedAt:      formatUTCNano(s.clock()),
		})
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeRemoteNodeOffline), errorf(ErrorCodeRemoteNodeOffline, "device %q is offline or unreachable", decision.DeviceID))
	}
	if s.signer == nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeCapabilityUnavailable), newErr(ErrorCodeCapabilityUnavailable, "server signer is unavailable"))
	}

	commandID := newID("cmd_")
	intentID := strings.TrimSpace(req.EffectIntentID)
	if intentID == "" {
		intentID = newID("int_")
	}
	maxTTL := MaxCommandLeaseTTL
	if decision.CapabilityID == CapRemoteExec {
		maxTTL = MaxRemoteExecLeaseTTL
	}
	execTimeout := constraints.Timeout
	if execTimeout <= 0 {
		execTimeout = time.Duration(s.cfg.CommandTimeout)
	}
	if execTimeout <= 0 {
		execTimeout = 30 * time.Second
	}
	if execTimeout > MaxExecTimeout {
		execTimeout = MaxExecTimeout
	}
	leaseTTL := min(execTimeout, maxTTL)
	now := s.clock()
	args := req.Arguments
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	var execArgFlags struct {
		Background bool `json:"background"`
	}
	_ = json.Unmarshal(args, &execArgFlags)
	containment := strings.TrimSpace(decision.Containment)
	if containment == "" {
		containment = ContainmentOpen
	}
	accessMode := strings.TrimSpace(decision.AccessMode)
	if accessMode == "" {
		accessMode = AccessModeFolders
	}
	useV2 := decision.ProtocolMajor >= ProtocolMajorV2
	frameProto := ProtocolVersionV2
	frameType := FrameNodeExecV2
	timeoutMS := execTimeout.Milliseconds()
	if !useV2 {
		frameProto = ProtocolVersionV1
		frameType = FrameNodeExecV1
		if execTimeout > maxTTL {
			execTimeout = maxTTL
			timeoutMS = execTimeout.Milliseconds()
		}
	}
	execFrame := &ExecFrame{
		ProtocolVersion:  frameProto,
		IntentID:         intentID,
		CommandID:        commandID,
		DeviceID:         decision.DeviceID,
		CapabilityID:     decision.CapabilityID,
		ToolName:         req.ToolName,
		ToolVersion:      req.ToolVersion,
		WorkspaceAlias:   decision.WorkspaceAlias,
		Containment:      containment,
		AccessMode:       accessMode,
		Args:             args,
		ArgsSHA256:       CanonicalExecArgsHash(args),
		TimeoutMS:        timeoutMS,
		Background:       execArgFlags.Background,
		VisibleIndicator: decision.VisibleIndicator,
		IssuedAt:         formatUTCNano(now),
		ExpiresAt:        formatUTCNano(now.Add(leaseTTL)),
	}
	if err := SignExecLease(execFrame, s.signer.Sign); err != nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeInvalidArgument), err)
	}
	payload, err := json.Marshal(execFrame)
	if err != nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeInvalidArgument), fmt.Errorf("encode exec frame: %w", err))
	}

	logID, _ := s.store.RecordUsageLog(ctx, &UsageLogRecord{
		OwnerID:          ownerID,
		DeviceID:         decision.DeviceID,
		CapabilityID:     decision.CapabilityID,
		Action:           req.ToolName,
		IntentID:         intentID,
		SessionID:        req.SessionID,
		TurnID:           req.TurnID,
		PersonaID:        req.AgentID,
		Status:           UsageStatusDispatched,
		VisibleIndicator: decision.VisibleIndicator,
		TaintedOutput:    true,
		SummaryRedacted:  fmt.Sprintf("%s %s (%s)", decision.CapabilityID, req.ToolName, decision.WorkspaceAlias),
	})

	waiter := &inflightExecCommand{
		deviceID:  decision.DeviceID,
		commandID: commandID,
		intentID:  intentID,
		sessionID: req.SessionID,
		ownerID:   ownerID,
		resultCh:  make(chan inflightExecOutcome, 1),
	}
	s.mu.Lock()
	s.inflightExec[commandID] = waiter
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.inflightExec, commandID)
		s.mu.Unlock()
	}()

	hubFrame := &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    frameType,
		Payload: payload,
	}
	if sendErr := s.transport.SendToDevice(ctx, decision.DeviceID, hubFrame); sendErr != nil {
		if logID != "" {
			_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusDeviceOffline, true, "send failed before remote exec dispatch", "")
		}
		s.metrics.recordCommand(ctx, NodeClassDesktop, decision.CapabilityID, UsageStatusDeviceOffline, s.clock().Sub(start))
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeRemoteNodeOffline), errorf(ErrorCodeRemoteNodeOffline, "device %q is offline or unreachable", decision.DeviceID))
	}

	timer := time.NewTimer(execTimeout)
	defer timer.Stop()

	select {
	case outcome := <-waiter.resultCh:
		if outcome.err != nil {
			if logID != "" {
				_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusUnknown, true, outcome.err.Error(), "")
			}
			s.metrics.recordCommand(ctx, NodeClassDesktop, decision.CapabilityID, UsageStatusUnknown, s.clock().Sub(start))
			return toolbroker.ToolResult{}, outcome.err
		}
		res := outcome.result
		switch res.Status {
		case "succeeded":
			screened := s.screenRemoteOutput(res.Output)
			if logID != "" {
				artID := ""
				if len(res.ArtifactIDs) > 0 {
					artID = res.ArtifactIDs[0]
				}
				_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusSucceeded, res.WorkspaceTainted || res.Untrusted, "succeeded", artID)
			}
			s.metrics.recordCommand(ctx, NodeClassDesktop, decision.CapabilityID, UsageStatusSucceeded, s.clock().Sub(start))
			return toolbroker.ToolResult{
				ToolName:         req.ToolName,
				ToolVersion:      req.ToolVersion,
				Class:            toolbroker.ResultOK,
				Untrusted:        true,
				WorkspaceTainted: res.WorkspaceTainted,
				Truncated:        res.Truncated,
				Output:           screened,
			}, nil
		case "halted":
			if logID != "" {
				_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusDenied, true, "remote node halted", "")
			}
			s.metrics.recordCommand(ctx, NodeClassDesktop, decision.CapabilityID, UsageStatusDenied, s.clock().Sub(start))
			return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeNodeHalted), errorf(ErrorCodeNodeHalted, "device %q is panic halted", decision.DeviceID))
		case "workspace_denied":
			if logID != "" {
				_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusDenied, true, res.ErrorMessage, "")
			}
			s.metrics.recordCommand(ctx, NodeClassDesktop, decision.CapabilityID, UsageStatusDenied, s.clock().Sub(start))
			return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeRemoteWorkspaceUnapproved), errorf(ErrorCodeRemoteWorkspaceUnapproved, "remote workspace denied: %s", res.ErrorMessage))
		case "denied":
			if logID != "" {
				_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusDenied, true, res.ErrorMessage, "")
			}
			s.metrics.recordCommand(ctx, NodeClassDesktop, decision.CapabilityID, UsageStatusDenied, s.clock().Sub(start))
			if res.ErrorCode == string(ErrorCodeContainmentUnavailable) {
				return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeContainmentUnavailable), errorf(ErrorCodeContainmentUnavailable, "remote node refused locked execution: %s", res.ErrorMessage))
			}
			return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(ErrorCodeRemoteNodeCapabilityDisabled), errorf(ErrorCodeRemoteNodeCapabilityDisabled, "remote node denied execution: %s", res.ErrorMessage))
		case "timed_out":
			if logID != "" {
				_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusUnknown, true, "remote execution timed out", "")
			}
			s.metrics.recordCommand(ctx, NodeClassDesktop, decision.CapabilityID, UsageStatusUnknown, s.clock().Sub(start))
			return toolbroker.ToolResult{}, newErr(ErrorCodeOutcomeUnknown, "remote node execution timed out; outcome is unknown")
		default:
			if logID != "" {
				_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusFailed, true, res.ErrorMessage, "")
			}
			s.metrics.recordCommand(ctx, NodeClassDesktop, decision.CapabilityID, UsageStatusFailed, s.clock().Sub(start))
			msg := strings.TrimSpace(res.ErrorMessage)
			if msg == "" {
				msg = "remote node execution failed"
			}
			return toolbroker.ToolResult{}, newErr(ErrorCodeStorage, msg)
		}
	case <-timer.C:
		if logID != "" {
			_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusUnknown, true, "remote exec timed out after dispatch", "")
		}
		s.metrics.recordCommand(ctx, NodeClassDesktop, decision.CapabilityID, UsageStatusUnknown, s.clock().Sub(start))
		return toolbroker.ToolResult{}, newErr(ErrorCodeOutcomeUnknown, "remote node execution timed out after dispatch; outcome is unknown")
	case <-ctx.Done():
		if logID != "" {
			_ = s.store.CompleteUsageLog(ctx, logID, UsageStatusUnknown, true, "context cancelled after remote exec dispatch", "")
		}
		s.metrics.recordCommand(ctx, NodeClassDesktop, decision.CapabilityID, UsageStatusUnknown, s.clock().Sub(start))
		return toolbroker.ToolResult{}, newErr(ErrorCodeOutcomeUnknown, "remote node execution cancelled after dispatch; outcome is unknown")
	}
}

func (s *Service) screenRemoteOutput(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(`{}`)
	}
	text := secret.RedactSensitive(string(raw), nil)
	if s.secrets != nil {
		for _, sec := range s.secrets() {
			if sec != "" {
				text = strings.ReplaceAll(text, sec, "[REDACTED]")
			}
		}
	}
	if json.Valid([]byte(text)) {
		return json.RawMessage(text)
	}
	encoded, err := json.Marshal(map[string]string{"output": text})
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return encoded
}
