package nodes

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
)

type Module struct {
	svc *Service
}

func NewModule(svc *Service) (*Module, error) {
	if svc == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "nodes module requires a service")
	}
	return &Module{svc: svc}, nil
}

func (m *Module) Service() *Service { return m.svc }

func (m *Module) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: opCapabilityEnable, Handle: m.handleCapabilityEnable, Preview: m.previewCapabilityEnable},
		{ID: opCapabilityPolicy, Handle: m.handleCapabilityPolicy, Preview: m.previewCapabilityPolicy},
		{ID: opCapabilityDisable, Handle: m.handleCapabilityDisable},
		{ID: opWorkspaceApprove, Handle: m.handleWorkspaceApprove, Preview: m.previewWorkspaceApprove},
		{ID: opWorkspaceDisable, Handle: m.handleWorkspaceDisable},
		{ID: opPanic, Handle: m.handlePanic},
		{ID: opResume, Handle: m.handleResume, Preview: m.previewResume},
		{ID: opAudit, Handle: m.handleAudit},
		{ID: opList, Handle: m.handleList, DynamicPolicy: m.policyOwnerAudienceOnly},
		{ID: opCapture, Handle: m.handleCapture, DynamicPolicy: m.policyCapture},
		{ID: opSense, Handle: m.handleSense, DynamicPolicy: m.policySense},
		{ID: opQuery, Handle: m.handleQuery, DynamicPolicy: m.policyQuery},
		{ID: opCalendarWrite, Handle: m.handleCalendarWrite, DynamicPolicy: m.policyCalendarWrite},
		{ID: opMessageSend, Handle: m.handleMessageSend, Preview: m.previewMessageSend, DynamicPolicy: m.policyMessageSend},
		{ID: opCommand, Handle: m.handleCommand, DynamicPolicy: m.policyCommand},
		{ID: opDelete, Handle: m.handleDelete, Preview: m.previewDelete, DynamicPolicy: m.policyDelete},
	}
}

func ownerIDOf(call *operation.Call) string {
	if call != nil && strings.TrimSpace(call.Caller.PrincipalID) != "" {
		return strings.TrimSpace(call.Caller.PrincipalID)
	}
	return principal.OwnerID
}

func marshalResult(v any) (operation.Result, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return operation.Result{}, fmt.Errorf("encode operation result: %w", err)
	}
	return operation.Result{Data: raw}, nil
}

func denyErr(err error) error {
	code, _ := fault.CodeString(err)
	if code == "" {
		code = string(ErrorCodeCapabilityUnavailable)
	}
	return operation.NotPerformed(ErrorCode(code), err)
}

func (m *Module) policyOwnerAudienceOnly(_ context.Context, call *operation.Call) (operation.PolicyDecision, error) {
	if err := m.svc.checkPersonaOwnerAudience(call.Caller.AgentID); err != nil {
		return operation.PolicyDecision{}, err
	}
	return operation.PolicyDecision{Outcome: operation.PolicyAllow}, nil
}

