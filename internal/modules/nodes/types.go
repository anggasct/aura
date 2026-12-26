package nodes

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	ProtocolVersionV1 = "node.v1"
	ProtocolVersionV2 = "node.v2"
	ProtocolMajorV1   = 1
	ProtocolMajorV2   = 2
	utcNanoLayout     = "2006-01-02T15:04:05.000000000Z"

	NodeClassMobile        = "mobile"
	NodeClassDesktop       = "desktop"
	NodeClassWearable      = "wearable"
	NodeClassSpatialAR     = "spatial_ar"
	NodeClassSmartHome     = "smart_home"
	NodeClassEmbodiedRobot = "embodied_robot"

	RoleCompanion  = "companion"
	RoleExecutor   = "executor"
	RoleStandalone = "standalone"

	SandboxPostureLinuxLandlock = "linux_landlock"
	SandboxPostureHostOSCore    = "host_os_core"

	ContainmentLocked  = "locked"
	ContainmentOpen    = "open"
	ContainmentUnknown = "unknown"

	AccessModeFolders = "folders"
	AccessModeWhole   = "whole"

	SigAlgEd25519 = "ed25519"

	CapCameraCapture         = "camera.capture"
	CapScreenSnapshot        = "screen.snapshot"
	CapLocationCurrent       = "location.current"
	CapLocationPlaces        = "location.places"
	CapNotificationsRelay    = "notifications.relay"
	CapContactsSearch        = "contacts.search"
	CapCalendarRead          = "calendar.read"
	CapCalendarWrite         = "calendar.write"
	CapMessagesSearch        = "messages.search"
	CapMessagesSend          = "messages.send"
	CapCallsSearch           = "calls.search"
	CapHealthSummary         = "health.summary"
	CapCommandsDevice        = "commands.device"
	CapCommandsDesktopAction = "commands.desktop_action"
	CapAudioMeetingCapture   = "audio.meeting_capture"
	CapRemoteWorkspaceRead   = "remote.workspace_read"
	CapRemoteWorkspaceWrite  = "remote.workspace_write"
	CapRemoteExec            = "remote.exec"
	CapRemoteBrowserDesktop  = "remote.browser_desktop"
	CapLocalVisionGrounder   = "vision.grounder"

	PolicyAskEachTime = "ask_each_time"
	PolicyWhileInUse  = "while_in_use"
	PolicyAllowed     = "allowed"

	OSPermUnknown    = "unknown"
	OSPermGranted    = "granted"
	OSPermDenied     = "denied"
	OSPermRestricted = "restricted"
	OSPermRevoked    = "revoked"

	HazardInformational        = "informational"
	HazardReversibleEnv        = "reversible_env"
	HazardSecurityCritical     = "security_critical"
	HazardPhysicalIrreversible = "physical_irreversible"

	EnableStatePending  = "pending"
	EnableStateApproved = "approved"
	EnableStateRejected = "rejected"
	EnableStateExpired  = "expired"

	UsageStatusDispatched    = "dispatched"
	UsageStatusSucceeded     = "succeeded"
	UsageStatusDenied        = "denied"
	UsageStatusTimedOut      = "timed_out"
	UsageStatusDeviceOffline = "device_offline"
	UsageStatusUnknown       = "unknown"
	UsageStatusFailed        = "failed"

	EventLocationArrive     = "location.arrive"
	EventLocationLeave      = "location.leave"
	EventNotificationRelay  = "notification.relayed"
	EventDeviceState        = "device.state"
	EventDesktopActionEvent = "desktop.action_event"
	EventEdgeTriageResult   = "device.edge_triage_result"

	FrameNodeHello              = "node.hello"
	FrameNodeCapabilitiesUpdate = "node.capabilities.update"
	FrameNodeForegroundUpdate   = "node.foreground.update"
	FrameNodePolicyUpdated      = "node.policy.updated"
	FrameNodeCmdV1              = "node.cmd.v1"
	FrameNodeCmdResult          = "node.cmd.result"
	FrameNodeEventV1            = "node.event.v1"
	FrameNodeEventAck           = "node.event.ack"
	FrameEdgeTriageResult       = "device.edge_triage_result"
	FrameNodeHeartbeat          = "node.heartbeat"
	FrameNodeHeartbeatAck       = "node.heartbeat.ack"
	FrameNodeAbort              = "node.abort"
	FrameNodePresenceChanged    = "node.presence.changed"
	FrameNodeExecV1             = "node.exec.v1"
	FrameNodeExecV2             = "node.exec.v2"
	FrameNodeExecStream         = "node.exec.stream"
	FrameNodeExecResult         = "node.exec.result"
	FrameNodeDesktopRPC         = "node.desktop.rpc"
	FrameNodeDesktopRPCResult   = "node.desktop.rpc.result"
	FrameNodeDesktopPreview     = "node.desktop.preview"
	FrameNodeGrounderRPC        = "node.grounder.rpc"
	FrameNodeGrounderRPCResult  = "node.grounder.rpc.result"

	ApprovalToolPrefix          = "node_cap:"
	WorkspaceApprovalToolPrefix = "node_ws:"

	AbortScopeAll     = "all"
	AbortScopeCommand = "command"

	MaxCommandLeaseTTL       = 60 * time.Second
	MaxRemoteExecLeaseTTL    = 300 * time.Second
	MaxExecTimeout           = 24 * time.Hour
	MaxExecTimeoutMS         = int64(MaxExecTimeout / time.Millisecond)
	MaxStreamChunkBytes      = 16 * 1024
	MaxDesktopPreviewBytes   = 256 * 1024
	MaxGrounderPayloadBytes  = 512 * 1024
	DefaultHeartbeatInterval = 15 * time.Second
	DefaultHeartbeatLeaseTTL = 45 * time.Second
	DefaultLeaseSweepTick    = 10 * time.Second
	MaxEventPayloadLen       = 16384
)

