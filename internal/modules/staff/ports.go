package staff

import (
	"context"
	"encoding/json"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/turn"
)

type SpecialistInfo struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	Description         string   `json:"description"`
	UseWhen             string   `json:"use_when,omitempty"`
	RoutingTags         []string `json:"routing_tags"`
	MemoryScope         string   `json:"memory_scope"`
	Tools               []string `json:"tools"`
	DefaultBudgetTokens int64    `json:"default_budget_tokens,omitempty"`
}

type SpecialistCatalog interface {
	SpecialistsFor(coordinatorID string) []SpecialistInfo
	ResolveSpecialist(coordinatorID string, requiredTags []string, preferID *string) (SpecialistInfo, error)
	Lookup(agentID string) (SpecialistInfo, bool)
	EffectiveDelegatedTools(parentAgentID, targetAgentID string) ([]string, bool)
}

type SpawnDelegationRequest struct {
	ChildID                  string
	IdempotencyKey           string
	ParentSessionID          string
	ParentTurnID             string
	ParentInvocation         string
	OwnerID                  string
	ParentAgentID            string
	TargetAgentID            string
	Task                     string
	TaskSummary              string
	RequestedTools           []string
	AllowedTools             []string
	ToolsResolved            bool
	Access                   string
	HasPrivateContext        bool
	SkipExtraTools           bool
	BudgetTokens             int64
	BudgetCostMicros         int64
	BudgetTools              int
	BudgetPool               string
	BudgetScopeKey           string
	BudgetGroupKey           string
	Timeout                  time.Duration
	Background               bool
	SuppressCompletionWakeup bool
	ParentOrigin             turn.Origin
	ParentReplyContextJSON   string
	ParentWakeupDepth        int
	ParentTainted            bool
	ParentTaintSource        string
	PrincipalClass           principal.Class
	ExecutionTarget          *turn.ExecutionTarget
	ToolRestriction          *turn.ToolRestriction
	WorkspaceMode            string
	WorktreeRoot             string
	ConfinedWorkDir          string
	RepoPath                 string
	BaseRef                  string
	BaseCommit               string
	Private                  bool
	GroupBound               bool
}

type SpawnedDelegation struct {
	ChildID            string
	ChildSessionID     string
	AgentID            string
	DurableKey         string
	State              string
	Deadline           time.Time
	WorkspaceRoot      string
	WorktreeBranch     string
	WorktreeRepo       string
	BaseCommit         string
	UncommittedLeftOut bool
}

type MessageDelegationRequest struct {
	ChildID           string
	ParentSessionID   string
	IdempotencyKey    string
	Message           string
	Interrupt         bool
	Background        bool
	Timeout           time.Duration
	AdditionalTokens  int64
	ParentTainted     bool
	ParentTaintSource string
}

type MessageDelegationOutcome struct {
	ChildID       string
	SessionID     string
	MessageID     string
	Generation    int
	State         string
	DeliveredMode string
	Created       bool
}

type DelegationRecord struct {
	ChildID                string
	ChildSessionID         string
	ParentSessionID        string
	ParentTurnID           string
	ParentAgentID          string
	AgentID                string
	Generation             int
	TaskSummary            string
	DurableKey             string
	State                  string
	Status                 string
	Output                 string
	TokensUsed             int64
	CostMicros             int64
	Tainted                bool
	Background             bool
	BudgetTokens           int64
	ErrorCode              string
	ErrorMessage           string
	FailedTool             string
	ParentOrigin           string
	ParentReplyContextJSON string
	ParentWakeupDepth      int
	Deadline               time.Time
	CreatedAt              time.Time
	CompletedAt            time.Time
	WorkspaceRoot          string
	WorktreeBranch         string
	WorktreeRepo           string
	WorktreeBaseCommit     string
	HarvestState           string
	Private                bool
	GroupBound             bool
	ChangedFiles           []string
	CommitsAhead           int
	Dirty                  bool
	DiffStat               string
}

type DelegationFilter struct {
	ParentSessionID string
	State           string
	Limit           int
}

type CancelTarget struct {
	ChildID    string
	DurableKey string
	State      string
}

