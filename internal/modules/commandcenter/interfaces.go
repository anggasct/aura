package commandcenter

import (
	"context"
	"time"

	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type WorkerSpawnRequest struct {
	RunID                    string
	WorkerName               string
	Role                     cc.WorkerRole
	IdempotencyKey           string
	ParentSessionID          string
	ParentTurnID             string
	ParentInvocation         string
	OwnerID                  string
	ParentAgentID            string
	TargetAgentID            string
	ParentOrigin             turn.Origin
	ParentReplyContextJSON   string
	ParentWakeupDepth        int
	ParentTainted            bool
	ParentTaintSource        string
	Task                     string
	RequestedCapabilities    []string
	ParentCapabilities       []string
	BudgetTokens             int64
	BudgetCostMicros         int64
	BudgetTools              int
	Timeout                  time.Duration
	Background               bool
	SuppressCompletionWakeup bool
	WorkspaceMode            string
	RepoPath                 string
	BaseRef                  string
	PrincipalClass           principal.Class
}

type WorkerSpawnResult struct {
	ChildID        string
	ChildSessionID string
	AgentID        string
	State          string
	WorkspaceRoot  string
	WorktreeBranch string
}

type WorkerStateView struct {
	ChildID        string
	ChildSessionID string
	State          string
	Generation     int
	Tainted        bool
	TokensUsed     int64
	CostMicros     int64
	ResultOutput   string
	ErrorCode      string
	ErrorMessage   string
	FailedTool     string
	CompletedAt    time.Time
}

type WorkerLauncher interface {
	SpawnWorker(ctx context.Context, req *WorkerSpawnRequest) (WorkerSpawnResult, error)
	MessageWorker(ctx context.Context, childID, idempotencyKey, body string, interrupt, tainted bool, taintSource string) error
	CancelWorker(ctx context.Context, childID string) (string, error)
	GetWorker(ctx context.Context, childID string) (WorkerStateView, bool, error)
	SubscribeSettlements(fn func(childID string)) (unsubscribe func())
}

type WorkerWorktreeCleaner interface {
	CleanupWorkerWorktree(ctx context.Context, childID string) error
}

type WakeupRequest struct {
	RunID            string
	Seq              int64
	SessionID        string
	AgentID          string
	Origin           turn.Origin
	ReplyContextJSON string
	WakeupDepth      int
	IdempotencyKey   string
	Body             string
	InputTainted     bool
	InputTaintSource turn.TaintSource
}

type WakeupAdmitter interface {
	AdmitCommandCenterWakeup(ctx context.Context, req *WakeupRequest) error
}

type ClarificationCanceller interface {
	Cancel(ctx context.Context, clarificationID string) error
}

type LiveTurnChecker interface {
	IsTurnLive(ctx context.Context, sessionID, turnID string) bool
	IsWaitActive(ctx context.Context, kind, actionID string) bool
}

type ToolInspector interface {
	ReadOnlyTools(names []string) []string
}

type VerificationFailureEvent struct {
	RunID       string
	SessionID   string
	AgentID     string
	Round       int
	ReasonCode  VerificationFailureReason
	Tainted     bool
	TaintSource string
}

type VerificationObserver interface {
	ObserveVerificationFailure(ctx context.Context, event *VerificationFailureEvent)
}