func (m *Module) evaluateNodeDynamicPolicy(
	ctx context.Context,
	call *operation.Call,
	capID string,
	explicitDeviceID string,
	desktopActionID string,
	actionLabel string,
	extraLines []string,
	forceAsk bool,
) (operation.PolicyDecision, error) {
	if err := m.svc.checkPersonaOwnerAudience(call.Caller.AgentID); err != nil {
		m.svc.metrics.recordPolicyDenial(ctx, "", capID, string(ErrorCodeToolTierDenied))
		return operation.PolicyDecision{}, err
	}
	origDevice := originatingDeviceFromReplyContext(call.Caller.ReplyContext)
	resolved, err := m.svc.ResolveTargetDevice(ctx, ownerIDOf(call), capID, explicitDeviceID, origDevice, desktopActionID)
	if err != nil {
		code, _ := fault.CodeString(err)
		m.svc.metrics.recordPolicyDenial(ctx, "", capID, code)
		return operation.PolicyDecision{}, denyErr(err)
	}
	if capID == CapCommandsDesktopAction && resolved.DesktopAction != nil {
		var input struct {
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(call.Input, &input)
		if vErr := validateDesktopActionParams(resolved.DesktopAction, input.Params); vErr != nil {
			return operation.PolicyDecision{}, denyErr(vErr)
		}
		if resolved.DesktopAction.RiskClass == "destructive" ||
			resolved.DesktopAction.HazardClass == HazardSecurityCritical ||
			resolved.DesktopAction.HazardClass == HazardPhysicalIrreversible {
			forceAsk = true
		}
	}
	if forceAsk || resolved.Capability.Policy == PolicyAskEachTime {
		lines := make([]string, 0, 2+len(extraLines))
		lines = append(lines,
			fmt.Sprintf("Device: %s (%s/%s)", resolved.Node.DeviceID, resolved.Node.NodeClass, resolved.Node.OSPlatform),
			fmt.Sprintf("Capability: %s (%s)", capID, actionLabel),
		)
		lines = append(lines, extraLines...)
		return operation.PolicyDecision{
			Outcome:         operation.PolicyRequireApproval,
			ReasonCode:      "node_policy_ask_each_time",
			NoStandingGrant: true,
			FreshApproval:   true,
			PreviewLines:    lines,
		}, nil
	}
	return operation.PolicyDecision{Outcome: operation.PolicyAllow}, nil
}

func (m *Module) previewCapabilityEnable(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		DeviceID   string          `json:"device_id"`
		Capability string          `json:"capability"`
		Policy     string          `json:"policy"`
		Config     json.RawMessage `json:"config"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, newErr(ErrorCodeInvalidArgument, "invalid enable input")
	}
	policy, cfgStr, err := validateCapabilityEnableInput(in.Capability, in.Policy, in.Config)
	if err != nil {
		return operation.Preview{}, err
	}
	node, found, err := m.svc.store.GetNode(ctx, in.DeviceID)
	if err != nil {
		return operation.Preview{}, err
	}
	if !found {
		return operation.Preview{}, newErr(ErrorCodeNotFound, "device node not found")
	}
	capRec, capFound, err := m.svc.store.GetCapability(ctx, in.DeviceID, in.Capability)
	if err != nil {
		return operation.Preview{}, err
	}
	if !capFound || !capRec.OSSupported {
		return operation.Preview{}, errorf(ErrorCodeCapabilityUnsupported, "capability %q is not supported by device %q", in.Capability, in.DeviceID)
	}
	manifestSHA := manifestDigestForCapability(&node, in.Capability)
	digest, _, err := EnableApprovalDigest(in.DeviceID, in.Capability, policy, cfgStr, manifestSHA)
	if err != nil {
		return operation.Preview{}, err
	}
	return operation.Preview{
		Digest: digest,
		Lines: []string{
			fmt.Sprintf("Device: %s (%s/%s)", in.DeviceID, node.NodeClass, node.OSPlatform),
			"Enable capability: " + in.Capability,
			"Policy: " + policy,
			"Manifest digest: " + manifestSHA,
		},
	}, nil
}

func (m *Module) handleCapabilityEnable(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		DeviceID   string          `json:"device_id"`
		Capability string          `json:"capability"`
		Policy     string          `json:"policy"`
		Config     json.RawMessage `json:"config"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, newErr(ErrorCodeInvalidArgument, "invalid enable input")
	}
	rec, err := m.svc.store.EnableCapabilitySync(ctx, in.DeviceID, in.Capability, in.Policy, in.Config, ownerIDOf(call))
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(struct {
		DeviceID       string `json:"device_id"`
		CapabilityID   string `json:"capability_id"`
		OwnerEnabled   bool   `json:"owner_enabled"`
		Policy         string `json:"policy"`
		ManifestSHA256 string `json:"manifest_sha256"`
	}{
		DeviceID:       rec.DeviceID,
		CapabilityID:   rec.CapabilityID,
		OwnerEnabled:   rec.OwnerEnabled,
		Policy:         rec.Policy,
		ManifestSHA256: rec.ManifestSHA256,
	})
}

func (m *Module) previewCapabilityPolicy(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	return m.previewCapabilityEnable(ctx, call)
}

func (m *Module) handleCapabilityPolicy(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		DeviceID   string          `json:"device_id"`
		Capability string          `json:"capability"`
		Policy     string          `json:"policy"`
		Config     json.RawMessage `json:"config"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, newErr(ErrorCodeInvalidArgument, "invalid policy input")
	}
	rec, err := m.svc.store.UpdatePolicySync(ctx, in.DeviceID, in.Capability, in.Policy, in.Config, ownerIDOf(call))
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(struct {
		DeviceID       string `json:"device_id"`
		CapabilityID   string `json:"capability_id"`
		OwnerEnabled   bool   `json:"owner_enabled"`
		Policy         string `json:"policy"`
		ManifestSHA256 string `json:"manifest_sha256"`
	}{
		DeviceID:       rec.DeviceID,
		CapabilityID:   rec.CapabilityID,
		OwnerEnabled:   rec.OwnerEnabled,
		Policy:         rec.Policy,
		ManifestSHA256: rec.ManifestSHA256,
	})
}

func (m *Module) handleCapabilityDisable(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		DeviceID   string `json:"device_id"`
		Capability string `json:"capability"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, newErr(ErrorCodeInvalidArgument, "invalid disable input")
	}
	if err := m.svc.store.DisableCapability(ctx, in.DeviceID, in.Capability); err != nil {
		return operation.Result{}, err
	}
	return marshalResult(struct {
		DeviceID     string `json:"device_id"`
		CapabilityID string `json:"capability_id"`
		OwnerEnabled bool   `json:"owner_enabled"`
	}{
		DeviceID:     in.DeviceID,
		CapabilityID: in.Capability,
		OwnerEnabled: false,
	})
}

