package goals

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/usage"
)

type WorkflowValidation struct {
	StepCount         int
	UsedTools         []string
	UsedRecipients    []string
	UsedDomains       []string
	HasExternalSink   bool
	UnrestrictedSinks []string
}

type GoalWorkflowLaunch struct {
	GoalID          string
	PlanRevision    int
	SlotName        string
	DurableKey      string
	AgentID         string
	SessionID       string
	Reply           ReplyTarget
	Tainted         bool
	Objective       string
	SpecJSON        json.RawMessage
	ToolConstraints *turn.ToolRestriction
}

type WorkflowRunInfo struct {
	RunID     string
	Status    string
	ErrorCode string
	Summary   string
	Tainted   bool
}

type WorkflowPort interface {
	ValidateGoalWorkflow(ctx context.Context, agentID string, rawSpec json.RawMessage, constraints *turn.ToolRestriction) (WorkflowValidation, error)
	LaunchGoalWorkflow(ctx context.Context, req *GoalWorkflowLaunch) (runID, defID string, err error)
	GetWorkflowRun(ctx context.Context, runID string) (WorkflowRunInfo, error)
	CancelWorkflowRun(ctx context.Context, runID string) error
}

type TriggerHandoffEvent struct {
	ID           string
	TriggerID    string
	ConsumerRef  string
	FireCount    int64
	FiredAt      time.Time
	Untrusted    bool
	TriggerState string
	Payload      json.RawMessage
}

type TriggerPort interface {
	ArmGoalTrigger(ctx context.Context, goalID string, spec *WatcherSpec) (triggerID string, err error)
	EvaluateGoalTriggers(ctx context.Context, now time.Time) (int, error)
	PauseGoalTriggers(ctx context.Context, goalID string) error
	ResumeGoalTriggers(ctx context.Context, goalID string) error
	DeleteGoalTriggers(ctx context.Context, goalID string) error
	UpdateGoalTriggersWhen(ctx context.Context, goalID, whenJSON string) error
	ListPendingGoalHandoffs(ctx context.Context, limit int) ([]TriggerHandoffEvent, error)
	AckGoalHandoff(ctx context.Context, id string, ackedAt time.Time) error
}

type BudgetPort interface {
	PoolStatus(ctx context.Context, pool string) (*usage.Status, error)
	ScopeStatus(ctx context.Context, scopeKey string) (*usage.ScopeStatus, error)
	SetScopeCap(ctx context.Context, scopeKey string, capMicros int64) error
	DisableScopeCap(ctx context.Context, scopeKey string) error
}

type ToolRiskInfo struct {
	Exists             bool
	ActionCategory     auratools.ActionCategory
	BannedFromEnvelope bool
	BanReason          string
	ExternalSink       bool
	RequiresRecipients bool
	RequiresDomains    bool
}

type ToolRiskInspector interface {
	InspectToolRisk(toolName string) (ToolRiskInfo, bool)
}

type DependencyStatus struct {
	Key     string
	Healthy bool
	Reason  string
}

type DependencyHealthPort interface {
	CheckDependency(ctx context.Context, key string) (DependencyStatus, error)
}

type NotifyRequest struct {
	IdempotencyKey   string
	Priority         string
	DestinationAlias string
	Title            string
	Body             string
	Tainted          bool
	GoalID           string
	SessionID        string
	Outcome          string
}

type Notifier interface {
	Notify(ctx context.Context, req *NotifyRequest) (string, error)
}

type CheckOutcome struct {
	GoalID             string `json:"goal_id,omitempty"`
	CheckedGoals       int    `json:"checked_goals"`
	EvaluatedTriggers  int    `json:"evaluated_triggers"`
	ProcessedHandoffs  int    `json:"processed_handoffs"`
	ReconciledRuns     int    `json:"reconciled_runs"`
	ReplannedGoals     int    `json:"replanned_goals"`
	TransitionsApplied int    `json:"transitions_applied"`
}

type CheckRunner interface {
	RunCheck(ctx context.Context, goalID string, deterministicOnly bool) (*CheckOutcome, error)
}

const (
	PlanActionNoop     = "noop"
	PlanActionAsk      = "ask"
	PlanActionComplete = "complete"
	PlanActionReplan   = "replan"
	PlanActionFail     = "fail"
)

type PlannerAsk struct {
	Question string         `json:"question"`
	Options  []string       `json:"options,omitempty"`
	About    *QuestionAbout `json:"about,omitempty"`
	StepID   string         `json:"step_id,omitempty"`
	Blocked  bool           `json:"blocked,omitempty"`
}

type PlanNextRequest struct {
	Goal           *Goal
	ActiveEnvelope *Envelope
	LatestPlan     *Plan
	Runs           []GoalRun
	Triggers       []GoalTrigger
	OpenQuestion   *GoalQuestion
	Questions      []GoalQuestion
	RecentEvents   []GoalEvent
	TriggerEvent   *TriggerHandoffEvent
	Reason         string
	Tainted        bool
}

type PlanDecision struct {
	Action      string         `json:"action"`
	Summary     string         `json:"summary,omitempty"`
	Reason      string         `json:"reason,omitempty"`
	Plan        *PlanGoalInput `json:"plan,omitempty"`
	Ask         *PlannerAsk    `json:"ask,omitempty"`
	StepUpdates []PlanStep     `json:"step_updates,omitempty"`
}

type Planner interface {
	PlanNext(ctx context.Context, req *PlanNextRequest) (*PlanDecision, error)
}

var depSegmentPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

func ValidateDependencyKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" {
		return "", errorf(ErrorCodeDependencyInvalid, "dependency key must not be empty")
	}
	switch key {
	case "provider", "mcp", "plugin":
		return key, nil
	case "channel:discord", "channel:telegram", "channel:email":
		return key, nil
	}
	prefix, rest, hasColon := strings.Cut(key, ":")
	if !hasColon || rest == "" {
		return "", errorf(ErrorCodeDependencyInvalid, "invalid dependency key %q", raw)
	}
	switch prefix {
	case "provider", "mcp", "plugin":
		if !depSegmentPattern.MatchString(rest) {
			return "", errorf(ErrorCodeDependencyInvalid, "invalid dependency identifier in %q", raw)
		}
		return prefix + ":" + rest, nil
	default:
		return "", errorf(ErrorCodeDependencyInvalid, "unsupported dependency key %q", raw)
	}
}
