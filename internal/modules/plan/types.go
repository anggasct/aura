package plan

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type State string

const (
	StateDraft            State = "draft"
	StateAwaitingApproval State = "awaiting_approval"
	StateApproved         State = "approved"
	StateExecuting        State = "executing"
	StatePaused           State = "paused"
	StateRejected         State = "rejected"
	StateCompleted        State = "completed"
	StateCancelled        State = "cancelled"
	StateFailed           State = "failed"
)

type StepState string

const (
	StepPending    StepState = "pending"
	StepInProgress StepState = "in_progress"
	StepCompleted  StepState = "completed"
	StepFailed     StepState = "failed"
	StepSkipped    StepState = "skipped"
)

type RiskClass string

const (
	RiskRead        RiskClass = "read"
	RiskChange      RiskClass = "change"
	RiskDestructive RiskClass = "destructive"
)

const (
	EventIDPrefix = "plan:"

	EventKindStarted          = "plan.started"
	EventKindRevised          = "plan.revised"
	EventKindApprovalRequired = "plan.approval_required"
	EventKindApproved         = "plan.approved"
	EventKindRejected         = "plan.rejected"
	EventKindExecutionStarted = "plan.execution_started"
	EventKindStepStarted      = "plan.step_started"
	EventKindStepCompleted    = "plan.step_completed"
	EventKindStepFailed       = "plan.step_failed"
	EventKindPaused           = "plan.paused"
	EventKindCompleted        = "plan.completed"
	EventKindCancelled        = "plan.cancelled"
	EventKindTodoUpdated      = "todo.updated"

	maxGoalBytes   = 1024
	maxScopeBytes  = 256
	maxToolBytes   = 128
	maxStepIDBytes = 64
	maxFocusBytes  = 160
	maxReasonBytes = 512
)

type Step struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Tool      string    `json:"tool,omitempty"`
	Risk      RiskClass `json:"risk,omitempty"`
	Scope     string    `json:"scope,omitempty"`
	DependsOn []string  `json:"depends_on,omitempty"`
	State     StepState `json:"state"`
	Detail    string    `json:"detail,omitempty"`
}

type Plan struct {
	ID                string    `json:"id"`
	SessionID         string    `json:"session_id"`
	OwnerID           string    `json:"owner_id"`
	Goal              string    `json:"goal"`
	State             State     `json:"state"`
	Revision          int       `json:"revision"`
	Digest            string    `json:"digest,omitempty"`
	PolicyVersion     string    `json:"policy_version,omitempty"`
	CapabilityDigest  string    `json:"capability_digest,omitempty"`
	Steps             []Step    `json:"steps"`
	ApprovedBy        string    `json:"approved_by,omitempty"`
	ApprovedAt        time.Time `json:"approved_at,omitempty"`
	ApprovalExpiresAt time.Time `json:"approval_expires_at,omitempty"`
	Reason            string    `json:"reason,omitempty"`
	UpdatedAt         time.Time `json:"updated_at,omitempty"`
}

type TodoItem struct {
	ID     string    `json:"id"`
	Title  string    `json:"title"`
	Status StepState `json:"status"`
}

type SessionState struct {
	Plan      *Plan      `json:"plan,omitempty"`
	Todos     []TodoItem `json:"todos,omitempty"`
	Focus     string     `json:"focus,omitempty"`
	UpdatedAt time.Time  `json:"updated_at,omitempty"`
}

func (s State) IsReadOnly() bool {
	return s == StateDraft || s == StateAwaitingApproval || s == StatePaused
}

func (s State) IsTerminal() bool {
	return s == StateCompleted || s == StateCancelled || s == StateRejected || s == StateFailed
}

func validStepState(st StepState) bool {
	switch st {
	case StepPending, StepInProgress, StepCompleted, StepFailed, StepSkipped:
		return true
	default:
		return false
	}
}

func validRiskClass(r RiskClass) bool {
	switch r {
	case "", RiskRead, RiskChange, RiskDestructive:
		return true
	default:
		return false
	}
}

func validateBoundedText(field, value string, maxBytes int, required bool) (string, error) {
	trimmed := strings.TrimSpace(value)
	if required && trimmed == "" {
		return "", errPlan(ErrorCodeInvalidArgument, field+" must not be empty")
	}
	if !utf8.ValidString(trimmed) {
		return "", errPlan(ErrorCodeInvalidArgument, field+" must be valid UTF-8")
	}
	if len(trimmed) > maxBytes {
		return "", errPlan(ErrorCodePlanTooLarge, fmt.Sprintf("%s exceeds %d bytes", field, maxBytes))
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) && r != '\t' {
			return "", errPlan(ErrorCodeInvalidArgument, field+" must not contain control characters")
		}
	}
	return trimmed, nil
}