type DelegationBackend interface {
	Spawn(ctx context.Context, req *SpawnDelegationRequest) (SpawnedDelegation, error)
	Get(ctx context.Context, childID string) (DelegationRecord, bool, error)
	GetByChildSession(ctx context.Context, childSessionID string) (DelegationRecord, bool, error)
	List(ctx context.Context, filter *DelegationFilter) ([]DelegationRecord, error)
	SubscribeSettlement(fn func(childID string)) (unsubscribe func())
	PrepareCancelOne(ctx context.Context, parentSessionID, childID string, now time.Time) (CancelTarget, error)
	PrepareCancelAll(ctx context.Context, parentSessionID, parentTurnID string, now time.Time) ([]CancelTarget, error)
	CancelDurable(ctx context.Context, durableKey string) error
	Message(ctx context.Context, req *MessageDelegationRequest) (MessageDelegationOutcome, error)
}

type MessageWaiter interface {
	WaitMessage(ctx context.Context, outcome *MessageDelegationOutcome, deadline time.Time) (DelegationRecord, bool, error)
}

type SignalSender interface {
	Signal(ctx context.Context, runKey, signalName string, payload []byte) error
}

type ClarificationWakeup struct {
	TokenID          string
	ChildID          string
	SpecialistID     string
	SpecialistName   string
	ParentSessionID  string
	ParentAgentID    string
	ParentOrigin     turn.Origin
	ParentReplyCtx   json.RawMessage
	WakeupDepth      int
	Body             string
	InputTainted     bool
	InputTaintSource turn.TaintSource
}

type WakeupAdmitter interface {
	AdmitClarificationWakeup(ctx context.Context, req *ClarificationWakeup) error
}

type TaintReader interface {
	SessionTaint(ctx context.Context, sessionID, excludeTurnID, principalID string) (turn.TaintMark, bool, error)
}

type GroupWakeup struct {
	GroupID          string
	Round            int
	Title            string
	State            string
	Personas         []string
	ParentSessionID  string
	ParentAgentID    string
	ParentOrigin     turn.Origin
	ParentReplyCtx   json.RawMessage
	WakeupDepth      int
	Body             string
	InputTainted     bool
	InputTaintSource turn.TaintSource
}

type GroupWakeupAdmitter interface {
	AdmitGroupWakeup(ctx context.Context, req *GroupWakeup) error
}

type SlotAwareBackend interface {
	ActiveCounts(ctx context.Context, parentSessionID string) (parentActive, globalActive int, err error)
	SlotLimits() (maxPerParent, maxGlobal int)
}

type TimeoutAwareBackend interface {
	TimeoutLimits() (defaultTimeout, maxTimeout time.Duration)
}

type TaskSnapshotRequest struct {
	SessionID     string
	TaskID        string
	WorkspaceRoot string
	ProjectID     string
	FolderID      string
	Label         string
	PinnedUntil   time.Time
}

type TaskSnapshotResult struct {
	CheckpointID      string
	SkippedLargeFiles int
	SkippedSymlinks   int
}

type TaskSnapshotter interface {
	Enabled() bool
	CaptureTaskSnapshot(ctx context.Context, req *TaskSnapshotRequest) (TaskSnapshotResult, error)
}

type WorktreeBaseCommitSaver interface {
	SaveBaseCommit(ctx context.Context, childID, baseCommit string) error
}

type PrivacyResolver interface {
	EffectiveMode(agentID string) privacy.Mode
	HasLocalModelRoute(agentID string) bool
}

type UsageGroupCapStore interface {
	SetGroupCap(ctx context.Context, groupKey string, capMicros int64) error
	GroupUsedMicros(ctx context.Context, groupKey string) (int64, error)
	ListGroupCapKeys(ctx context.Context, prefix string) ([]string, error)
	DeleteGroupCaps(ctx context.Context, groupKeys []string) (int64, error)
}

type ChildToolCall struct {
	Name    string
	Target  string
	Outcome string
}

type ToolActivityInspector interface {
	ListChildToolCalls(ctx context.Context, childSessionID string) ([]ChildToolCall, error)
	IsActingTool(name string) bool
	ReadOnlyTools(allowedNames, activeCapabilities []string) []string
}

type ApprovalInspector interface {
	HasPendingApprovalForChildren(ctx context.Context, childIDs []string) (bool, error)
	CancelApprovalsForChildren(ctx context.Context, childIDs []string) error
}

type CheckFailureEvent struct {
	GroupID     string
	SessionID   string
	AgentID     string
	Round       int
	ReasonCode  string
	Tainted     bool
	TaintSource string
}

type CheckObserver interface {
	ObserveCheckFailure(ctx context.Context, event *CheckFailureEvent)
}
