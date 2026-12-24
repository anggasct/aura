package desktop

import (
	"context"
	"image"
	"time"

	"github.com/anggasct/aura/internal/platform/turn"
)

type TargetKind string

const (
	TargetVirtual TargetKind = "virtual"
	TargetNode    TargetKind = "node"
)

type SessionMode string

const (
	ModeGuide      SessionMode = "guide"
	ModeCopilot    SessionMode = "copilot"
	ModeBackground SessionMode = "background"
)

type SessionState string

const (
	StateStarting               SessionState = "starting"
	StateActive                 SessionState = "active"
	StatePausedOwner            SessionState = "paused_owner"
	StatePausedDoomLoop         SessionState = "paused_doom_loop"
	StatePausedUnexpectedDialog SessionState = "paused_unexpected_dialog"
	StateAbortedPanic           SessionState = "aborted_panic"
	StateCompleted              SessionState = "completed"
	StateFailed                 SessionState = "failed"
)

type CommitClass string

const (
	CommitClassRead         CommitClass = "read"
	CommitClassNavigate     CommitClass = "navigate"
	CommitClassType         CommitClass = "type"
	CommitClassSecretInject CommitClass = "secret_inject"
	CommitClassCommit       CommitClass = "commit"
)

type ActionOutcome string

const (
	OutcomeSucceeded ActionOutcome = "succeeded"
	OutcomeDenied    ActionOutcome = "denied"
	OutcomePaused    ActionOutcome = "paused"
	OutcomeAborted   ActionOutcome = "aborted"
	OutcomeFailed    ActionOutcome = "failed"
	OutcomeUnknown   ActionOutcome = "unknown"
)

type A11yNode struct {
	RefID         string          `json:"ref_id"`
	Role          string          `json:"role"`
	Name          string          `json:"name"`
	AppID         string          `json:"app_id"`
	WindowTitle   string          `json:"window_title"`
	Bounds        image.Rectangle `json:"bounds"`
	States        []string        `json:"states,omitempty"`
	Editable      bool            `json:"editable"`
	PasswordField bool            `json:"password_field"`
	Children      []A11yNode      `json:"children,omitempty"`
}

type AccessibilitySnapshot struct {
	CapturedAt      time.Time         `json:"captured_at"`
	DisplayWidth    int               `json:"display_width"`
	DisplayHeight   int               `json:"display_height"`
	FocusedAppID    string            `json:"focused_app_id"`
	FocusedWindow   string            `json:"focused_window"`
	FocusedRefID    string            `json:"focused_ref_id,omitempty"`
	UnexpectedModal bool              `json:"unexpected_modal"`
	MaskedRects     []image.Rectangle `json:"masked_rects,omitempty"`
	Nodes           []A11yNode        `json:"nodes"`
	Truncated       bool              `json:"truncated"`
}

type MaskedCapture struct {
	PNGBytes       []byte            `json:"png_bytes"`
	Width          int               `json:"width"`
	Height         int               `json:"height"`
	ScaleFactor    float32           `json:"scale_factor"`
	DownscaleRatio float32           `json:"downscale_ratio,omitempty"`
	MaskedRects    []image.Rectangle `json:"masked_rects,omitempty"`
	Perceptual     string            `json:"perceptual,omitempty"`
	MaskedCount    int               `json:"masked_count,omitempty"`
	CapturedAt     time.Time         `json:"captured_at"`
}

type StartBackendRequest struct {
	SessionID              string
	OwnerID                string
	Target                 TargetKind
	DeviceID               string
	Mode                   string
	AllowedApps            []string
	SensitiveApps          []string
	BuiltinDenylistEnabled bool
	Resolution             string
	PanicHotkey            string
}

type BackendSession struct {
	SessionID     string     `json:"session_id"`
	Target        TargetKind `json:"target"`
	DeviceID      string     `json:"device_id,omitempty"`
	DisplayWidth  int        `json:"display_width"`
	DisplayHeight int        `json:"display_height"`
	StartedAt     time.Time  `json:"started_at"`
}

type ActionRequest struct {
	SessionID      string
	EffectIntentID string
	ActionKind     string
	NodeRefID      string
	X              int
	Y              int
	Text           string
	KeyCombo       string
	ScrollDeltaX   int
	ScrollDeltaY   int
	TargetAppID    string
}

type SecretInjectRequest struct {
	SessionID      string
	EffectIntentID string
	NodeRefID      string
	TargetAppID    string
	VaultKeyName   string
	SealedPayload  []byte
	PlaintextBytes []byte
}