func validatePlanSteps(raw []Step, cfg Config) ([]Step, error) {
	if len(raw) == 0 {
		return nil, errPlan(ErrorCodeInvalidArgument, "plan must include at least one step")
	}
	if len(raw) > cfg.MaxSteps {
		return nil, errPlan(ErrorCodePlanTooLarge, fmt.Sprintf("plan has %d steps, exceeding limit %d", len(raw), cfg.MaxSteps))
	}
	seen := make(map[string]int, len(raw))
	out := make([]Step, len(raw))
	for i := range raw {
		step := raw[i]
		id, err := validateBoundedText("step.id", step.ID, maxStepIDBytes, true)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[id]; dup {
			return nil, errPlan(ErrorCodeInvalidArgument, fmt.Sprintf("duplicate step id %q", id))
		}
		seen[id] = i
		title, err := validateBoundedText("step.title", step.Title, cfg.MaxStepTitleBytes, true)
		if err != nil {
			return nil, err
		}
		toolName, err := validateBoundedText("step.tool", step.Tool, maxToolBytes, false)
		if err != nil {
			return nil, err
		}
		scope, err := validateBoundedText("step.scope", step.Scope, maxScopeBytes, false)
		if err != nil {
			return nil, err
		}
		if !validRiskClass(step.Risk) {
			return nil, errPlan(ErrorCodeInvalidArgument, fmt.Sprintf("invalid risk class %q", step.Risk))
		}
		risk := step.Risk
		if risk == "" {
			risk = RiskChange
		}
		deps := make([]string, 0, len(step.DependsOn))
		for _, dep := range step.DependsOn {
			depID, depErr := validateBoundedText("step.depends_on", dep, maxStepIDBytes, true)
			if depErr != nil {
				return nil, depErr
			}
			if depID == id {
				return nil, errPlan(ErrorCodeInvalidArgument, fmt.Sprintf("step %q cannot depend on itself", id))
			}
			if !slices.Contains(deps, depID) {
				deps = append(deps, depID)
			}
		}
		out[i] = Step{
			ID:        id,
			Title:     title,
			Tool:      toolName,
			Risk:      risk,
			Scope:     scope,
			DependsOn: deps,
			State:     StepPending,
		}
	}
	for i := range out {
		for _, dep := range out[i].DependsOn {
			if _, ok := seen[dep]; !ok {
				return nil, errPlan(ErrorCodeInvalidArgument, fmt.Sprintf("step %q depends on unknown step %q", out[i].ID, dep))
			}
		}
	}
	if err := detectDependencyCycles(out, seen); err != nil {
		return nil, err
	}
	return out, nil
}

func detectDependencyCycles(steps []Step, index map[string]int) error {
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	marks := make([]int, len(steps))
	var dfs func(i int) error
	dfs = func(i int) error {
		marks[i] = visiting
		for _, dep := range steps[i].DependsOn {
			next := index[dep]
			switch marks[next] {
			case visiting:
				return errPlan(ErrorCodeInvalidArgument, fmt.Sprintf("cyclic dependency involving step %q", dep))
			case unvisited:
				if err := dfs(next); err != nil {
					return err
				}
			}
		}
		marks[i] = visited
		return nil
	}
	for i := range steps {
		if marks[i] == unvisited {
			if err := dfs(i); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateTodoItems(raw []TodoItem, cfg Config) ([]TodoItem, error) {
	if len(raw) > cfg.MaxSteps {
		return nil, errPlan(ErrorCodePlanTooLarge, fmt.Sprintf("todo list has %d items, exceeding limit %d", len(raw), cfg.MaxSteps))
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]TodoItem, len(raw))
	for i := range raw {
		item := raw[i]
		id := strings.TrimSpace(item.ID)
		if id == "" {
			id = strconv.Itoa(i + 1)
		}
		id, err := validateBoundedText("todo.id", id, maxStepIDBytes, true)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[id]; dup {
			return nil, errPlan(ErrorCodeInvalidArgument, fmt.Sprintf("duplicate todo id %q", id))
		}
		seen[id] = struct{}{}
		title, err := validateBoundedText("todo.title", item.Title, cfg.MaxStepTitleBytes, true)
		if err != nil {
			return nil, err
		}
		status := item.Status
		if status == "" {
			status = StepPending
		}
		if !validStepState(status) {
			return nil, errPlan(ErrorCodeInvalidArgument, fmt.Sprintf("invalid todo status %q", status))
		}
		out[i] = TodoItem{
			ID:     id,
			Title:  title,
			Status: status,
		}
	}
	return out, nil
}

type canonicalPlanDigestInput struct {
	PlanID           string          `json:"plan_id"`
	SessionID        string          `json:"session_id"`
	Revision         int             `json:"revision"`
	Goal             string          `json:"goal"`
	PolicyVersion    string          `json:"policy_version"`
	CapabilityDigest string          `json:"capability_digest"`
	Steps            []canonicalStep `json:"steps"`
}

type canonicalStep struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Tool      string    `json:"tool,omitempty"`
	Risk      RiskClass `json:"risk,omitempty"`
	Scope     string    `json:"scope,omitempty"`
	DependsOn []string  `json:"depends_on,omitempty"`
}

func computePlanDigest(planID, sessionID string, revision int, goal, policyVersion, capDigest string, steps []Step) string {
	canonSteps := make([]canonicalStep, len(steps))
	for i := range steps {
		deps := slices.Clone(steps[i].DependsOn)
		slices.Sort(deps)
		canonSteps[i] = canonicalStep{
			ID:        steps[i].ID,
			Title:     steps[i].Title,
			Tool:      steps[i].Tool,
			Risk:      steps[i].Risk,
			Scope:     steps[i].Scope,
			DependsOn: deps,
		}
	}
	payload, err := json.Marshal(canonicalPlanDigestInput{
		PlanID:           planID,
		SessionID:        sessionID,
		Revision:         revision,
		Goal:             goal,
		PolicyVersion:    policyVersion,
		CapabilityDigest: capDigest,
		Steps:            canonSteps,
	})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}