type CapabilitySpec struct {
	ID                  string
	DefaultPolicy       string
	HazardClass         string
	VisibleIndicator    bool
	PolicyLocked        bool
	ForbidAllowedPolicy bool
}

var capabilityCatalog = map[string]CapabilitySpec{
	CapCameraCapture:         {ID: CapCameraCapture, DefaultPolicy: PolicyAskEachTime, HazardClass: HazardSecurityCritical, VisibleIndicator: true},
	CapScreenSnapshot:        {ID: CapScreenSnapshot, DefaultPolicy: PolicyAskEachTime, HazardClass: HazardSecurityCritical, VisibleIndicator: true},
	CapLocationCurrent:       {ID: CapLocationCurrent, DefaultPolicy: PolicyAllowed, HazardClass: HazardInformational, VisibleIndicator: true},
	CapLocationPlaces:        {ID: CapLocationPlaces, DefaultPolicy: PolicyAllowed, HazardClass: HazardInformational, VisibleIndicator: true},
	CapNotificationsRelay:    {ID: CapNotificationsRelay, DefaultPolicy: PolicyAllowed, HazardClass: HazardInformational},
	CapContactsSearch:        {ID: CapContactsSearch, DefaultPolicy: PolicyAllowed, HazardClass: HazardInformational},
	CapCalendarRead:          {ID: CapCalendarRead, DefaultPolicy: PolicyAllowed, HazardClass: HazardInformational},
	CapCalendarWrite:         {ID: CapCalendarWrite, DefaultPolicy: PolicyAllowed, HazardClass: HazardReversibleEnv},
	CapMessagesSearch:        {ID: CapMessagesSearch, DefaultPolicy: PolicyAskEachTime, HazardClass: HazardSecurityCritical},
	CapMessagesSend:          {ID: CapMessagesSend, DefaultPolicy: PolicyAskEachTime, HazardClass: HazardSecurityCritical, PolicyLocked: true},
	CapCallsSearch:           {ID: CapCallsSearch, DefaultPolicy: PolicyAskEachTime, HazardClass: HazardSecurityCritical},
	CapHealthSummary:         {ID: CapHealthSummary, DefaultPolicy: PolicyAllowed, HazardClass: HazardInformational},
	CapCommandsDevice:        {ID: CapCommandsDevice, DefaultPolicy: PolicyAllowed, HazardClass: HazardReversibleEnv},
	CapCommandsDesktopAction: {ID: CapCommandsDesktopAction, DefaultPolicy: PolicyAskEachTime, HazardClass: HazardReversibleEnv},
	CapAudioMeetingCapture:   {ID: CapAudioMeetingCapture, DefaultPolicy: PolicyAskEachTime, HazardClass: HazardSecurityCritical, VisibleIndicator: true, ForbidAllowedPolicy: true},
	CapRemoteWorkspaceRead:   {ID: CapRemoteWorkspaceRead, DefaultPolicy: PolicyAllowed, HazardClass: HazardInformational},
	CapRemoteWorkspaceWrite:  {ID: CapRemoteWorkspaceWrite, DefaultPolicy: PolicyAskEachTime, HazardClass: HazardReversibleEnv},
	CapRemoteExec:            {ID: CapRemoteExec, DefaultPolicy: PolicyAskEachTime, HazardClass: HazardSecurityCritical},
	CapRemoteBrowserDesktop:  {ID: CapRemoteBrowserDesktop, DefaultPolicy: PolicyAskEachTime, HazardClass: HazardSecurityCritical, VisibleIndicator: true, ForbidAllowedPolicy: true},
	CapLocalVisionGrounder:   {ID: CapLocalVisionGrounder, DefaultPolicy: PolicyWhileInUse, HazardClass: HazardInformational, VisibleIndicator: false},
}

func IsRemoteExecutionCapability(id string) bool {
	switch id {
	case CapRemoteWorkspaceRead, CapRemoteWorkspaceWrite, CapRemoteExec, CapRemoteBrowserDesktop:
		return true
	}
	return false
}

func ValidDeviceRole(role string) bool {
	switch role {
	case RoleCompanion, RoleExecutor, RoleStandalone:
		return true
	}
	return false
}

func ValidSandboxPosture(posture string) bool {
	switch posture {
	case SandboxPostureLinuxLandlock, SandboxPostureHostOSCore:
		return true
	}
	return false
}

func LookupCapability(id string) (CapabilitySpec, bool) {
	spec, ok := capabilityCatalog[id]
	return spec, ok
}

func ValidNodeClass(class string) bool {
	switch class {
	case NodeClassMobile, NodeClassDesktop, NodeClassWearable, NodeClassSpatialAR, NodeClassSmartHome, NodeClassEmbodiedRobot:
		return true
	}
	return false
}

func ValidOSPlatform(platform string) bool {
	switch platform {
	case "ios", "android", "macos", "linux", "windows":
		return true
	}
	return false
}

func ValidPolicy(policy string) bool {
	switch policy {
	case PolicyAskEachTime, PolicyWhileInUse, PolicyAllowed:
		return true
	}
	return false
}

func ValidOSPermission(perm string) bool {
	switch perm {
	case OSPermUnknown, OSPermGranted, OSPermDenied, OSPermRestricted, OSPermRevoked:
		return true
	}
	return false
}