type PreviewFrame struct {
	SessionID  string
	Seq        uint64
	MediaType  string
	Bytes      []byte
	Width      int
	Height     int
	Crosshair  *image.Point
	StepLabel  string
	CapturedAt time.Time
}

type DesktopBackend interface {
	Start(ctx context.Context, req *StartBackendRequest) (BackendSession, error)
	Inspect(ctx context.Context, sessionID string) (*AccessibilitySnapshot, error)
	CaptureMasked(ctx context.Context, sessionID string) (*MaskedCapture, error)
	PerformAction(ctx context.Context, req *ActionRequest) error
	InjectSecret(ctx context.Context, req *SecretInjectRequest) error
	SubscribePreview(ctx context.Context, sessionID string, fps int) (<-chan PreviewFrame, error)
	Abort(ctx context.Context, sessionID, reason string) error
	Close(ctx context.Context, sessionID string) error
}

type ModeAwareBackend interface {
	UpdateMode(ctx context.Context, sessionID string, mode SessionMode) error
}

type CommitClassification struct {
	IsCommitStep bool
	ReasonCode   string
	Summary      string
}

type CommitClassifier interface {
	Classify(req *ActionRequest, snap *AccessibilitySnapshot) CommitClassification
}

type DoomLoopDetector interface {
	RecordAndCheck(sessionID, actionSig, preHash, postHash string) (tripped bool, reason string)
	Reset(sessionID string)
}

type VaultSecretResolver interface {
	LookupVaultSecret(ctx context.Context, vaultName string) ([]byte, error)
}

type NodeDeviceStatus struct {
	DeviceID                 string
	OwnerID                  string
	Active                   bool
	HasDesktopUseCapability  bool
	ManifestSHA256           string
	AccessibilityPermission  string
	ScreenRecordingPerm      string
	ScreenUnlocked           bool
	InputMonitoringAvailable bool
	EncryptionPublicKey      []byte
}

type NodeDeviceInspector interface {
	InspectDesktopNode(ctx context.Context, deviceID string) (NodeDeviceStatus, error)
}

type NodePolicy struct {
	DeviceID               string    `json:"device_id"`
	OwnerID                string    `json:"owner_id"`
	OwnerEnabled           bool      `json:"owner_enabled"`
	AllowedApps            []string  `json:"allowed_apps"`
	SensitiveApps          []string  `json:"sensitive_apps"`
	BuiltinDenylistEnabled *bool     `json:"builtin_denylist_enabled"`
	ManifestSHA256         string    `json:"manifest_sha256"`
	RequireScreenUnlocked  bool      `json:"require_screen_unlocked"`
	PanicHotkey            string    `json:"panic_hotkey"`
	ApprovedAt             time.Time `json:"approved_at,omitempty"`
	ApprovedBy             string    `json:"approved_by,omitempty"`
	ApprovalTokenID        string    `json:"approval_token_id,omitempty"`
	RevokedAt              time.Time `json:"revoked_at,omitempty"`
	UpdatedAt              time.Time `json:"updated_at"`
}

func (p *NodePolicy) EffectiveBuiltinDenylistEnabled() bool {
	if p == nil || p.BuiltinDenylistEnabled == nil {
		return true
	}
	return *p.BuiltinDenylistEnabled
}

func BoolPtr(v bool) *bool {
	return &v
}

type SessionRecord struct {
	ID                    string       `json:"id"`
	OwnerID               string       `json:"owner_id"`
	ConversationSessionID string       `json:"conversation_session_id"`
	TargetKind            TargetKind   `json:"target_kind"`
	Mode                  SessionMode  `json:"mode"`
	TalkSessionID         string       `json:"talk_session_id,omitempty"`
	DeviceID              string       `json:"device_id,omitempty"`
	State                 SessionState `json:"state"`
	StepCount             int          `json:"step_count"`
	MaxSteps              int          `json:"max_steps"`
	AbortReason           string       `json:"abort_reason,omitempty"`
	CompiledSkillID       string       `json:"compiled_skill_id,omitempty"`
	StartedAt             time.Time    `json:"started_at"`
	EndedAt               time.Time    `json:"ended_at,omitempty"`
	UpdatedAt             time.Time    `json:"updated_at"`
}

type ModeTransitionResult struct {
	SessionID        string       `json:"session_id"`
	Mode             SessionMode  `json:"mode,omitempty"`
	State            SessionState `json:"state,omitempty"`
	ApprovalRequired bool         `json:"approval_required,omitempty"`
	ApprovalTokenID  string       `json:"approval_token_id,omitempty"`
	RequestedMode    SessionMode  `json:"requested_mode,omitempty"`
}

