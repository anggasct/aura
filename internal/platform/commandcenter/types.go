package commandcenter

import (
	"context"
	"time"
)

const (
	SnapshotSchemaVersion = 1
	PanelSchemaVersion    = 1

	UntrustedBoardStart = "[untrusted_coordination_message]"
	UntrustedBoardEnd   = "[/untrusted_coordination_message]"
)

type RunState string

const (
	RunStateRunning               RunState = "running"
	RunStateAwaitingClarification RunState = "awaiting_clarification"
	RunStateAwaitingApproval      RunState = "awaiting_approval"
	RunStateVerifying             RunState = "verifying"
	RunStateSucceeded             RunState = "succeeded"
	RunStateFailed                RunState = "failed"
	RunStateCancelled             RunState = "cancelled"
	RunStateInterrupted           RunState = "interrupted"
)

func (s RunState) IsTerminal() bool {
	switch s {
	case RunStateSucceeded, RunStateFailed, RunStateCancelled, RunStateInterrupted:
		return true
	default:
		return false
	}
}

type StepStatus string

const (
	StepPending    StepStatus = "pending"
	StepInProgress StepStatus = "in_progress"
	StepDone       StepStatus = "done"
	StepSkipped    StepStatus = "skipped"
	StepFailed     StepStatus = "failed"
)

func (s StepStatus) Valid() bool {
	switch s {
	case StepPending, StepInProgress, StepDone, StepSkipped, StepFailed:
		return true
	default:
		return false
	}
}

type WorkerRole string

const (
	WorkerRoleSpecialist WorkerRole = "specialist"
	WorkerRoleVerifier   WorkerRole = "verifier"
)

type VerdictStatus string

const (
	VerdictPending          VerdictStatus = "pending"
	VerdictApproved         VerdictStatus = "approved"
	VerdictChangesRequested VerdictStatus = "changes_requested"
	VerdictExhausted        VerdictStatus = "exhausted"
)

type FindingSeverity string

const (
	SeverityP0 FindingSeverity = "P0"
	SeverityP1 FindingSeverity = "P1"
	SeverityP2 FindingSeverity = "P2"
)

type RunStep struct {
	Position    int        `json:"position"`
	Title       string     `json:"title"`
	Status      StepStatus `json:"status"`
	OwnerWorker string     `json:"owner_worker,omitempty"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type WorkerSummary struct {
	Name           string     `json:"name"`
	Role           WorkerRole `json:"role"`
	ChildID        string     `json:"child_id"`
	ChildSessionID string     `json:"child_session_id,omitempty"`
	AgentID        string     `json:"agent_id"`
	State          string     `json:"state"`
	Tainted        bool       `json:"tainted"`
	TokensUsed     int64      `json:"tokens_used"`
	CostMicros     int64      `json:"cost_micros"`
	WorkspaceRoot  string     `json:"workspace_root,omitempty"`
	WorktreeBranch string     `json:"worktree_branch,omitempty"`
	ErrorCode      string     `json:"error_code,omitempty"`
	ErrorMessage   string     `json:"error_message,omitempty"`
	FailedTool     string     `json:"failed_tool,omitempty"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

type VerificationFinding struct {
	Severity   FindingSeverity `json:"severity"`
	Location   string          `json:"location,omitempty"`
	Issue      string          `json:"issue"`
	Suggestion string          `json:"suggestion,omitempty"`
}

type VerificationVerdict struct {
	Round       int                   `json:"round"`
	Status      VerdictStatus         `json:"status"`
	Summary     string                `json:"summary"`
	Findings    []VerificationFinding `json:"findings,omitempty"`
	VerifierID  string                `json:"verifier_id,omitempty"`
	CompletedAt time.Time             `json:"completed_at,omitempty"`
}

type PendingAction struct {
	Kind      string    `json:"kind"`
	ActionID  string    `json:"action_id"`
	Summary   string    `json:"summary"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
}

type BoardMessage struct {
	RunID       string    `json:"run_id"`
	Seq         int64     `json:"seq"`
	SenderRole  string    `json:"sender_role"`
	SenderName  string    `json:"sender_name"`
	Mentions    []string  `json:"mentions,omitempty"`
	Body        string    `json:"body"`
	Tainted     bool      `json:"tainted"`
	TaintSource string    `json:"taint_source,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type CommandCenterSnapshot struct {
	SchemaVersion int                  `json:"schema_version"`
	RunID         string               `json:"run_id"`
	SessionID     string               `json:"session_id"`
	Title         string               `json:"title"`
	Focus         string               `json:"focus,omitempty"`
	State         RunState             `json:"state"`
	Tainted       bool                 `json:"tainted"`
	Steps         []RunStep            `json:"steps"`
	Workers       []WorkerSummary      `json:"workers"`
	Verification  *VerificationVerdict `json:"verification,omitempty"`
	PendingAction *PendingAction       `json:"pending_action,omitempty"`
	MessageCount  int64                `json:"message_count"`
	LastSeq       int64                `json:"last_seq"`
	TokensUsed    int64                `json:"tokens_used"`
	CostMicros    int64                `json:"cost_micros"`
	UpdatedAt     time.Time            `json:"updated_at"`
	Panel         *PanelPayload        `json:"panel,omitempty"`
}

type HubObserver interface {
	OnSnapshot(ctx context.Context, snap *CommandCenterSnapshot)
	OnBoardMessage(ctx context.Context, msg *BoardMessage)
}

type ControlService interface {
	ListRuns(ctx context.Context, stateFilter RunState, limit int) ([]CommandCenterSnapshot, error)
	GetSnapshot(ctx context.Context, runID string, includePanel bool) (*CommandCenterSnapshot, error)
	ListMessages(ctx context.Context, runID string, sinceSeq int64, limit int) ([]BoardMessage, error)
	SteerRun(ctx context.Context, runID, message, target string) (int64, error)
	CancelRun(ctx context.Context, runID string) (RunState, error)
	Subscribe(runID string, obs HubObserver) (unsubscribe func())
}