func (m *Module) previewWorkspaceApprove(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		DeviceID string `json:"device_id"`
		Alias    string `json:"alias"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, newErr(ErrorCodeInvalidArgument, "invalid workspace approve input")
	}
	node, found, err := m.svc.store.GetNode(ctx, in.DeviceID)
	if err != nil {
		return operation.Preview{}, err
	}
	if !found {
		return operation.Preview{}, newErr(ErrorCodeNotFound, "device node not found")
	}
	ws, wsFound, err := m.svc.store.GetWorkspace(ctx, in.DeviceID, in.Alias)
	if err != nil {
		return operation.Preview{}, err
	}
	if !wsFound {
		return operation.Preview{}, newErr(ErrorCodeNotFound, "device workspace not found")
	}
	digest, _, err := WorkspaceApprovalDigest(in.DeviceID, in.Alias, ws.RootPath, ws.ReadOnly, node.ExecutionManifestSHA256)
	if err != nil {
		return operation.Preview{}, err
	}
	containment, containmentReason, _ := containmentFromNode(&node)
	return operation.Preview{
		Digest: digest,
		Lines: []string{
			fmt.Sprintf("Device: %s (%s/%s)", in.DeviceID, node.DeviceRole, node.OSPlatform),
			fmt.Sprintf("Workspace: %s (%s)", ws.WorkspaceAlias, ws.RootPath),
			"Containment: " + containmentDisplay(containment, containmentReason),
			"Manifest digest: " + node.ExecutionManifestSHA256,
		},
	}, nil
}

func (m *Module) handleWorkspaceApprove(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		DeviceID string `json:"device_id"`
		Alias    string `json:"alias"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, newErr(ErrorCodeInvalidArgument, "invalid workspace approve input")
	}
	rec, err := m.svc.store.ApproveWorkspaceSync(ctx, in.DeviceID, in.Alias, ownerIDOf(call))
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(struct {
		DeviceID       string `json:"device_id"`
		WorkspaceAlias string `json:"workspace_alias"`
		OwnerEnabled   bool   `json:"owner_enabled"`
		ManifestSHA256 string `json:"manifest_sha256"`
	}{
		DeviceID:       rec.DeviceID,
		WorkspaceAlias: rec.WorkspaceAlias,
		OwnerEnabled:   rec.OwnerEnabled,
		ManifestSHA256: rec.ManifestSHA256,
	})
}

func (m *Module) handleWorkspaceDisable(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		DeviceID string `json:"device_id"`
		Alias    string `json:"alias"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, newErr(ErrorCodeInvalidArgument, "invalid workspace disable input")
	}
	rec, err := m.svc.store.DisableWorkspace(ctx, in.DeviceID, in.Alias)
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(struct {
		DeviceID       string `json:"device_id"`
		WorkspaceAlias string `json:"workspace_alias"`
		OwnerEnabled   bool   `json:"owner_enabled"`
	}{
		DeviceID:       rec.DeviceID,
		WorkspaceAlias: rec.WorkspaceAlias,
		OwnerEnabled:   rec.OwnerEnabled,
	})
}

func (m *Module) handlePanic(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		DeviceID string `json:"device_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, newErr(ErrorCodeInvalidArgument, "invalid panic input")
	}
	rec, err := m.svc.PanicDevice(ctx, ownerIDOf(call), in.DeviceID)
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(struct {
		DeviceID    string `json:"device_id"`
		PanicHalted bool   `json:"panic_halted"`
	}{
		DeviceID:    rec.DeviceID,
		PanicHalted: rec.PanicHalted,
	})
}

func (m *Module) previewResume(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		DeviceID string `json:"device_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, newErr(ErrorCodeInvalidArgument, "invalid resume input")
	}
	node, found, err := m.svc.store.GetNode(ctx, in.DeviceID)
	if err != nil {
		return operation.Preview{}, err
	}
	if !found {
		return operation.Preview{}, newErr(ErrorCodeNotFound, "device node not found")
	}
	return operation.Preview{
		Digest: sha256Hex([]byte("nodes.resume:" + node.DeviceID + ":" + node.ExecutionManifestSHA256)),
		Lines: []string{
			fmt.Sprintf("Resume remote execution on device %s (%s/%s)", node.DeviceID, node.DeviceRole, node.OSPlatform),
			"Manifest digest: " + node.ExecutionManifestSHA256,
		},
	}, nil
}

func (m *Module) handleResume(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		DeviceID string `json:"device_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, newErr(ErrorCodeInvalidArgument, "invalid resume input")
	}
	rec, err := m.svc.ResumeDevice(ctx, ownerIDOf(call), in.DeviceID)
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(struct {
		DeviceID    string `json:"device_id"`
		PanicHalted bool   `json:"panic_halted"`
	}{
		DeviceID:    rec.DeviceID,
		PanicHalted: rec.PanicHalted,
	})
}

func (m *Module) handleAudit(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		DeviceID   string `json:"device_id"`
		Capability string `json:"capability"`
		Status     string `json:"status"`
		Limit      int    `json:"limit"`
	}
	_ = json.Unmarshal(call.Input, &in)
	logs, err := m.svc.store.ListUsageLogs(ctx, UsageLogFilter{
		OwnerID:      ownerIDOf(call),
		DeviceID:     in.DeviceID,
		CapabilityID: in.Capability,
		Status:       in.Status,
		Limit:        in.Limit,
	})
	if err != nil {
		return operation.Result{}, err
	}
	if logs == nil {
		logs = []UsageLogRecord{}
	}
	return marshalResult(map[string]any{"rows": logs})
}