type SessionTaintRecorder interface {
	RecordSessionTaint(ctx context.Context, sessionID string, mark turn.TaintMark) error
}

type TalkBridge interface {
	PushScreenShareFrame(ctx context.Context, ownerID, talkSessionID string, jpeg []byte, width, height uint16, seq uint32) error
}

type StepLocator struct {
	AppID          string `json:"app_id,omitempty"`
	Role           string `json:"role,omitempty"`
	Name           string `json:"name,omitempty"`
	ActionKind     string `json:"action_kind"`
	KeyCombo       string `json:"key_combo,omitempty"`
	ScrollDX       int    `json:"scroll_dx,omitempty"`
	ScrollDY       int    `json:"scroll_dy,omitempty"`
	Tier3Grounded  bool   `json:"tier3_grounded,omitempty"`
	InputParamHint string `json:"input_param_hint,omitempty"`
	VaultRef       string `json:"vault_ref,omitempty"`
}

type SkillDraftFile struct {
	Path    string
	Content string
}

type SkillDraftInput struct {
	Name                  string
	Description           string
	Instructions          string
	RequestedCapabilities []string
	References            []SkillDraftFile
	AuthoredTaintSource   string
}

type SkillDraftResult struct {
	SkillID string
	Digest  string
	State   string
}

type SkillDraftStager interface {
	StageDesktopSkillDraft(ctx context.Context, input *SkillDraftInput) (SkillDraftResult, error)
}

type CompileSkillInput struct {
	OwnerID     string
	SessionID   string
	SkillName   string
	Description string
	ForceNew    bool
}

type CompileSkillResult struct {
	SkillID             string   `json:"skill_id"`
	QuarantineStatus    string   `json:"quarantine_status"`
	StepCount           int      `json:"step_count"`
	ParameterizedInputs []string `json:"parameterized_inputs"`
	RequiresCommitSteps bool     `json:"requires_commit_steps"`
	AlreadyCompiled     bool     `json:"already_compiled"`
}

type DesktopNodeInfo struct {
	DeviceID         string `json:"device_id"`
	DisplayName      string `json:"display_name"`
	OS               string `json:"os"`
	Online           bool   `json:"online"`
	AstralEnabled    bool   `json:"astral_enabled"`
	ScreenUnlocked   bool   `json:"screen_unlocked"`
	ActiveSessionID  string `json:"active_session_id"`
	ActiveMode       string `json:"active_mode"`
	AllowedAppsCount int    `json:"allowed_apps_count"`
	HasLocalGrounder bool   `json:"has_local_grounder"`
	ManifestSHA256   string `json:"manifest_sha256,omitempty"`
}

type DesktopNodeDirectory interface {
	ListPairedDesktopNodes(ctx context.Context, ownerID string) ([]DesktopNodeInfo, error)
}

type RemoteAbortBroadcaster interface {
	BroadcastNodeAbort(ctx context.Context, deviceID string) error
}

type NodeGrounderTransport interface {
	GroundOnNode(ctx context.Context, ownerID, nodeID, targetDescription string, jpegBytes []byte, timeout time.Duration) (GroundResult, error)
}

type PanicAllResult struct {
	AbortedSessionIDs []string `json:"aborted_session_ids"`
	AbortedCount      int      `json:"aborted_count"`
}

type TargetRect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

type ActionAuditEntry struct {
	ID                       string        `json:"id"`
	SessionID                string        `json:"session_id"`
	StepSeq                  int           `json:"step_seq"`
	EffectIntentID           string        `json:"effect_intent_id,omitempty"`
	OperationID              string        `json:"operation_id"`
	ActionKind               string        `json:"action_kind"`
	TargetAppID              string        `json:"target_app_id,omitempty"`
	TargetSummaryRedacted    string        `json:"target_summary_redacted,omitempty"`
	StepLocatorJSON          string        `json:"step_locator_json,omitempty"`
	CommitClass              CommitClass   `json:"commit_class"`
	ApprovalTokenID          string        `json:"approval_token_id,omitempty"`
	PreScreenshotArtifactID  string        `json:"pre_screenshot_artifact_id,omitempty"`
	PostScreenshotArtifactID string        `json:"post_screenshot_artifact_id,omitempty"`
	PreScreenHash            string        `json:"pre_screen_hash,omitempty"`
	PostScreenHash           string        `json:"post_screen_hash,omitempty"`
	Outcome                  ActionOutcome `json:"outcome"`
	ErrorCode                string        `json:"error_code,omitempty"`
	DurationMs               int64         `json:"duration_ms"`
	CreatedAt                time.Time     `json:"created_at"`
}
