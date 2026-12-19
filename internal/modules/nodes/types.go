package nodes

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

const (
	ProtocolVersionV1 = "node.v1"
	utcNanoLayout     = "2006-01-02T15:04:05.000000000Z"

	NodeClassMobile        = "mobile"
	NodeClassDesktop       = "desktop"
	NodeClassWearable      = "wearable"
	NodeClassSpatialAR     = "spatial_ar"
	NodeClassSmartHome     = "smart_home"
	NodeClassEmbodiedRobot = "embodied_robot"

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

	ApprovalToolPrefix = "node_cap:"

	MaxCommandLeaseTTL = 60 * time.Second
	MaxEventPayloadLen = 16384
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

type NodeManifest struct {
	ProtocolVersion   string               `json:"protocol_version"`
	NodeClass         string               `json:"node_class"`
	OSPlatform        string               `json:"os_platform"`
	OSVersion         string               `json:"os_version,omitempty"`
	AppVersion        string               `json:"app_version,omitempty"`
	AppForeground     bool                 `json:"app_foreground"`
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

type NodeRecord struct {
	DeviceID                 string          `json:"device_id"`
	OwnerID                  string          `json:"owner_id"`
	ProtocolVersion          string          `json:"protocol_version"`
	NodeClass                string          `json:"node_class"`
	OSPlatform               string          `json:"os_platform"`
	OSVersion                string          `json:"os_version"`
	AppVersion               string          `json:"app_version"`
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