func (m *Module) handleList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		All bool `json:"all"`
	}
	_ = json.Unmarshal(call.Input, &in)
	includeAll := in.All && call.Caller.Surface != operation.SurfaceAgent
	allNodes, err := m.svc.store.ListNodes(ctx, ownerIDOf(call))
	if err != nil {
		return operation.Result{}, err
	}
	type capView struct {
		ID           string `json:"id"`
		Policy       string `json:"policy"`
		HazardClass  string `json:"hazard_class"`
		OwnerEnabled bool   `json:"owner_enabled,omitempty"`
		OSPermission string `json:"os_permission,omitempty"`
	}
	type nodeView struct {
		DeviceID         string          `json:"device_id"`
		ProtocolVersion  string          `json:"protocol_version"`
		NodeClass        string          `json:"node_class"`
		OSPlatform       string          `json:"os_platform"`
		Online           bool            `json:"online"`
		AppForeground    bool            `json:"app_foreground"`
		EdgeFeatures     json.RawMessage `json:"edge_features"`
		Capabilities     []capView       `json:"capabilities"`
		DesktopActionIDs []string        `json:"desktop_action_ids,omitempty"`
	}
	views := make([]nodeView, 0, len(allNodes))
	for i := range allNodes {
		n := &allNodes[i]
		active, _ := m.svc.isDeviceActive(ctx, n.DeviceID)
		if !active && !includeAll {
			continue
		}
		caps, cErr := m.svc.store.ListCapabilities(ctx, n.DeviceID)
		if cErr != nil {
			continue
		}
		capViews := make([]capView, 0, len(caps))
		desktopEnabled := false
		for j := range caps {
			c := &caps[j]
			if !includeAll && (!c.OSSupported || !c.OwnerEnabled || c.OSPermission != OSPermGranted || c.ManifestDrift) {
				continue
			}
			if c.CapabilityID == CapCommandsDesktopAction && c.OwnerEnabled && c.OSPermission == OSPermGranted && !c.ManifestDrift {
				desktopEnabled = true
			}
			v := capView{
				ID:          c.CapabilityID,
				Policy:      c.Policy,
				HazardClass: c.HazardClass,
			}
			if includeAll {
				v.OwnerEnabled = c.OwnerEnabled
				v.OSPermission = c.OSPermission
			}
			capViews = append(capViews, v)
		}
		var actionIDs []string
		if desktopEnabled || includeAll {
			var manifest NodeManifest
			if json.Unmarshal(n.CapabilitiesManifestJSON, &manifest) == nil {
				for _, a := range manifest.DesktopActions {
					actionIDs = append(actionIDs, a.ActionID)
				}
			}
		}
		views = append(views, nodeView{
			DeviceID:         n.DeviceID,
			ProtocolVersion:  n.ProtocolVersion,
			NodeClass:        n.NodeClass,
			OSPlatform:       n.OSPlatform,
			Online:           m.svc.isOnline(n),
			AppForeground:    n.AppForeground,
			EdgeFeatures:     n.EdgeFeaturesJSON,
			Capabilities:     capViews,
			DesktopActionIDs: actionIDs,
		})
	}
	return marshalResult(struct {
		Nodes []nodeView `json:"nodes"`
	}{Nodes: views})
}

func captureCapabilityForKind(kind string) string {
	if kind == "screen" {
		return CapScreenSnapshot
	}
	return CapCameraCapture
}

func (m *Module) policyCapture(ctx context.Context, call *operation.Call) (operation.PolicyDecision, error) {
	var in struct {
		Kind     string `json:"kind"`
		DeviceID string `json:"device_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.PolicyDecision{}, denyErr(newErr(ErrorCodeInvalidArgument, "invalid capture input"))
	}
	return m.evaluateNodeDynamicPolicy(ctx, call, captureCapabilityForKind(in.Kind), in.DeviceID, "", in.Kind, nil, false)
}

func (m *Module) handleCapture(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Kind            string `json:"kind"`
		DeviceID        string `json:"device_id"`
		Camera          string `json:"camera"`
		DurationSeconds int    `json:"duration_seconds"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, newErr(ErrorCodeInvalidArgument, "invalid capture input")
	}
	capID := captureCapabilityForKind(in.Kind)
	resolved, err := m.svc.ResolveTargetDevice(ctx, ownerIDOf(call), capID, in.DeviceID, originatingDeviceFromReplyContext(call.Caller.ReplyContext), "")
	if err != nil {
		return operation.Result{}, denyErr(err)
	}
	res, err := m.svc.DispatchCommand(ctx, &DispatchRequest{
		OwnerID:      ownerIDOf(call),
		DeviceID:     resolved.Node.DeviceID,
		NodeClass:    resolved.Node.NodeClass,
		CapabilityID: capID,
		Action:       in.Kind,
		Params:       call.Input,
		PolicyMode:   resolved.Capability.Policy,
		IntentID:     call.EffectIntentID,
		SessionID:    call.Caller.SessionID,
		TurnID:       call.Caller.TurnID,
		PersonaID:    call.Caller.AgentID,
		TaintedOut:   true,
	})
	if err != nil {
		return operation.Result{}, err
	}
	var meta struct {
		MediaType string `json:"media_type"`
		SizeBytes int64  `json:"size_bytes"`
		SHA256    string `json:"sha256"`
	}
	_ = json.Unmarshal(res.Data, &meta)
	return marshalResult(struct {
		DeviceID   string `json:"device_id"`
		Kind       string `json:"kind"`
		ArtifactID string `json:"artifact_id"`
		MediaType  string `json:"media_type"`
		SizeBytes  int64  `json:"size_bytes"`
		SHA256     string `json:"sha256"`
	}{
		DeviceID:   resolved.Node.DeviceID,
		Kind:       in.Kind,
		ArtifactID: res.ArtifactID,
		MediaType:  meta.MediaType,
		SizeBytes:  meta.SizeBytes,
		SHA256:     meta.SHA256,
	})
}