func ValidHazardClass(h string) bool {
	switch h {
	case HazardInformational, HazardReversibleEnv, HazardSecurityCritical, HazardPhysicalIrreversible:
		return true
	}
	return false
}

func ValidEventKind(kind string) bool {
	switch kind {
	case EventLocationArrive, EventLocationLeave, EventNotificationRelay, EventDeviceState, EventDesktopActionEvent, EventEdgeTriageResult:
		return true
	}
	return false
}

func CapabilityForEventKind(kind string) string {
	switch kind {
	case EventLocationArrive, EventLocationLeave:
		return CapLocationPlaces
	case EventNotificationRelay:
		return CapNotificationsRelay
	case EventDesktopActionEvent:
		return CapCommandsDesktopAction
	default:
		return ""
	}
}

type EdgeFeatures struct {
	LocalSLM      bool     `json:"local_slm"`
	OfflineTriage bool     `json:"offline_triage"`
	Models        []string `json:"models"`
}

type ManifestCapability struct {
	ID           string          `json:"id"`
	OSSupported  bool            `json:"os_supported"`
	OSPermission string          `json:"os_permission"`
	HazardClass  string          `json:"hazard_class,omitempty"`
	Constraints  json.RawMessage `json:"constraints,omitempty"`
}

type DesktopAction struct {
	ActionID    string          `json:"action_id"`
	Summary     string          `json:"summary"`
	RiskClass   string          `json:"risk_class"`
	HazardClass string          `json:"hazard_class"`
	ArgsSchema  json.RawMessage `json:"args_schema,omitempty"`
}

type CapabilitiesFlags struct {
	LocalSLM bool `json:"local_slm"`
}

type ExecutionWorkspace struct {
	Alias    string `json:"alias"`
	Label    string `json:"label"`
	RootPath string `json:"root_path"`
	ReadOnly bool   `json:"read_only"`
}

type ExecutionProfile struct {
	SandboxPosture      string               `json:"sandbox_posture"`
	Containment         string               `json:"containment,omitempty"`
	ContainmentReason   string               `json:"containment_reason,omitempty"`
	ContainmentAt       string               `json:"containment_at,omitempty"`
	AccessMode          string               `json:"access_mode,omitempty"`
	MaxConcurrentTasks  int                  `json:"max_concurrent_tasks"`
	Workspaces          []ExecutionWorkspace `json:"workspaces"`
	SupportedToolGroups []string             `json:"supported_tool_groups,omitempty"`
}

type NodeManifest struct {
	ProtocolVersion   string               `json:"protocol_version"`
	ProtocolMajor     int                  `json:"protocol_major,omitempty"`
	NodeClass         string               `json:"node_class"`
	OSPlatform        string               `json:"os_platform"`
	OSVersion         string               `json:"os_version,omitempty"`
	AppVersion        string               `json:"app_version,omitempty"`
	AppForeground     bool                 `json:"app_foreground"`
	DeviceRole        string               `json:"device_role,omitempty"`
	RemoteExecEnabled bool                 `json:"remote_exec_enabled,omitempty"`
	MeshNodeID        string               `json:"mesh_node_id,omitempty"`
	ExecutionProfile  *ExecutionProfile    `json:"execution_profile,omitempty"`
	EdgeFeatures      EdgeFeatures         `json:"edge_features"`
	CapabilitiesFlags *CapabilitiesFlags   `json:"capabilities_flags,omitempty"`
	Capabilities      []ManifestCapability `json:"capabilities"`
	DesktopActions    []DesktopAction      `json:"desktop_actions,omitempty"`
}

func (m *NodeManifest) NormalizedEdgeFeatures() EdgeFeatures {
	ef := m.EdgeFeatures
	if m.CapabilitiesFlags != nil && m.CapabilitiesFlags.LocalSLM {
		ef.LocalSLM = true
	}
	if ef.Models == nil {
		ef.Models = []string{}
	}
	return ef
}

type canonicalCap struct {
	ID          string          `json:"id"`
	OSSupported bool            `json:"os_supported"`
	HazardClass string          `json:"hazard_class,omitempty"`
	Constraints json.RawMessage `json:"constraints,omitempty"`
}

type canonicalManifest struct {
	ProtocolVersion string          `json:"protocol_version"`
	NodeClass       string          `json:"node_class"`
	OSPlatform      string          `json:"os_platform"`
	Capabilities    []canonicalCap  `json:"capabilities"`
	DesktopActions  []DesktopAction `json:"desktop_actions"`
}

