package goals

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	StatusDraft            = "draft"
	StatusPendingApproval  = "pending_approval"
	StatusActive           = "active"
	StatusWatching         = "watching"
	StatusWaitingAnswer    = "waiting_answer"
	StatusPaused           = "paused"
	StatusPausedBudget     = "paused_budget"
	StatusPausedDependency = "paused_dependency"
	StatusCompleted        = "completed"
	StatusExpired          = "expired"
	StatusCancelled        = "cancelled"
	StatusFailed           = "failed"

	PlanDraft           = "draft"
	PlanPendingApproval = "pending_approval"
	PlanApproved        = "approved"
	PlanActive          = "active"
	PlanSuperseded      = "superseded"
	PlanCompleted       = "completed"
	PlanFailed          = "failed"
	PlanCancelled       = "cancelled"

	RunPending   = "pending"
	RunRunning   = "running"
	RunSucceeded = "succeeded"
	RunFailed    = "failed"
	RunCancelled = "cancelled"

	TriggerActive  = "active"
	TriggerPaused  = "paused"
	TriggerFired   = "fired"
	TriggerDeleted = "deleted"

	EventCreated           = "created"
	EventPlanned           = "planned"
	EventApproved          = "approved"
	EventAutoReplanned     = "auto_replanned"
	EventApprovalRequested = "approval_requested"
	EventApprovalReminded  = "approval_reminded"
	EventRunStarted        = "run_started"
	EventRunSucceeded      = "run_succeeded"
	EventRunFailed         = "run_failed"
	EventRunCancelled      = "run_cancelled"
	EventTriggerArmed      = "trigger_armed"
	EventTriggerFired      = "trigger_fired"
	EventQuestionAsked     = "question_asked"
	EventQuestionAnswered  = "question_answered"
	EventCheckNoop         = "check_noop"
	EventCheckStepDone     = "check_step_done"
	EventPaused            = "paused"
	EventResumed           = "resumed"
	EventEdited            = "edited"
	EventBudgetPaused      = "budget_paused"
	EventDependencyPaused  = "dependency_paused"
	EventConflictDetected  = "conflict_detected"
	EventDeadlineAtRisk    = "deadline_at_risk"
	EventCompleted         = "completed"
	EventExpired           = "expired"
	EventCancelled         = "cancelled"
	EventFailed            = "failed"

	StepStateWaiting = "waiting"
	StepStateActive  = "active"
	StepStateDone    = "done"
	StepStateSkipped = "skipped"

	QuestionOpen     = "open"
	QuestionAnswered = "answered"
	QuestionClosed   = "closed"

	GoalScopePrefix = "goal:"
)

func ScopeKeyForGoal(goalID string) string {
	return GoalScopePrefix + goalID
}

func IsTerminalStatus(status string) bool {
	switch status {
	case StatusCompleted, StatusExpired, StatusCancelled, StatusFailed:
		return true
	default:
		return false
	}
}

func IsActiveOrWatching(status string) bool {
	return status == StatusActive || status == StatusWatching
}

func IsKnownGoalStatus(status string) bool {
	switch status {
	case StatusDraft, StatusPendingApproval, StatusActive, StatusWatching, StatusWaitingAnswer,
		StatusPaused, StatusPausedBudget, StatusPausedDependency,
		StatusCompleted, StatusExpired, StatusCancelled, StatusFailed:
		return true
	default:
		return false
	}
}

type Caller struct {
	PrincipalID    string
	PrincipalClass principal.Class
	AgentID        string
	SessionID      string
	Reply          ReplyTarget
}

type ReplyTarget struct {
	Channel   string `json:"channel,omitempty"`
	Account   string `json:"account,omitempty"`
	ChannelID string `json:"channel_id,omitempty"`
	ThreadID  string `json:"thread_id,omitempty"`
}