func senseCapabilityForKind(kind string) string {
	if kind == "health_summary" {
		return CapHealthSummary
	}
	return CapLocationCurrent
}

func (m *Module) policySense(ctx context.Context, call *operation.Call) (operation.PolicyDecision, error) {
	var in struct {
		Kind     string `json:"kind"`
		DeviceID string `json:"device_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.PolicyDecision{}, denyErr(newErr(ErrorCodeInvalidArgument, "invalid sense input"))
	}
	return m.evaluateNodeDynamicPolicy(ctx, call, senseCapabilityForKind(in.Kind), in.DeviceID, "", in.Kind, nil, false)
}

func (m *Module) handleSense(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Kind     string   `json:"kind"`
		DeviceID string   `json:"device_id"`
		Metrics  []string `json:"metrics"`
		Days     int      `json:"days"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, newErr(ErrorCodeInvalidArgument, "invalid sense input")
	}
	capID := senseCapabilityForKind(in.Kind)
	resolved, err := m.svc.ResolveTargetDevice(ctx, ownerIDOf(call), capID, in.DeviceID, originatingDeviceFromReplyContext(call.Caller.ReplyContext), "")
	if err != nil {
		return operation.Result{}, denyErr(err)
	}
	res, err := m.svc.DispatchCommand(ctx, &DispatchRequest{
		OwnerID:      ownerIDOf(call),
		DeviceID:     resolved.Node.DeviceID,
		NodeClass:    resolved.Node.NodeClass,
		CapabilityID: capID,
		Action:       in.Kind,
		Params:       call.Input,
		PolicyMode:   resolved.Capability.Policy,
		IntentID:     call.EffectIntentID,
		SessionID:    call.Caller.SessionID,
		TurnID:       call.Caller.TurnID,
		PersonaID:    call.Caller.AgentID,
		TaintCheck: func(data json.RawMessage) bool {
			if in.Kind == "health_summary" {
				return !isStrictNumericHealthData(data)
			}
			return !isCleanLocationData(data)
		},
	})
	if err != nil {
		return operation.Result{}, err
	}
	outData := res.Data
	if in.Kind == "health_summary" {
		filtered, fErr := filterAndValidateHealthSummary(res.Data, resolved.Capability.ConfigJSON)
		if fErr != nil {
			return operation.Result{}, fErr
		}
		outData = filtered
	}
	return marshalResult(struct {
		DeviceID string          `json:"device_id"`
		Kind     string          `json:"kind"`
		Data     json.RawMessage `json:"data"`
	}{
		DeviceID: resolved.Node.DeviceID,
		Kind:     in.Kind,
		Data:     outData,
	})
}

func queryCapabilityForKind(kind string) string {
	switch kind {
	case "contacts":
		return CapContactsSearch
	case "calendar":
		return CapCalendarRead
	case "messages":
		return CapMessagesSearch
	case "calls":
		return CapCallsSearch
	case "notifications":
		return CapNotificationsRelay
	default:
		return ""
	}
}

func (m *Module) policyQuery(ctx context.Context, call *operation.Call) (operation.PolicyDecision, error) {
	var in struct {
		Kind     string `json:"kind"`
		DeviceID string `json:"device_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.PolicyDecision{}, denyErr(newErr(ErrorCodeInvalidArgument, "invalid query input"))
	}
	capID := queryCapabilityForKind(in.Kind)
	forceAsk := in.Kind == "notifications"
	return m.evaluateNodeDynamicPolicy(ctx, call, capID, in.DeviceID, "", in.Kind, nil, forceAsk)
}

func (m *Module) handleQuery(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Kind     string `json:"kind"`
		DeviceID string `json:"device_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, newErr(ErrorCodeInvalidArgument, "invalid query input")
	}
	capID := queryCapabilityForKind(in.Kind)
	resolved, err := m.svc.ResolveTargetDevice(ctx, ownerIDOf(call), capID, in.DeviceID, originatingDeviceFromReplyContext(call.Caller.ReplyContext), "")
	if err != nil {
		return operation.Result{}, denyErr(err)
	}
	res, err := m.svc.DispatchCommand(ctx, &DispatchRequest{
		OwnerID:      ownerIDOf(call),
		DeviceID:     resolved.Node.DeviceID,
		NodeClass:    resolved.Node.NodeClass,
		CapabilityID: capID,
		Action:       in.Kind,
		Params:       call.Input,
		PolicyMode:   resolved.Capability.Policy,
		IntentID:     call.EffectIntentID,
		SessionID:    call.Caller.SessionID,
		TurnID:       call.Caller.TurnID,
		PersonaID:    call.Caller.AgentID,
		TaintedOut:   true,
	})
	if err != nil {
		return operation.Result{}, err
	}
	items := res.Data
	if len(items) == 0 {
		items = json.RawMessage(`[]`)
	}
	return marshalResult(struct {
		DeviceID string          `json:"device_id"`
		Kind     string          `json:"kind"`
		Items    json.RawMessage `json:"items"`
	}{
		DeviceID: resolved.Node.DeviceID,
		Kind:     in.Kind,
		Items:    items,
	})
}