func CanonicalCapabilitiesDigest(m *NodeManifest) (string, error) {
	if m == nil {
		return "", newErr(ErrorCodeInvalidArgument, "manifest must not be nil")
	}
	caps := make([]canonicalCap, 0, len(m.Capabilities))
	for _, c := range m.Capabilities {
		caps = append(caps, canonicalCap{
			ID:          c.ID,
			OSSupported: c.OSSupported,
			HazardClass: c.HazardClass,
			Constraints: normalizeRawJSON(c.Constraints),
		})
	}
	slices.SortFunc(caps, func(a, b canonicalCap) int { return strings.Compare(a.ID, b.ID) })
	actions := sortedActions(m.DesktopActions)
	raw, err := canonicalJSON(canonicalManifest{
		ProtocolVersion: m.ProtocolVersion,
		NodeClass:       m.NodeClass,
		OSPlatform:      m.OSPlatform,
		Capabilities:    caps,
		DesktopActions:  actions,
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func CanonicalActionsDigest(actions []DesktopAction) (string, error) {
	if len(actions) == 0 {
		return "", nil
	}
	raw, err := canonicalJSON(sortedActions(actions))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

type canonicalExecManifest struct {
	DeviceRole          string               `json:"device_role"`
	SandboxPosture      string               `json:"sandbox_posture"`
	Containment         string               `json:"containment,omitempty"`
	MaxConcurrentTasks  int                  `json:"max_concurrent_tasks"`
	Workspaces          []ExecutionWorkspace `json:"workspaces"`
	SupportedToolGroups []string             `json:"supported_tool_groups"`
	RemoteCapabilities  []canonicalCap       `json:"remote_capabilities"`
}

func CanonicalExecutionManifestDigest(m *NodeManifest) (string, error) {
	if m == nil {
		return "", newErr(ErrorCodeInvalidArgument, "manifest must not be nil")
	}
	if m.ExecutionProfile == nil && !m.RemoteExecEnabled {
		return "", nil
	}
	role := strings.TrimSpace(m.DeviceRole)
	if role == "" {
		role = RoleCompanion
	}
	posture := SandboxPostureHostOSCore
	containment := ""
	maxTasks := 0
	var workspaces []ExecutionWorkspace
	var toolGroups []string
	if m.ExecutionProfile != nil {
		rawContainment := strings.TrimSpace(m.ExecutionProfile.Containment)
		switch rawContainment {
		case ContainmentLocked:
			if m.OSPlatform == "linux" && strings.TrimSpace(m.ExecutionProfile.ContainmentAt) != "" {
				containment = ContainmentLocked
				posture = SandboxPostureLinuxLandlock
			} else {
				containment = ContainmentOpen
				posture = SandboxPostureHostOSCore
			}
		case ContainmentOpen:
			containment = ContainmentOpen
			posture = SandboxPostureHostOSCore
		default:
			posture = SandboxPostureHostOSCore
		}
		maxTasks = m.ExecutionProfile.MaxConcurrentTasks
		workspaces = make([]ExecutionWorkspace, 0, len(m.ExecutionProfile.Workspaces))
		for _, ws := range m.ExecutionProfile.Workspaces {
			workspaces = append(workspaces, ExecutionWorkspace{
				Alias:    strings.TrimSpace(ws.Alias),
				Label:    strings.TrimSpace(ws.Label),
				RootPath: strings.TrimSpace(ws.RootPath),
				ReadOnly: ws.ReadOnly,
			})
		}
		slices.SortFunc(workspaces, func(a, b ExecutionWorkspace) int { return strings.Compare(a.Alias, b.Alias) })
		toolGroups = slices.Clone(m.ExecutionProfile.SupportedToolGroups)
		slices.Sort(toolGroups)
	}
	if workspaces == nil {
		workspaces = []ExecutionWorkspace{}
	}
	if toolGroups == nil {
		toolGroups = []string{}
	}
	remoteCaps := make([]canonicalCap, 0)
	for _, c := range m.Capabilities {
		if !IsRemoteExecutionCapability(c.ID) {
			continue
		}
		remoteCaps = append(remoteCaps, canonicalCap{
			ID:          c.ID,
			OSSupported: c.OSSupported,
			HazardClass: c.HazardClass,
			Constraints: normalizeRawJSON(c.Constraints),
		})
	}
	slices.SortFunc(remoteCaps, func(a, b canonicalCap) int { return strings.Compare(a.ID, b.ID) })
	raw, err := canonicalJSON(canonicalExecManifest{
		DeviceRole:          role,
		SandboxPosture:      posture,
		Containment:         containment,
		MaxConcurrentTasks:  maxTasks,
		Workspaces:          workspaces,
		SupportedToolGroups: toolGroups,
		RemoteCapabilities:  remoteCaps,
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func sortedActions(actions []DesktopAction) []DesktopAction {
	out := make([]DesktopAction, 0, len(actions))
	for _, a := range actions {
		cp := a
		cp.ArgsSchema = normalizeRawJSON(a.ArgsSchema)
		out = append(out, cp)
	}
	slices.SortFunc(out, func(a, b DesktopAction) int { return strings.Compare(a.ActionID, b.ActionID) })
	return out
}

func normalizeRawJSON(raw json.RawMessage) json.RawMessage {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(trimmed), &v); err != nil {
		return raw
	}
	encoded, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return encoded
}

func canonicalJSON(v any) ([]byte, error) {
	first, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var generic any
	if err := json.Unmarshal(first, &generic); err != nil {
		return nil, err
	}
	return json.Marshal(generic)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func formatUTCNano(t time.Time) string {
	return t.UTC().Format(utcNanoLayout)
}

func parseUTCNano(raw string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
}

type CommandFrame struct {
	ProtocolVersion    string          `json:"protocol_version"`
	IntentID           string          `json:"intent_id"`
	CommandID          string          `json:"command_id"`
	DeviceID           string          `json:"device_id"`
	CapabilityID       string          `json:"capability_id"`
	Action             string          `json:"action"`
	Params             json.RawMessage `json:"params"`
	VisibleIndicator   bool            `json:"visible_indicator"`
	PolicyMode         string          `json:"policy_mode"`
	IssuedAt           string          `json:"issued_at"`
	ExpiresAt          string          `json:"expires_at"`
	SigAlg             string          `json:"sig_alg"`
	ServerSignatureB64 string          `json:"server_signature_b64"`
}

type CommandResultFrame struct {
	CommandID             string          `json:"command_id"`
	IntentID              string          `json:"intent_id"`
	Status                string          `json:"status"`
	ErrorCode             string          `json:"error_code,omitempty"`
	ErrorMessage          string          `json:"error_message,omitempty"`
	VisibleIndicatorShown bool            `json:"visible_indicator_shown"`
	ArtifactID            string          `json:"artifact_id,omitempty"`
	Data                  json.RawMessage `json:"data,omitempty"`
}

type EventFrame struct {
	ProtocolVersion string          `json:"protocol_version"`
	EventKind       string          `json:"event_kind"`
	DedupeKey       string          `json:"dedupe_key"`
	OccurredAt      string          `json:"occurred_at"`
	Payload         json.RawMessage `json:"payload"`
}

type EventAckFrame struct {
	DedupeKey string `json:"dedupe_key"`
	Accepted  bool   `json:"accepted"`
	Duplicate bool   `json:"duplicate,omitempty"`
	Code      string `json:"code,omitempty"`
}

type ForegroundUpdateFrame struct {
	AppForeground   bool   `json:"app_foreground"`
	ActiveSurfaceAt string `json:"active_surface_at,omitempty"`
}

type PolicyUpdatedCapability struct {
	ID             string          `json:"id"`
	OwnerEnabled   bool            `json:"owner_enabled"`
	Policy         string          `json:"policy"`
	Config         json.RawMessage `json:"config"`
	ManifestSHA256 string          `json:"manifest_sha256,omitempty"`
}

type PolicyUpdatedFrame struct {
	DeviceID     string                    `json:"device_id"`
	Capabilities []PolicyUpdatedCapability `json:"capabilities"`
	Reason       string                    `json:"reason"`
	PanicHalted  bool                      `json:"panic_halted"`
}

type HeartbeatFrame struct {
	UptimeS     int64  `json:"uptime_s"`
	ActiveTasks int    `json:"active_tasks"`
	PanicHalted bool   `json:"panic_halted"`
	LoadHint    string `json:"load_hint,omitempty"`
	SentAt      string `json:"sent_at"`
}

type HeartbeatAckFrame struct {
	ServerTime     string `json:"server_time"`
	LeaseExpiresAt string `json:"lease_expires_at"`
	PanicHalted    bool   `json:"panic_halted"`
}

type AbortFrame struct {
	DeviceID           string `json:"device_id"`
	Scope              string `json:"scope"`
	CommandID          string `json:"command_id,omitempty"`
	IssuedAt           string `json:"issued_at"`
	ExpiresAt          string `json:"expires_at"`
	SigAlg             string `json:"sig_alg"`
	ServerSignatureB64 string `json:"server_signature_b64"`
}

type PresenceWorkspaceView struct {
	Alias          string `json:"workspace_alias"`
	Label          string `json:"label"`
	RootPath       string `json:"root_path"`
	ReadOnly       bool   `json:"read_only"`
	SandboxPosture string `json:"sandbox_posture"`
	OwnerEnabled   bool   `json:"owner_enabled"`
	ManifestDrift  bool   `json:"manifest_drift"`
}

type PresenceChangedFrame struct {
	DeviceID          string                  `json:"device_id"`
	Name              string                  `json:"name"`
	DeviceRole        string                  `json:"device_role"`
	Online            bool                    `json:"online"`
	RemoteExecEnabled bool                    `json:"remote_exec_enabled"`
	PanicHalted       bool                    `json:"panic_halted"`
	SandboxPosture    string                  `json:"sandbox_posture"`
	Containment       string                  `json:"containment"`
	ContainmentReason string                  `json:"containment_reason,omitempty"`
	ContainmentAt     string                  `json:"containment_at,omitempty"`
	ProtocolMajor     int                     `json:"protocol_major"`
	Workspaces        []PresenceWorkspaceView `json:"workspaces"`
}

func CanonicalAbortSigningPayload(abort *AbortFrame) ([]byte, error) {
	if abort == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "abort frame must not be nil")
	}
	parts := []string{
		"aura-node-abort-v1",
		abort.DeviceID,
		abort.Scope,
		abort.CommandID,
		abort.IssuedAt,
		abort.ExpiresAt,
	}
	for _, p := range parts[1:] {
		if strings.ContainsRune(p, 0) {
			return nil, newErr(ErrorCodeInvalidCommandLease, "abort frame fields must not contain null bytes")
		}
	}
	return []byte(strings.Join(parts, "\x00")), nil
}

func SignAbortFrame(abort *AbortFrame, sign func(payload []byte) []byte) error {
	if abort == nil || sign == nil {
		return newErr(ErrorCodeInvalidArgument, "abort frame and signer are required")
	}
	payload, err := CanonicalAbortSigningPayload(abort)
	if err != nil {
		return err
	}
	abort.SigAlg = SigAlgEd25519
	abort.ServerSignatureB64 = base64.StdEncoding.EncodeToString(sign(payload))
	return nil
}

func VerifyAbortFrame(abort *AbortFrame, serverPubKey ed25519.PublicKey, now time.Time) error {
	if abort == nil {
		return newErr(ErrorCodeInvalidArgument, "abort frame must not be nil")
	}
	if strings.TrimSpace(abort.DeviceID) == "" || (abort.Scope != AbortScopeAll && abort.Scope != AbortScopeCommand) {
		return newErr(ErrorCodeInvalidCommandLease, "abort frame missing valid device_id or scope")
	}
	if abort.Scope == AbortScopeCommand && strings.TrimSpace(abort.CommandID) == "" {
		return newErr(ErrorCodeInvalidCommandLease, "command_id is required for command-scoped abort")
	}
	issuedAt, err := parseUTCNano(abort.IssuedAt)
	if err != nil {
		return newErr(ErrorCodeInvalidCommandLease, "invalid abort issued_at timestamp")
	}
	expiresAt, err := parseUTCNano(abort.ExpiresAt)
	if err != nil {
		return newErr(ErrorCodeInvalidCommandLease, "invalid abort expires_at timestamp")
	}
	ttl := expiresAt.Sub(issuedAt)
	if ttl <= 0 || ttl > MaxCommandLeaseTTL {
		return newErr(ErrorCodeInvalidCommandLease, "abort ttl exceeds maximum 60s")
	}
	if !now.Before(expiresAt) {
		return newErr(ErrorCodeLeaseExpired, "abort frame has expired")
	}
	payload, err := CanonicalAbortSigningPayload(abort)
	if err != nil {
		return err
	}
	sig, err := base64.StdEncoding.DecodeString(abort.ServerSignatureB64)
	if err != nil {
		return newErr(ErrorCodeInvalidSignature, "invalid base64 abort signature")
	}
	switch abort.SigAlg {
	case SigAlgEd25519:
		if len(serverPubKey) != ed25519.PublicKeySize || !ed25519.Verify(serverPubKey, payload, sig) {
			return newErr(ErrorCodeInvalidSignature, "ed25519 abort signature verification failed")
		}
		return nil
	default:
		return errorf(ErrorCodeUnsupportedSigAlg, "unsupported abort signature algorithm %q", abort.SigAlg)
	}
}

func CanonicalCommandSigningPayload(cmd *CommandFrame) ([]byte, error) {
	if cmd == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "command frame must not be nil")
	}
	paramsNorm := normalizeRawJSON(cmd.Params)
	if len(paramsNorm) == 0 {
		paramsNorm = json.RawMessage(`{}`)
	}
	paramsHash := sha256Hex(paramsNorm)
	parts := []string{
		"aura-node-cmd-v1",
		cmd.DeviceID,
		cmd.IntentID,
		cmd.CapabilityID,
		cmd.Action,
		paramsHash,
		cmd.IssuedAt,
		cmd.ExpiresAt,
	}
	return []byte(strings.Join(parts, "\x00")), nil
}

func SignCommandLease(cmd *CommandFrame, sign func(payload []byte) []byte) error {
	if cmd == nil || sign == nil {
		return newErr(ErrorCodeInvalidArgument, "command frame and signer are required")
	}
	payload, err := CanonicalCommandSigningPayload(cmd)
	if err != nil {
		return err
	}
	cmd.SigAlg = SigAlgEd25519
	cmd.ServerSignatureB64 = base64.StdEncoding.EncodeToString(sign(payload))
	return nil
}

func VerifyCommandLease(cmd *CommandFrame, serverPubKey ed25519.PublicKey, now time.Time) error {
	if cmd == nil {
		return newErr(ErrorCodeInvalidArgument, "command frame must not be nil")
	}
	if cmd.ProtocolVersion != ProtocolVersionV1 {
		return errorf(ErrorCodeInvalidCommandLease, "unsupported protocol_version %q", cmd.ProtocolVersion)
	}
	if strings.TrimSpace(cmd.IntentID) == "" || strings.TrimSpace(cmd.CommandID) == "" || strings.TrimSpace(cmd.DeviceID) == "" {
		return newErr(ErrorCodeInvalidCommandLease, "command lease missing required identifiers")
	}
	issuedAt, err := parseUTCNano(cmd.IssuedAt)
	if err != nil {
		return newErr(ErrorCodeInvalidCommandLease, "invalid issued_at timestamp")
	}
	expiresAt, err := parseUTCNano(cmd.ExpiresAt)
	if err != nil {
		return newErr(ErrorCodeInvalidCommandLease, "invalid expires_at timestamp")
	}
	ttl := expiresAt.Sub(issuedAt)
	if ttl <= 0 || ttl > MaxCommandLeaseTTL {
		return newErr(ErrorCodeInvalidCommandLease, "command lease ttl exceeds maximum 60s")
	}
	if !now.Before(expiresAt) {
		return newErr(ErrorCodeLeaseExpired, "command lease has expired")
	}
	payload, err := CanonicalCommandSigningPayload(cmd)
	if err != nil {
		return err
	}
	sig, err := base64.StdEncoding.DecodeString(cmd.ServerSignatureB64)
	if err != nil {
		return newErr(ErrorCodeInvalidSignature, "invalid base64 command signature")
	}
	switch cmd.SigAlg {
	case SigAlgEd25519:
		if len(serverPubKey) != ed25519.PublicKeySize || !ed25519.Verify(serverPubKey, payload, sig) {
			return newErr(ErrorCodeInvalidSignature, "ed25519 command signature verification failed")
		}
		return nil
	default:
		return errorf(ErrorCodeUnsupportedSigAlg, "unsupported command signature algorithm %q", cmd.SigAlg)
	}
}

type ExecFrame struct {
	ProtocolVersion    string          `json:"protocol_version"`
	IntentID           string          `json:"intent_id"`
	CommandID          string          `json:"command_id"`
	DeviceID           string          `json:"device_id"`
	CapabilityID       string          `json:"capability_id"`
	ToolName           string          `json:"tool_name"`
	ToolVersion        string          `json:"tool_version"`
	WorkspaceAlias     string          `json:"workspace_alias"`
	Containment        string          `json:"containment"`
	AccessMode         string          `json:"access_mode"`
	Args               json.RawMessage `json:"args"`
	ArgsSHA256         string          `json:"args_sha256"`
	TimeoutMS          int64           `json:"timeout_ms"`
	Background         bool            `json:"background"`
	VisibleIndicator   bool            `json:"visible_indicator"`
	IssuedAt           string          `json:"issued_at"`
	ExpiresAt          string          `json:"expires_at"`
	SigAlg             string          `json:"sig_alg"`
	ServerSignatureB64 string          `json:"server_signature_b64"`
}

type ExecStreamFrame struct {
	CommandID string `json:"command_id"`
	IntentID  string `json:"intent_id"`
	Seq       int    `json:"seq"`
	Channel   string `json:"channel"`
	Chunk     string `json:"chunk"`
}

type ExecResultFrame struct {
	CommandID             string          `json:"command_id"`
	IntentID              string          `json:"intent_id"`
	Status                string          `json:"status"`
	ErrorCode             string          `json:"error_code,omitempty"`
	ErrorMessage          string          `json:"error_message,omitempty"`
	VisibleIndicatorShown bool            `json:"visible_indicator_shown"`
	WorkspaceTainted      bool            `json:"workspace_tainted"`
	Untrusted             bool            `json:"untrusted"`
	Truncated             bool            `json:"truncated"`
	ArtifactIDs           []string        `json:"artifact_ids,omitempty"`
	Output                json.RawMessage `json:"output,omitempty"`
}

func CanonicalExecArgsHash(args json.RawMessage) string {
	trimmed := strings.TrimSpace(string(args))
	if trimmed == "" || trimmed == "null" {
		trimmed = "{}"
	}
	var generic any
	if err := json.Unmarshal([]byte(trimmed), &generic); err == nil {
		if encoded, err := json.Marshal(generic); err == nil {
			sum := sha256.Sum256(encoded)
			return hex.EncodeToString(sum[:])
		}
	}
	sum := sha256.Sum256([]byte(trimmed))
	return hex.EncodeToString(sum[:])
}

func CanonicalExecSigningPayload(frame *ExecFrame) ([]byte, error) {
	if frame == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "exec frame must not be nil")
	}
	argsHash := strings.TrimSpace(frame.ArgsSHA256)
	if argsHash == "" {
		argsHash = CanonicalExecArgsHash(frame.Args)
	}
	var parts []string
	if frame.ProtocolVersion == ProtocolVersionV1 {
		parts = []string{
			"aura-node-exec-v1",
			frame.DeviceID,
			frame.IntentID,
			frame.CapabilityID,
			frame.ToolName,
			frame.WorkspaceAlias,
			argsHash,
			frame.IssuedAt,
			frame.ExpiresAt,
		}
	} else {
		proto := frame.ProtocolVersion
		if proto == "" {
			proto = ProtocolVersionV2
		}
		parts = []string{
			"aura-node-exec-v2",
			proto,
			frame.DeviceID,
			frame.IntentID,
			frame.CommandID,
			frame.CapabilityID,
			frame.ToolName,
			frame.WorkspaceAlias,
			frame.Containment,
			frame.AccessMode,
			argsHash,
			strconv.FormatInt(frame.TimeoutMS, 10),
			strconv.FormatBool(frame.Background),
			frame.IssuedAt,
			frame.ExpiresAt,
		}
	}
	for _, p := range parts[1:] {
		if strings.ContainsRune(p, 0) {
			return nil, newErr(ErrorCodeInvalidArgument, "exec frame fields must not contain null bytes")
		}
	}
	return []byte(strings.Join(parts, "\x00")), nil
}

func SignExecLease(frame *ExecFrame, sign func([]byte) []byte) error {
	if frame == nil || sign == nil {
		return newErr(ErrorCodeInvalidArgument, "exec frame and signer are required")
	}
	if strings.TrimSpace(frame.ArgsSHA256) == "" {
		frame.ArgsSHA256 = CanonicalExecArgsHash(frame.Args)
	}
	payload, err := CanonicalExecSigningPayload(frame)
	if err != nil {
		return err
	}
	sig := sign(payload)
	if len(sig) == 0 {
		return newErr(ErrorCodeInvalidSignature, "signer returned empty exec signature")
	}
	frame.SigAlg = SigAlgEd25519
	frame.ServerSignatureB64 = base64.StdEncoding.EncodeToString(sig)
	return nil
}

type NodeRecord struct {
	DeviceID                 string          `json:"device_id"`
	OwnerID                  string          `json:"owner_id"`
	ProtocolVersion          string          `json:"protocol_version"`
	NodeClass                string          `json:"node_class"`
	OSPlatform               string          `json:"os_platform"`
	OSVersion                string          `json:"os_version"`
	AppVersion               string          `json:"app_version"`
	DeviceRole               string          `json:"device_role"`
	RemoteExecEnabled        bool            `json:"remote_exec_enabled"`
	ExecutionProfileJSON     json.RawMessage `json:"execution_profile_json"`
	ExecutionManifestSHA256  string          `json:"execution_manifest_sha256"`
	PanicHalted              bool            `json:"panic_halted"`
	LeaseExpiresAt           string          `json:"lease_expires_at"`
	LastHeartbeatAt          string          `json:"last_heartbeat_at"`
	MeshNodeID               string          `json:"mesh_node_id"`
	CapabilitiesManifestJSON json.RawMessage `json:"capabilities_manifest_json"`
	CapabilitiesSHA256       string          `json:"capabilities_sha256"`
	ActionsSHA256            string          `json:"actions_sha256"`
	EdgeFeaturesJSON         json.RawMessage `json:"edge_features_json"`
	AppForeground            bool            `json:"app_foreground"`
	ActiveSurfaceAt          string          `json:"active_surface_at"`
	Online                   bool            `json:"online"`
	LastHelloAt              string          `json:"last_hello_at"`
	CreatedAt                string          `json:"created_at"`
	UpdatedAt                string          `json:"updated_at"`
}

type WorkspaceRecord struct {
	DeviceID        string `json:"device_id"`
	WorkspaceAlias  string `json:"workspace_alias"`
	Label           string `json:"label"`
	RootPath        string `json:"root_path"`
	ReadOnly        bool   `json:"read_only"`
	SandboxPosture  string `json:"sandbox_posture"`
	OwnerEnabled    bool   `json:"owner_enabled"`
	ManifestSHA256  string `json:"manifest_sha256"`
	ManifestDrift   bool   `json:"manifest_drift"`
	ApprovedAt      string `json:"approved_at,omitempty"`
	ApprovedBy      string `json:"approved_by,omitempty"`
	ApprovalTokenID string `json:"approval_token_id,omitempty"`
	UpdatedAt       string `json:"updated_at"`
}

type NodeTargetView struct {
	DeviceID             string            `json:"device_id"`
	Name                 string            `json:"name"`
	DeviceRole           string            `json:"device_role"`
	OSPlatform           string            `json:"os_platform"`
	Online               bool              `json:"online"`
	RemoteExecEnabled    bool              `json:"remote_exec_enabled"`
	PanicHalted          bool              `json:"panic_halted"`
	SandboxPosture       string            `json:"sandbox_posture"`
	Containment          string            `json:"containment"`
	ContainmentReason    string            `json:"containment_reason,omitempty"`
	ContainmentAt        string            `json:"containment_at,omitempty"`
	ProtocolMajor        int               `json:"protocol_major"`
	ManifestDrift        bool              `json:"manifest_drift"`
	LastHeartbeatAt      string            `json:"last_heartbeat_at,omitempty"`
	MeshNodeID           string            `json:"mesh_node_id,omitempty"`
	MeshStatus           string            `json:"mesh_status,omitempty"`
	ApprovedCapabilities []string          `json:"approved_capabilities"`
	Workspaces           []WorkspaceRecord `json:"workspaces"`
}

type CapabilityRecord struct {
	DeviceID        string          `json:"device_id"`
	CapabilityID    string          `json:"capability_id"`
	OSSupported     bool            `json:"os_supported"`
	OSPermission    string          `json:"os_permission"`
	OwnerEnabled    bool            `json:"owner_enabled"`
	Policy          string          `json:"policy"`
	DefaultPolicy   string          `json:"default_policy"`
	HazardClass     string          `json:"hazard_class"`
	ConfigJSON      json.RawMessage `json:"config_json"`
	ManifestSHA256  string          `json:"manifest_sha256"`
	ManifestDrift   bool            `json:"manifest_drift"`
	ApprovedAt      string          `json:"approved_at"`
	ApprovedBy      string          `json:"approved_by"`
	ApprovalTokenID string          `json:"approval_token_id"`
	PendingTokenID  string          `json:"pending_approval_token_id,omitempty"`
	UpdatedAt       string          `json:"updated_at"`
}

type EnableRequestRecord struct {
	ID                  string          `json:"request_id"`
	DeviceID            string          `json:"device_id"`
	CapabilityID        string          `json:"capability_id"`
	RequestedPolicy     string          `json:"policy"`
	RequestedConfigJSON json.RawMessage `json:"config,omitempty"`
	ManifestSHA256      string          `json:"manifest_sha256"`
	ApprovalTokenID     string          `json:"approval_token_id"`
	State               string          `json:"state"`
	RequestedBy         string          `json:"requested_by"`
	ExpiresAt           string          `json:"expires_at"`
	CreatedAt           string          `json:"created_at"`
	DecidedAt           string          `json:"decided_at,omitempty"`
}

type UsageLogRecord struct {
	ID               string `json:"id"`
	OwnerID          string `json:"owner_id"`
	DeviceID         string `json:"device_id"`
	CapabilityID     string `json:"capability_id"`
	Action           string `json:"action"`
	IntentID         string `json:"intent_id"`
	SessionID        string `json:"session_id"`
	TurnID           string `json:"turn_id"`
	PersonaID        string `json:"persona_id"`
	Status           string `json:"status"`
	VisibleIndicator bool   `json:"visible_indicator"`
	TaintedOutput    bool   `json:"tainted_output"`
	SummaryRedacted  string `json:"summary_redacted"`
	ArtifactID       string `json:"artifact_id,omitempty"`
	RequestedAt      string `json:"requested_at"`
	CompletedAt      string `json:"completed_at,omitempty"`
}

type EventRecord struct {
	ID                  string          `json:"id"`
	OwnerID             string          `json:"owner_id"`
	DeviceID            string          `json:"device_id"`
	EventKind           string          `json:"event_kind"`
	DedupeKey           string          `json:"dedupe_key"`
	OccurredAt          string          `json:"occurred_at"`
	ReceivedAt          string          `json:"received_at"`
	PayloadJSON         json.RawMessage `json:"payload_json"`
	PayloadSHA256       string          `json:"payload_sha256"`
	Untrusted           bool            `json:"untrusted"`
	ConsumedProactiveAt string          `json:"consumed_proactive_at,omitempty"`
	ExpiresAt           string          `json:"expires_at"`
}