type Goal struct {
	ID                    string      `json:"id"`
	OwnerID               string      `json:"owner_id"`
	AgentID               string      `json:"agent_id"`
	Title                 string      `json:"title"`
	Intent                string      `json:"intent"`
	Status                string      `json:"status"`
	Constraints           []string    `json:"constraints"`
	ResourceKeys          []string    `json:"resource_keys"`
	RequiredDependencies  []string    `json:"required_dependencies"`
	BudgetMicros          int64       `json:"budget_micros"`
	DeadlineAt            time.Time   `json:"deadline_at,omitempty"`
	LeadTimeSeconds       int64       `json:"lead_time_seconds"`
	ActiveEnvelopeID      string      `json:"active_envelope_id,omitempty"`
	ActivePlanRevision    int         `json:"active_plan_revision"`
	OriginSessionID       string      `json:"origin_session_id,omitempty"`
	Reply                 ReplyTarget `json:"reply,omitempty"`
	TaintedExternal       bool        `json:"tainted_external"`
	PauseReason           string      `json:"pause_reason,omitempty"`
	Summary               string      `json:"summary,omitempty"`
	DeadlineRiskAlertedAt time.Time   `json:"deadline_risk_alerted_at,omitempty"`
	ConflictAlertedDigest string      `json:"conflict_alerted_digest,omitempty"`
	CreatedAt             time.Time   `json:"created_at"`
	UpdatedAt             time.Time   `json:"updated_at"`
	CompletedAt           time.Time   `json:"completed_at,omitempty"`
}

type ProposedEnvelope struct {
	AllowedTools      []string  `json:"allowed_tools"`
	AllowedRecipients []string  `json:"allowed_recipients,omitempty"`
	AllowedDomains    []string  `json:"allowed_domains,omitempty"`
	MaxBudgetMicros   int64     `json:"max_budget_micros"`
	MaxRuns           int       `json:"max_runs"`
	MaxStepsPerRun    int       `json:"max_steps_per_run"`
	ExpiresAt         time.Time `json:"expires_at,omitempty"`
}

type Envelope struct {
	ID                string    `json:"id"`
	GoalID            string    `json:"goal_id"`
	Revision          int       `json:"revision"`
	AllowedTools      []string  `json:"allowed_tools"`
	AllowedRecipients []string  `json:"allowed_recipients,omitempty"`
	AllowedDomains    []string  `json:"allowed_domains,omitempty"`
	MaxBudgetMicros   int64     `json:"max_budget_micros"`
	MaxRuns           int       `json:"max_runs"`
	MaxStepsPerRun    int       `json:"max_steps_per_run"`
	Digest            string    `json:"digest"`
	ApprovedBy        string    `json:"approved_by"`
	ApprovedAt        time.Time `json:"approved_at"`
	ExpiresAt         time.Time `json:"expires_at,omitempty"`
	RevokedAt         time.Time `json:"revoked_at,omitempty"`
}

func (e *Envelope) ActiveAt(now time.Time) bool {
	if e == nil || !e.RevokedAt.IsZero() {
		return false
	}
	if !e.ExpiresAt.IsZero() && !now.Before(e.ExpiresAt) {
		return false
	}
	return true
}

func (e *Envelope) ToToolRestriction() *turn.ToolRestriction {
	if e == nil {
		return &turn.ToolRestriction{DenyDestructive: true, DenyTrustGrant: true}
	}
	return &turn.ToolRestriction{
		Allowed:           slices.Clone(e.AllowedTools),
		AllowedRecipients: slices.Clone(e.AllowedRecipients),
		AllowedDomains:    slices.Clone(e.AllowedDomains),
		DenyDestructive:   true,
		DenyTrustGrant:    true,
	}
}

type PlanStep struct {
	ID      string `json:"id,omitempty"`
	Title   string `json:"title"`
	Details string `json:"details,omitempty"`
	Slot    string `json:"slot,omitempty"`
	State   string `json:"state,omitempty"`
	Result  string `json:"result,omitempty"`
}

type QuestionAbout struct {
	Kind    string `json:"kind"`
	RunID   string `json:"run_id"`
	Title   string `json:"title,omitempty"`
	Outside bool   `json:"outside,omitempty"`
}

type QuestionPayload struct {
	Text    string         `json:"text"`
	Options []string       `json:"options,omitempty"`
	Outside bool           `json:"outside,omitempty"`
	About   *QuestionAbout `json:"about,omitempty"`
}