func (m *Module) policyCalendarWrite(ctx context.Context, call *operation.Call) (operation.PolicyDecision, error) {
	var in struct {
		Mode     string `json:"mode"`
		DeviceID string `json:"device_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.PolicyDecision{}, denyErr(newErr(ErrorCodeInvalidArgument, "invalid calendar write input"))
	}
	return m.evaluateNodeDynamicPolicy(ctx, call, CapCalendarWrite, in.DeviceID, "", in.Mode, nil, false)
}

func (m *Module) handleCalendarWrite(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Mode     string `json:"mode"`
		DeviceID string `json:"device_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, newErr(ErrorCodeInvalidArgument, "invalid calendar write input")
	}
	resolved, err := m.svc.ResolveTargetDevice(ctx, ownerIDOf(call), CapCalendarWrite, in.DeviceID, originatingDeviceFromReplyContext(call.Caller.ReplyContext), "")
	if err != nil {
		return operation.Result{}, denyErr(err)
	}
	res, err := m.svc.DispatchCommand(ctx, &DispatchRequest{
		OwnerID:      ownerIDOf(call),
		DeviceID:     resolved.Node.DeviceID,
		NodeClass:    resolved.Node.NodeClass,
		CapabilityID: CapCalendarWrite,
		Action:       in.Mode,
		Params:       call.Input,
		PolicyMode:   resolved.Capability.Policy,
		IntentID:     call.EffectIntentID,
		SessionID:    call.Caller.SessionID,
		TurnID:       call.Caller.TurnID,
		PersonaID:    call.Caller.AgentID,
	})
	if err != nil {
		return operation.Result{}, err
	}
	var out struct {
		EventID string `json:"event_id"`
	}
	_ = json.Unmarshal(res.Data, &out)
	return marshalResult(struct {
		DeviceID string `json:"device_id"`
		EventID  string `json:"event_id"`
		Status   string `json:"status"`
	}{
		DeviceID: resolved.Node.DeviceID,
		EventID:  out.EventID,
		Status:   res.Status,
	})
}

func (m *Module) policyMessageSend(ctx context.Context, call *operation.Call) (operation.PolicyDecision, error) {
	var in struct {
		DeviceID  string `json:"device_id"`
		Recipient string `json:"recipient"`
		Text      string `json:"text"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.PolicyDecision{}, denyErr(newErr(ErrorCodeInvalidArgument, "invalid message send input"))
	}
	lines := []string{
		"Recipient: " + in.Recipient,
		"Message: " + in.Text,
	}
	return m.evaluateNodeDynamicPolicy(ctx, call, CapMessagesSend, in.DeviceID, "", "send", lines, true)
}

func (m *Module) previewMessageSend(_ context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		DeviceID  string `json:"device_id"`
		Recipient string `json:"recipient"`
		Text      string `json:"text"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, newErr(ErrorCodeInvalidArgument, "invalid message send input")
	}
	return operation.Preview{
		Digest: sha256Hex(call.Input),
		Lines: []string{
			"Recipient: " + in.Recipient,
			"Text: " + in.Text,
		},
	}, nil
}

func (m *Module) handleMessageSend(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		DeviceID  string `json:"device_id"`
		Recipient string `json:"recipient"`
		Text      string `json:"text"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, newErr(ErrorCodeInvalidArgument, "invalid message send input")
	}
	resolved, err := m.svc.ResolveTargetDevice(ctx, ownerIDOf(call), CapMessagesSend, in.DeviceID, originatingDeviceFromReplyContext(call.Caller.ReplyContext), "")
	if err != nil {
		return operation.Result{}, denyErr(err)
	}
	res, err := m.svc.DispatchCommand(ctx, &DispatchRequest{
		OwnerID:      ownerIDOf(call),
		DeviceID:     resolved.Node.DeviceID,
		NodeClass:    resolved.Node.NodeClass,
		CapabilityID: CapMessagesSend,
		Action:       "send",
		Params:       call.Input,
		PolicyMode:   PolicyAskEachTime,
		IntentID:     call.EffectIntentID,
		SessionID:    call.Caller.SessionID,
		TurnID:       call.Caller.TurnID,
		PersonaID:    call.Caller.AgentID,
	})
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(struct {
		DeviceID  string `json:"device_id"`
		Recipient string `json:"recipient"`
		Status    string `json:"status"`
	}{
		DeviceID:  resolved.Node.DeviceID,
		Recipient: in.Recipient,
		Status:    res.Status,
	})
}

func validateOpenURL(params json.RawMessage) error {
	var p struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return newErr(ErrorCodeInvalidArgument, "open_url requires params.url")
	}
	u, err := url.Parse(strings.TrimSpace(p.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return newErr(ErrorCodeInvalidArgument, "open_url allows only http:// or https:// URLs")
	}
	return nil
}

func (m *Module) policyCommand(ctx context.Context, call *operation.Call) (operation.PolicyDecision, error) {
	var in struct {
		Action          string          `json:"action"`
		DeviceID        string          `json:"device_id"`
		DesktopActionID string          `json:"desktop_action_id"`
		Params          json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.PolicyDecision{}, denyErr(newErr(ErrorCodeInvalidArgument, "invalid command input"))
	}
	if in.Action == "open_url" {
		if err := validateOpenURL(in.Params); err != nil {
			return operation.PolicyDecision{}, denyErr(err)
		}
	}
	capID := CapCommandsDevice
	forceAsk := in.Action == "clipboard_read"
	if in.Action == "desktop_action" {
		capID = CapCommandsDesktopAction
	}
	return m.evaluateNodeDynamicPolicy(ctx, call, capID, in.DeviceID, in.DesktopActionID, in.Action, nil, forceAsk)
}

type sliceSecretScreen struct {
	values []string
}

func (s sliceSecretScreen) Contains(text string) bool {
	for _, v := range s.values {
		if len(v) >= 4 && strings.Contains(text, v) {
			return true
		}
	}
	return false
}

func (m *Module) screenSensitiveOutput(raw json.RawMessage) error {
	text := string(raw)
	var vault secret.Screen
	if m.svc.secrets != nil {
		vault = sliceSecretScreen{values: m.svc.secrets()}
	}
	if pattern, matched := secret.MatchSensitive(text, vault); matched {
		return errorf(ErrorCodeSecretRedacted, "device output blocked because it contained sensitive secret material (%s)", pattern)
	}
	return nil
}

func (m *Module) handleCommand(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Action          string          `json:"action"`
		DeviceID        string          `json:"device_id"`
		DesktopActionID string          `json:"desktop_action_id"`
		Params          json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, newErr(ErrorCodeInvalidArgument, "invalid command input")
	}
	if in.Action == "open_url" {
		if err := validateOpenURL(in.Params); err != nil {
			return operation.Result{}, operation.NotPerformed(ErrorCodeInvalidArgument, err)
		}
	}
	capID := CapCommandsDevice
	if in.Action == "desktop_action" {
		capID = CapCommandsDesktopAction
	}
	resolved, err := m.svc.ResolveTargetDevice(ctx, ownerIDOf(call), capID, in.DeviceID, originatingDeviceFromReplyContext(call.Caller.ReplyContext), in.DesktopActionID)
	if err != nil {
		return operation.Result{}, denyErr(err)
	}
	if capID == CapCommandsDesktopAction && resolved.DesktopAction != nil {
		if vErr := validateDesktopActionParams(resolved.DesktopAction, in.Params); vErr != nil {
			return operation.Result{}, operation.NotPerformed(ErrorCodeInvalidArgument, vErr)
		}
	}
	tainted := in.Action == "clipboard_read" || in.Action == "desktop_action"
	res, err := m.svc.DispatchCommand(ctx, &DispatchRequest{
		OwnerID:      ownerIDOf(call),
		DeviceID:     resolved.Node.DeviceID,
		NodeClass:    resolved.Node.NodeClass,
		CapabilityID: capID,
		Action:       in.Action,
		Params:       call.Input,
		PolicyMode:   resolved.Capability.Policy,
		IntentID:     call.EffectIntentID,
		SessionID:    call.Caller.SessionID,
		TurnID:       call.Caller.TurnID,
		PersonaID:    call.Caller.AgentID,
		TaintedOut:   tainted,
	})
	if err != nil {
		return operation.Result{}, err
	}
	if tainted {
		if err := m.screenSensitiveOutput(res.Data); err != nil {
			if in.Action == "desktop_action" {
				return marshalResult(struct {
					DeviceID string          `json:"device_id"`
					Action   string          `json:"action"`
					Data     json.RawMessage `json:"data"`
				}{
					DeviceID: resolved.Node.DeviceID,
					Action:   in.Action,
					Data:     json.RawMessage(`{"redacted":true,"code":"node_secret_redacted"}`),
				})
			}
			return operation.Result{}, operation.NotPerformed(ErrorCodeSecretRedacted, err)
		}
	}
	data := res.Data
	if len(data) == 0 {
		data = json.RawMessage(`{}`)
	}
	return marshalResult(struct {
		DeviceID string          `json:"device_id"`
		Action   string          `json:"action"`
		Data     json.RawMessage `json:"data"`
	}{
		DeviceID: resolved.Node.DeviceID,
		Action:   in.Action,
		Data:     data,
	})
}

func deleteCapabilityForKind(kind string) string {
	if kind == "reminder" {
		return CapCommandsDevice
	}
	return CapCalendarWrite
}

func (m *Module) policyDelete(ctx context.Context, call *operation.Call) (operation.PolicyDecision, error) {
	var in struct {
		Kind     string `json:"kind"`
		ItemID   string `json:"item_id"`
		DeviceID string `json:"device_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.PolicyDecision{}, denyErr(newErr(ErrorCodeInvalidArgument, "invalid delete input"))
	}
	return m.evaluateNodeDynamicPolicy(ctx, call, deleteCapabilityForKind(in.Kind), in.DeviceID, "", "delete_"+in.Kind, nil, true)
}