type GoalQuestion struct {
	ID         string          `json:"id"`
	GoalID     string          `json:"goal_id"`
	StepID     string          `json:"step_id,omitempty"`
	Payload    QuestionPayload `json:"payload"`
	State      string          `json:"state"`
	Answer     string          `json:"answer,omitempty"`
	AnsweredAt time.Time       `json:"answered_at,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
}

type WorkflowSpecRef struct {
	SlotName  string          `json:"slot_name"`
	Objective string          `json:"objective,omitempty"`
	SpecJSON  json.RawMessage `json:"spec"`
}

type WatcherSpec struct {
	Key             string          `json:"key"`
	Name            string          `json:"name"`
	Kind            string          `json:"kind"`
	Source          string          `json:"source"`
	ConditionJSON   json.RawMessage `json:"condition"`
	Priority        string          `json:"priority,omitempty"`
	ScheduleExpr    string          `json:"schedule_expr,omitempty"`
	When            json.RawMessage `json:"when,omitempty"`
	FireAt          string          `json:"fire_at,omitempty"`
	ExpiresAt       string          `json:"expires_at,omitempty"`
	CooldownSeconds int64           `json:"cooldown_seconds,omitempty"`
}

type Plan struct {
	ID                  string            `json:"id"`
	GoalID              string            `json:"goal_id"`
	Revision            int               `json:"revision"`
	Status              string            `json:"status"`
	Summary             string            `json:"summary"`
	Steps               []PlanStep        `json:"steps"`
	Workflows           []WorkflowSpecRef `json:"workflows"`
	Watchers            []WatcherSpec     `json:"watchers"`
	ProposedEnvelope    ProposedEnvelope  `json:"proposed_envelope"`
	RenderedPlan        string            `json:"rendered_plan"`
	PlanDigest          string            `json:"plan_digest"`
	ExpansionReasons    []string          `json:"expansion_reasons,omitempty"`
	TaintedSource       bool              `json:"tainted_source"`
	ApprovalRequestedAt time.Time         `json:"approval_requested_at,omitempty"`
	ApprovalRemindedAt  time.Time         `json:"approval_reminded_at,omitempty"`
	ApprovedAt          time.Time         `json:"approved_at,omitempty"`
	CreatedAt           time.Time         `json:"created_at"`
	UpdatedAt           time.Time         `json:"updated_at"`
}

type GoalRun struct {
	ID            string    `json:"id"`
	GoalID        string    `json:"goal_id"`
	PlanRevision  int       `json:"plan_revision"`
	SlotName      string    `json:"slot_name"`
	DurableKey    string    `json:"durable_key"`
	WorkflowRunID string    `json:"workflow_run_id,omitempty"`
	WorkflowDefID string    `json:"workflow_def_id,omitempty"`
	Status        string    `json:"status"`
	ErrorCode     string    `json:"error_code,omitempty"`
	ResultSummary string    `json:"result_summary,omitempty"`
	Tainted       bool      `json:"tainted"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type GoalTrigger struct {
	ID                 string    `json:"id"`
	GoalID             string    `json:"goal_id"`
	PlanRevision       int       `json:"plan_revision"`
	WatcherKey         string    `json:"watcher_key"`
	ProactiveTriggerID string    `json:"proactive_trigger_id"`
	State              string    `json:"state"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

type GoalEvent struct {
	ID         string          `json:"id"`
	GoalID     string          `json:"goal_id"`
	Kind       string          `json:"kind"`
	Summary    string          `json:"summary"`
	DetailJSON json.RawMessage `json:"detail_json"`
	Tainted    bool            `json:"tainted"`
	CreatedAt  time.Time       `json:"created_at"`
}

type GoalSnapshot struct {
	ID                 string    `json:"id"`
	Title              string    `json:"title"`
	Status             string    `json:"status"`
	Summary            string    `json:"summary,omitempty"`
	PauseReason        string    `json:"pause_reason,omitempty"`
	DeadlineAt         time.Time `json:"deadline_at,omitempty"`
	BudgetMicros       int64     `json:"budget_micros"`
	BudgetUsedMicros   int64     `json:"budget_used_micros"`
	ActivePlanRevision int       `json:"active_plan_revision"`
	PendingApprovalRev int       `json:"pending_approval_revision,omitempty"`
	PendingPlanDigest  string    `json:"pending_plan_digest,omitempty"`
	RunningWorkflows   int       `json:"running_workflows"`
	CompletedWorkflows int       `json:"completed_workflows"`
	ActiveWatchers     int       `json:"active_watchers"`
	TaintedExternal    bool      `json:"tainted_external"`
	UpdatedAt          time.Time `json:"updated_at"`
}