func (m *Module) previewDelete(_ context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		Kind     string `json:"kind"`
		ItemID   string `json:"item_id"`
		DeviceID string `json:"device_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, newErr(ErrorCodeInvalidArgument, "invalid delete input")
	}
	return operation.Preview{
		Digest: sha256Hex(call.Input),
		Lines: []string{
			fmt.Sprintf("Delete %s: %s", in.Kind, in.ItemID),
		},
	}, nil
}

func (m *Module) handleDelete(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Kind     string `json:"kind"`
		ItemID   string `json:"item_id"`
		DeviceID string `json:"device_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, newErr(ErrorCodeInvalidArgument, "invalid delete input")
	}
	capID := deleteCapabilityForKind(in.Kind)
	resolved, err := m.svc.ResolveTargetDevice(ctx, ownerIDOf(call), capID, in.DeviceID, originatingDeviceFromReplyContext(call.Caller.ReplyContext), "")
	if err != nil {
		return operation.Result{}, denyErr(err)
	}
	_, err = m.svc.DispatchCommand(ctx, &DispatchRequest{
		OwnerID:      ownerIDOf(call),
		DeviceID:     resolved.Node.DeviceID,
		NodeClass:    resolved.Node.NodeClass,
		CapabilityID: capID,
		Action:       "delete_" + in.Kind,
		Params:       call.Input,
		PolicyMode:   PolicyAskEachTime,
		IntentID:     call.EffectIntentID,
		SessionID:    call.Caller.SessionID,
		TurnID:       call.Caller.TurnID,
		PersonaID:    call.Caller.AgentID,
	})
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(struct {
		DeviceID string `json:"device_id"`
		Kind     string `json:"kind"`
		ItemID   string `json:"item_id"`
		Deleted  bool   `json:"deleted"`
	}{
		DeviceID: resolved.Node.DeviceID,
		Kind:     in.Kind,
		ItemID:   in.ItemID,
		Deleted:  true,
	})
}

func (m *Module) ConsumeProactiveEvents(ctx context.Context, ownerID string, limit int) ([]EventRecord, error) {
	events, err := m.svc.store.ListUnconsumedEvents(ctx, ownerID, limit)
	if err != nil || len(events) == 0 {
		return events, err
	}
	ids := make([]string, len(events))
	for i := range events {
		ids[i] = events[i].ID
	}
	if err := m.svc.store.MarkEventsConsumed(ctx, ids); err != nil {
		return nil, err
	}
	return slices.Clone(events), nil
}

func filterAndValidateHealthSummary(raw, capConfigJSON json.RawMessage) (json.RawMessage, error) {
	if !isStrictNumericHealthData(raw) {
		return nil, newErr(ErrorCodeInvalidArgument, "health_summary payload must contain only numeric daily aggregates")
	}
	var cfg struct {
		Metrics []string `json:"metrics"`
	}
	if len(capConfigJSON) > 0 {
		_ = json.Unmarshal(capConfigJSON, &cfg)
	}
	if len(cfg.Metrics) == 0 {
		return raw, nil
	}
	allowed := make(map[string]bool, len(cfg.Metrics))
	for _, m := range cfg.Metrics {
		allowed[strings.TrimSpace(m)] = true
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, newErr(ErrorCodeInvalidArgument, "invalid health_summary JSON")
	}
	filterMap := func(src map[string]any) map[string]any {
		dst := make(map[string]any, len(src))
		for k, v := range src {
			if allowed[k] {
				dst[k] = v
			}
		}
		return dst
	}
	out := make(map[string]any, len(obj))
	for k, v := range obj {
		switch k {
		case "date", "period":
			out[k] = v
		case "metrics":
			if m, ok := v.(map[string]any); ok {
				out[k] = filterMap(m)
			}
		case "days":
			if arr, ok := v.([]any); ok {
				filteredDays := make([]any, 0, len(arr))
				for _, elem := range arr {
					dayObj, ok := elem.(map[string]any)
					if !ok {
						continue
					}
					dayOut := make(map[string]any, len(dayObj))
					for dk, dv := range dayObj {
						switch dk {
						case "date":
							dayOut[dk] = dv
						case "metrics":
							if dm, ok := dv.(map[string]any); ok {
								dayOut[dk] = filterMap(dm)
							}
						default:
							if allowed[dk] {
								dayOut[dk] = dv
							}
						}
					}
					filteredDays = append(filteredDays, dayOut)
				}
				out[k] = filteredDays
			}
		default:
			if allowed[k] {
				out[k] = v
			}
		}
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("encode filtered health summary: %w", err)
	}
	return encoded, nil
}
