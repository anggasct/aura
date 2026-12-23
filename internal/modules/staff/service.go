package staff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
	"golang.org/x/sync/errgroup"
)

const (
	SnapshotSchemaVersion = 1

	defaultDelegationTimeout = 5 * time.Minute
	maxTaskRunes             = 16000
	maxTaskSummaryRunes      = 120
	maxListedDelegations     = 100
)

type DelegationTaskSpec struct {
	AgentID        string        `json:"agent_id,omitempty"`
	RoutingTags    []string      `json:"routing_tags,omitempty"`
	Task           string        `json:"task"`
	Tools          []string      `json:"tools,omitempty"`
	BudgetTokens   int64         `json:"budget_tokens,omitempty"`
	Timeout        time.Duration `json:"-"`
	TimeoutSeconds int           `json:"timeout_seconds,omitempty"`
	IdempotencyKey string        `json:"idempotency_key,omitempty"`
	WorkspaceMode  string        `json:"workspace_mode,omitempty"`
	RepoPath       string        `json:"repo_path,omitempty"`
	BaseRef        string        `json:"base_ref,omitempty"`
}

type DelegateRequest struct {
	IdempotencyKey     string
	PrincipalClass     principal.Class
	OwnerID            string
	CoordinatorAgentID string
	ParentSessionID    string
	ParentTurnID       string
	ParentInvocation   string
	ParentOrigin       turn.Origin
	ParentReplyCtx     json.RawMessage
	ParentWakeupDepth  int
	ParentTainted      bool
	ParentTaintSource  string
	ParentDeadline     time.Time
	ParentBudgetTokens int64
	ParentBudgetCost   float64
	ParentBudgetTools  int
	ExecutionTarget    *turn.ExecutionTarget
	Background         bool
	Timeout            time.Duration
	Tasks              []DelegationTaskSpec
}

type MessageRequest struct {
	IdempotencyKey       string
	PrincipalClass       principal.Class
	OwnerID              string
	ParentSessionID      string
	RequireParentSession bool
	ParentOrigin         turn.Origin
	ParentTainted        bool
	ParentTaintSource    string
	ParentDeadline       time.Time
	ChildID              string
	Message              string
	Interrupt            bool
	Background           bool
	AdditionalTokens     int64
	Timeout              time.Duration
}

type MessageResponse struct {
	ChildID        string `json:"child_id"`
	ChildSessionID string `json:"child_session_id,omitempty"`
	Generation     int    `json:"generation"`
	State          string `json:"state"`
	DeliveredMode  string `json:"delivered_mode"`
	Status         string `json:"status,omitempty"`
	Output         string `json:"output,omitempty"`
	TokensUsed     int64  `json:"tokens_used,omitempty"`
	CostMicros     int64  `json:"cost_micros,omitempty"`
	TimedOut       bool   `json:"timed_out,omitempty"`
	Tainted        bool   `json:"tainted"`
}

type DelegationOutcome struct {
	ChildID        string   `json:"child_id"`
	ChildSessionID string   `json:"child_session_id,omitempty"`
	SpecialistID   string   `json:"specialist_id"`
	SpecialistName string   `json:"specialist_name"`
	TaskSummary    string   `json:"task_summary"`
	State          string   `json:"state"`
	Status         string   `json:"status,omitempty"`
	Output         string   `json:"output,omitempty"`
	Background     bool     `json:"background"`
	BudgetTokens   int64    `json:"budget_tokens,omitempty"`
	TokensUsed     int64    `json:"tokens_used"`
	CostMicros     int64    `json:"cost_micros"`
	Tainted        bool     `json:"tainted"`
	ErrorCode      string   `json:"error_code,omitempty"`
	ErrorMessage   string   `json:"error_message,omitempty"`
	FailedTool     string   `json:"failed_tool,omitempty"`
	WorkspaceRoot  string   `json:"workspace_root,omitempty"`
	WorktreeBranch string   `json:"worktree_branch,omitempty"`
	ChangedFiles   []string `json:"changed_files,omitempty"`
	CommitsAhead   int      `json:"commits_ahead,omitempty"`
	Dirty          bool     `json:"dirty,omitempty"`
	DiffStat       string   `json:"diff_stat,omitempty"`
}

type PendingClarificationView struct {
	TokenID        string `json:"token_id"`
	ChildID        string `json:"child_id"`
	SpecialistID   string `json:"specialist_id"`
	SpecialistName string `json:"specialist_name"`
	Question       string `json:"question"`
	ContextSummary string `json:"context_summary,omitempty"`
	ExpiresAt      string `json:"expires_at"`
}

type MissingDelegation struct {
	ChildID        string `json:"child_id"`
	SpecialistID   string `json:"specialist_id"`
	SpecialistName string `json:"specialist_name"`
	Reason         string `json:"reason"`
	Detail         string `json:"detail,omitempty"`
}

type AttributionEntry struct {
	ChildID        string `json:"child_id"`
	SpecialistID   string `json:"specialist_id"`
	SpecialistName string `json:"specialist_name"`
	State          string `json:"state"`
	TokensUsed     int64  `json:"tokens_used"`
	CostMicros     int64  `json:"cost_micros"`
}

type DelegateResponse struct {
	Delegations           []DelegationOutcome        `json:"delegations"`
	PendingClarifications []PendingClarificationView `json:"pending_clarifications"`
	AwaitingClarification bool                       `json:"awaiting_clarification"`
	CompletedCount        int                        `json:"completed_count"`
	FailedCount           int                        `json:"failed_count"`
	TimedOutCount         int                        `json:"timed_out_count"`
	Tainted               bool                       `json:"tainted"`
	Missing               []MissingDelegation        `json:"missing"`
	Attribution           []AttributionEntry         `json:"attribution"`
	Guidance              string                     `json:"guidance"`
}

type ListFilter struct {
	ParentSessionID string
	State           string
	Limit           int
}

type StaffSnapshotItem struct {
	ChildID              string   `json:"child_id"`
	ChildSessionID       string   `json:"child_session_id,omitempty"`
	SpecialistID         string   `json:"specialist_id"`
	SpecialistName       string   `json:"specialist_name"`
	TaskSummary          string   `json:"task_summary"`
	State                string   `json:"state"`
	Background           bool     `json:"background"`
	BudgetTokens         int64    `json:"budget_tokens,omitempty"`
	TokensUsed           int64    `json:"tokens_used"`
	CostMicros           int64    `json:"cost_micros"`
	Tainted              bool     `json:"tainted"`
	PendingClarification string   `json:"pending_clarification"`
	ErrorCode            string   `json:"error_code,omitempty"`
	ErrorMessage         string   `json:"error_message,omitempty"`
	FailedTool           string   `json:"failed_tool,omitempty"`
	WorkspaceRoot        string   `json:"workspace_root,omitempty"`
	WorktreeBranch       string   `json:"worktree_branch,omitempty"`
	ChangedFiles         []string `json:"changed_files,omitempty"`
	CommitsAhead         int      `json:"commits_ahead,omitempty"`
	Dirty                bool     `json:"dirty,omitempty"`
	DiffStat             string   `json:"diff_stat,omitempty"`
}

type StaffSnapshot struct {
	SchemaVersion int                 `json:"schema_version"`
	Rows          []StaffSnapshotItem `json:"rows"`
}

type CancelRequest struct {
	ParentSessionID string
	ParentTurnID    string
	ChildID         string
	All             bool
}

type ServiceDeps struct {
	Config      *Config
	Catalog     SpecialistCatalog
	Backend     DelegationBackend
	Store       *SQLiteStore
	Bus         *ClarificationBus
	TaintReader TaintReader
	Secrets     secret.Source
	Now         func() time.Time
}

type Service struct {
	cfg         *Config
	catalog     SpecialistCatalog
	backend     DelegationBackend
	store       *SQLiteStore
	bus         *ClarificationBus
	taintReader TaintReader
	secrets     secret.Source
	now         func() time.Time
}

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil {
		return nil, errNilArgument("deps")
	}
	if deps.Catalog == nil {
		return nil, errNilArgument("catalog")
	}
	if deps.Backend == nil {
		return nil, errNilArgument("backend")
	}
	if deps.Store == nil {
		return nil, errNilArgument("store")
	}
	cfg := deps.Config
	if cfg == nil {
		cfg = Default()
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	bus := deps.Bus
	if bus == nil {
		bus = NewClarificationBus()
	}
	return &Service{
		cfg:         cfg,
		catalog:     deps.Catalog,
		backend:     deps.Backend,
		store:       deps.Store,
		bus:         bus,
		taintReader: deps.TaintReader,
		secrets:     deps.Secrets,
		now:         now,
	}, nil
}

func (s *Service) ListSpecialists(coordinatorID string) []SpecialistInfo {
	if s == nil || s.catalog == nil {
		return nil
	}
	id := strings.TrimSpace(coordinatorID)
	if id == "" {
		id = "main"
	}
	return s.catalog.SpecialistsFor(id)
}

type resolvedTaskPlan struct {
	spec          SpecialistInfo
	task          string
	summary       string
	tools         []string
	allowedTools  []string
	budgetTokens  int64
	budgetCost    int64
	budgetTools   int
	timeout       time.Duration
	idempKey      string
	workspaceMode string
	repoPath      string
	baseRef       string
}

func (s *Service) Delegate(ctx context.Context, req *DelegateRequest) (DelegateResponse, error) {
	if s == nil || s.catalog == nil || s.backend == nil || s.store == nil {
		return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeUnavailable, "staff service is unavailable"))
	}
	if req == nil {
		return DelegateResponse{}, markPreFlight(errNilArgument("request"))
	}
	if req.PrincipalClass != principal.ClassOwner {
		return DelegateResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "only owner principals may delegate to specialists"))
	}
	if req.ParentOrigin == turn.OriginChild || req.ParentOrigin == turn.OriginWorkflow {
		return DelegateResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "nested delegation from %s origin is not permitted", req.ParentOrigin))
	}
	if req.Background && req.ParentWakeupDepth >= maxStaffWakeupDepth {
		return DelegateResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "background delegation wakeup depth limit (%d) reached", maxStaffWakeupDepth))
	}
	if len(req.Tasks) == 0 {
		return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "at least one delegation task is required"))
	}
	if len(req.Tasks) > s.cfg.MaxFanOut {
		return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeFanOutExceeded, "requested %d parallel tasks exceeds max_fan_out (%d)", len(req.Tasks), s.cfg.MaxFanOut))
	}
	coordinatorID := strings.TrimSpace(req.CoordinatorAgentID)
	if coordinatorID == "" {
		coordinatorID = "main"
	}
	now := s.now().UTC()
	var remainingDeadline time.Duration
	if !req.ParentDeadline.IsZero() {
		remainingDeadline = req.ParentDeadline.UTC().Sub(now)
		if remainingDeadline <= 0 {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeBudgetExceeded, "parent turn deadline already expired"))
		}
	}

	var screen secret.Screen
	if s.secrets != nil {
		snap, err := s.secrets.Snapshot(ctx)
		if err != nil {
			return DelegateResponse{}, markPreFlight(Wrapf(ErrorCodePermissionDenied, err, "secret screening failed closed"))
		}
		screen = snap
	}

	taskCount := int64(len(req.Tasks))
	var perTaskTokenCap int64
	if req.ParentBudgetTokens > 0 {
		perTaskTokenCap = req.ParentBudgetTokens / taskCount
		if perTaskTokenCap < 1 {
			perTaskTokenCap = 1
		}
	}
	var perTaskCostMicros int64
	if req.ParentBudgetCost > 0 {
		totalMicros := int64(req.ParentBudgetCost * 1_000_000)
		perTaskCostMicros = totalMicros / taskCount
		if perTaskCostMicros < 1 {
			perTaskCostMicros = 1
		}
	}
	var perTaskToolsCap int
	if req.ParentBudgetTools > 0 {
		perTaskToolsCap = req.ParentBudgetTools / len(req.Tasks)
		if perTaskToolsCap < 1 {
			perTaskToolsCap = 1
		}
	}

	plans := make([]resolvedTaskPlan, len(req.Tasks))
	seenIdemp := make(map[string]struct{}, len(req.Tasks))
	for i := range req.Tasks {
		t := &req.Tasks[i]
		taskText := strings.TrimSpace(t.Task)
		if taskText == "" || utf8.RuneCountInString(taskText) > maxTaskRunes {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "task %d must be between 1 and %d runes", i+1, maxTaskRunes))
		}
		var preferID *string
		if id := strings.TrimSpace(t.AgentID); id != "" {
			preferID = &id
		}
		spec, err := s.catalog.ResolveSpecialist(coordinatorID, t.RoutingTags, preferID)
		if err != nil {
			return DelegateResponse{}, markPreFlight(Wrapf(ErrorCodeSpecialistDenied, err, "task %d specialist resolution failed", i+1))
		}
		allowedTools, allowed := s.catalog.EffectiveDelegatedTools(coordinatorID, spec.ID)
		if !allowed {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeSpecialistDenied, "coordinator %q is not permitted to delegate to specialist %q", coordinatorID, spec.ID))
		}
		var requestedTools []string
		if len(t.Tools) > 0 {
			allowedSet := make(map[string]struct{}, len(allowedTools))
			for _, name := range allowedTools {
				allowedSet[name] = struct{}{}
			}
			requestedTools = make([]string, 0, len(t.Tools))
			for _, rawTool := range t.Tools {
				name := strings.TrimSpace(rawTool)
				if name == "" {
					continue
				}
				if _, ok := allowedSet[name]; !ok {
					return DelegateResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "tool %q is not permitted for specialist %q", name, spec.ID))
				}
				if !slices.Contains(requestedTools, name) {
					requestedTools = append(requestedTools, name)
				}
			}
		}
		if t.BudgetTokens < 0 {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "task %d budget_tokens must be >= 0", i+1))
		}
		budgetTokens := s.resolveTaskBudgetTokens(t.BudgetTokens, spec.DefaultBudgetTokens, perTaskTokenCap)
		timeout := t.Timeout
		if timeout <= 0 && t.TimeoutSeconds > 0 {
			timeout = time.Duration(t.TimeoutSeconds) * time.Second
		}
		if timeout <= 0 {
			timeout = req.Timeout
		}
		if timeout <= 0 {
			timeout = defaultDelegationTimeout
		}
		if remainingDeadline > 0 && timeout > remainingDeadline {
			timeout = remainingDeadline
		}
		idempKey := strings.TrimSpace(t.IdempotencyKey)
		if idempKey != "" {
			if _, dup := seenIdemp[idempKey]; dup {
				return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "duplicate idempotency_key %q in delegation batch", idempKey))
			}
			seenIdemp[idempKey] = struct{}{}
		} else if strings.TrimSpace(req.IdempotencyKey) != "" {
			idempKey = fmt.Sprintf("%s:%d", strings.TrimSpace(req.IdempotencyKey), i)
		}
		workspaceMode := strings.TrimSpace(t.WorkspaceMode)
		repoPath := strings.TrimSpace(t.RepoPath)
		baseRef := strings.TrimSpace(t.BaseRef)
		if workspaceMode != "" && workspaceMode != "shared" && workspaceMode != "worktree" {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "task %d workspace_mode must be shared or worktree", i+1))
		}
		if workspaceMode != "worktree" && (repoPath != "" || baseRef != "") {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "task %d repo_path and base_ref require workspace_mode=worktree", i+1))
		}
		if len(repoPath) > maxRepoPathBytes {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "task %d repo_path exceeds %d bytes", i+1, maxRepoPathBytes))
		}
		if strings.ContainsRune(repoPath, 0) {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "task %d repo_path contains NUL byte", i+1))
		}
		if len(baseRef) > maxBaseRefBytes {
			return DelegateResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "task %d base_ref exceeds %d bytes", i+1, maxBaseRefBytes))
		}
		if err := workspace.ValidateWorktreeBaseRef(baseRef); err != nil {
			return DelegateResponse{}, markPreFlight(Wrapf(ErrorCodeInvalidArgument, err, "task %d invalid base_ref", i+1))
		}
		plans[i] = resolvedTaskPlan{
			spec:          spec,
			task:          taskText,
			summary:       summarizeDelegationTask(taskText, screen),
			tools:         requestedTools,
			allowedTools:  allowedTools,
			budgetTokens:  budgetTokens,
			budgetCost:    perTaskCostMicros,
			budgetTools:   perTaskToolsCap,
			timeout:       timeout,
			idempKey:      idempKey,
			workspaceMode: workspaceMode,
			repoPath:      repoPath,
			baseRef:       baseRef,
		}
	}

	parentTainted := req.ParentTainted
	parentTaintSource := strings.TrimSpace(req.ParentTaintSource)
	if !parentTainted && s.taintReader != nil && strings.TrimSpace(req.ParentSessionID) != "" {
		mark, ok, err := s.taintReader.SessionTaint(ctx, req.ParentSessionID, "", req.OwnerID)
		if err != nil {
			return DelegateResponse{}, markPreFlight(Wrapf(ErrorCodeUnavailable, err, "check parent session taint"))
		}
		if ok {
			parentTainted = true
			parentTaintSource = string(mark.Source)
		}
	}

	replyCtxJSON := strings.TrimSpace(string(req.ParentReplyCtx))
	spawned := make([]SpawnedDelegation, len(plans))
	spawnErrs := make([]error, len(plans))
	var g errgroup.Group
	g.SetLimit(s.cfg.MaxFanOut)
	for i := range plans {
		idx := i
		plan := plans[i]
		g.Go(func() error {
			spawned[idx], spawnErrs[idx] = s.spawnOne(ctx, req, coordinatorID, replyCtxJSON, parentTainted, parentTaintSource, &plan)
			return nil
		})
	}
	_ = g.Wait()

	allFailedSpawn := true
	for i := range plans {
		if spawnErrs[i] == nil {
			allFailedSpawn = false
			break
		}
	}
	if allFailedSpawn && len(plans) == 1 {
		return DelegateResponse{}, spawnErrs[0]
	}

	if req.Background {
		return buildBackgroundResponse(plans, spawned, spawnErrs, parentTainted), nil
	}

	var maxTimeout time.Duration
	for i := range plans {
		if plans[i].timeout > maxTimeout {
			maxTimeout = plans[i].timeout
		}
	}
	if maxTimeout <= 0 {
		maxTimeout = defaultDelegationTimeout
	}
	waitDeadline := s.now().UTC().Add(maxTimeout)
	if !req.ParentDeadline.IsZero() && req.ParentDeadline.UTC().Before(waitDeadline) {
		waitDeadline = req.ParentDeadline.UTC()
	}

	return s.waitForDelegations(ctx, plans, spawned, spawnErrs, parentTainted, waitDeadline)
}

func (s *Service) spawnOne(
	ctx context.Context,
	req *DelegateRequest,
	coordinatorID, replyCtxJSON string,
	parentTainted bool,
	parentTaintSource string,
	plan *resolvedTaskPlan,
) (SpawnedDelegation, error) {
	return s.backend.Spawn(ctx, &SpawnDelegationRequest{
		IdempotencyKey:           plan.idempKey,
		ParentSessionID:          req.ParentSessionID,
		ParentTurnID:             req.ParentTurnID,
		ParentInvocation:         req.ParentInvocation,
		OwnerID:                  req.OwnerID,
		ParentAgentID:            coordinatorID,
		TargetAgentID:            plan.spec.ID,
		Task:                     plan.task,
		TaskSummary:              plan.summary,
		RequestedTools:           plan.tools,
		AllowedTools:             plan.allowedTools,
		BudgetTokens:             plan.budgetTokens,
		BudgetCostMicros:         plan.budgetCost,
		BudgetTools:              plan.budgetTools,
		Timeout:                  plan.timeout,
		Background:               true,
		SuppressCompletionWakeup: !req.Background,
		ParentOrigin:             req.ParentOrigin,
		ParentReplyContextJSON:   replyCtxJSON,
		ParentWakeupDepth:        req.ParentWakeupDepth,
		ParentTainted:            parentTainted,
		ParentTaintSource:        parentTaintSource,
		PrincipalClass:           req.PrincipalClass,
		ExecutionTarget:          req.ExecutionTarget.Clone(),
		WorkspaceMode:            plan.workspaceMode,
		RepoPath:                 plan.repoPath,
		BaseRef:                  plan.baseRef,
	})
}

func (s *Service) Message(ctx context.Context, req *MessageRequest) (MessageResponse, error) {
	if s == nil || s.backend == nil || s.store == nil {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodeUnavailable, "staff service is unavailable"))
	}
	if req == nil {
		return MessageResponse{}, markPreFlight(errNilArgument("request"))
	}
	if req.PrincipalClass != principal.ClassOwner {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "only owner principals may steer delegations"))
	}
	if req.ParentOrigin == turn.OriginChild || req.ParentOrigin == turn.OriginWorkflow {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "nested delegation steering from %s origin is not permitted", req.ParentOrigin))
	}
	childID := strings.TrimSpace(req.ChildID)
	if childID == "" || len(childID) > maxChildIDBytes {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "child_id is required"))
	}
	msgText := strings.TrimSpace(req.Message)
	if msgText == "" || utf8.RuneCountInString(msgText) > maxTaskRunes {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "message must be between 1 and %d runes", maxTaskRunes))
	}
	if req.AdditionalTokens < 0 || req.AdditionalTokens > maxAdditionalTokens {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodeInvalidArgument, "additional_tokens must be between 0 and %d", maxAdditionalTokens))
	}
	var snap secret.Screen
	if s.secrets != nil {
		var err error
		snap, err = s.secrets.Snapshot(ctx)
		if err != nil {
			return MessageResponse{}, markPreFlight(Wrapf(ErrorCodePermissionDenied, err, "secret screening failed closed"))
		}
	}
	if _, matched := secret.MatchSensitive(msgText, snap); matched {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "message contains sensitive secret material and was blocked"))
	}
	target, found, err := s.backend.Get(ctx, childID)
	if err != nil {
		return MessageResponse{}, markPreFlight(err)
	}
	if !found {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodeNotFound, "delegation %q was not found", childID))
	}
	parentSessionID := strings.TrimSpace(req.ParentSessionID)
	if req.RequireParentSession && parentSessionID == "" {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "agent session is required"))
	}
	if parentSessionID != "" && target.ParentSessionID != parentSessionID {
		return MessageResponse{}, markPreFlight(Errorf(ErrorCodePermissionDenied, "delegation %q does not belong to the active session", childID))
	}
	effectiveParentSession := parentSessionID
	if effectiveParentSession == "" {
		effectiveParentSession = target.ParentSessionID
	}

	parentTainted := req.ParentTainted
	parentTaintSource := strings.TrimSpace(req.ParentTaintSource)
	if !parentTainted && s.taintReader != nil && effectiveParentSession != "" {
		mark, ok, tErr := s.taintReader.SessionTaint(ctx, effectiveParentSession, "", req.OwnerID)
		if tErr != nil {
			return MessageResponse{}, markPreFlight(Wrapf(ErrorCodeUnavailable, tErr, "check parent session taint"))
		}
		if ok {
			parentTainted = true
			parentTaintSource = string(mark.Source)
		}
	}

	reqTimeout := req.Timeout
	now := s.now().UTC()
	if !req.ParentDeadline.IsZero() {
		remaining := req.ParentDeadline.UTC().Sub(now)
		if remaining <= 0 {
			return MessageResponse{}, markPreFlight(Errorf(ErrorCodeBudgetExceeded, "parent turn deadline already expired"))
		}
		if reqTimeout > 0 && reqTimeout > remaining {
			reqTimeout = remaining
		}
	}

	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey == "" {
		idemKey = fmt.Sprintf("staff-msg:%s:%d", childID, now.UnixNano())
	}

	outcome, err := s.backend.Message(ctx, &MessageDelegationRequest{
		ChildID:           childID,
		ParentSessionID:   effectiveParentSession,
		IdempotencyKey:    idemKey,
		Message:           msgText,
		Interrupt:         req.Interrupt,
		Background:        req.Background,
		Timeout:           reqTimeout,
		AdditionalTokens:  req.AdditionalTokens,
		ParentTainted:     parentTainted,
		ParentTaintSource: parentTaintSource,
	})
	if err != nil {
		return MessageResponse{}, err
	}

	if req.Background {
		return MessageResponse{
			ChildID:        outcome.ChildID,
			ChildSessionID: outcome.SessionID,
			Generation:     outcome.Generation,
			State:          outcome.State,
			DeliveredMode:  outcome.DeliveredMode,
			Tainted:        parentTainted || target.Tainted,
		}, nil
	}

	waitTimeout := reqTimeout
	if waitTimeout <= 0 {
		waitTimeout = defaultDelegationTimeout
	}
	waitDeadline := s.now().UTC().Add(waitTimeout)
	if !req.ParentDeadline.IsZero() && req.ParentDeadline.UTC().Before(waitDeadline) {
		waitDeadline = req.ParentDeadline.UTC()
	}
	return s.waitForMessageSettlement(ctx, &outcome, parentTainted, waitDeadline)
}

func (s *Service) waitForMessageSettlement(
	ctx context.Context,
	outcome *MessageDelegationOutcome,
	parentTainted bool,
	waitDeadline time.Time,
) (MessageResponse, error) {
	if outcome == nil {
		return MessageResponse{}, errNilArgument("outcome")
	}
	if waiter, ok := s.backend.(MessageWaiter); ok {
		rec, timedOut, err := waiter.WaitMessage(ctx, outcome, waitDeadline)
		if err != nil {
			return MessageResponse{}, err
		}
		gen := max(rec.Generation, max(outcome.Generation, 1))
		return MessageResponse{
			ChildID:        rec.ChildID,
			ChildSessionID: rec.ChildSessionID,
			Generation:     gen,
			State:          rec.State,
			DeliveredMode:  outcome.DeliveredMode,
			Status:         rec.Status,
			Output:         rec.Output,
			TokensUsed:     rec.TokensUsed,
			CostMicros:     rec.CostMicros,
			TimedOut:       timedOut,
			Tainted:        parentTainted || rec.Tainted,
		}, nil
	}

	notify := make(chan struct{}, 1)
	unsub := s.backend.SubscribeSettlement(func(id string) {
		if id != outcome.ChildID {
			return
		}
		select {
		case notify <- struct{}{}:
		default:
		}
	})
	defer unsub()

	waitDur := waitDeadline.Sub(s.now().UTC())
	if waitDur < 0 {
		waitDur = 0
	}
	timer := time.NewTimer(waitDur)
	defer timer.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	minGen := max(outcome.Generation, 1)
	for {
		rec, found, err := s.backend.Get(ctx, outcome.ChildID)
		if err != nil {
			return MessageResponse{}, err
		}
		if !found {
			return MessageResponse{}, Errorf(ErrorCodeNotFound, "delegation %q was not found", outcome.ChildID)
		}
		gen := max(rec.Generation, 1)
		if gen >= minGen && isTerminalChildState(rec.State) {
			return MessageResponse{
				ChildID:        rec.ChildID,
				ChildSessionID: rec.ChildSessionID,
				Generation:     gen,
				State:          rec.State,
				DeliveredMode:  outcome.DeliveredMode,
				Status:         rec.Status,
				Output:         rec.Output,
				TokensUsed:     rec.TokensUsed,
				CostMicros:     rec.CostMicros,
				Tainted:        parentTainted || rec.Tainted,
			}, nil
		}
		select {
		case <-notify:
		case <-ticker.C:
		case <-timer.C:
			return MessageResponse{
				ChildID:        outcome.ChildID,
				ChildSessionID: outcome.SessionID,
				Generation:     max(rec.Generation, minGen),
				State:          rec.State,
				DeliveredMode:  outcome.DeliveredMode,
				TokensUsed:     rec.TokensUsed,
				CostMicros:     rec.CostMicros,
				TimedOut:       true,
				Tainted:        parentTainted || rec.Tainted,
			}, nil
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				finalRec, _, _ := s.backend.Get(context.WithoutCancel(ctx), outcome.ChildID)
				return MessageResponse{
					ChildID:        outcome.ChildID,
					ChildSessionID: outcome.SessionID,
					Generation:     max(finalRec.Generation, minGen),
					State:          finalRec.State,
					DeliveredMode:  outcome.DeliveredMode,
					TokensUsed:     finalRec.TokensUsed,
					CostMicros:     finalRec.CostMicros,
					TimedOut:       true,
					Tainted:        parentTainted || finalRec.Tainted,
				}, nil
			}
			return MessageResponse{}, ctx.Err()
		}
	}
}

func (s *Service) waitForDelegations(
	ctx context.Context,
	plans []resolvedTaskPlan,
	spawned []SpawnedDelegation,
	spawnErrs []error,
	parentTainted bool,
	waitDeadline time.Time,
) (DelegateResponse, error) {
	childIDs := make([]string, 0, len(spawned))
	tracked := make(map[string]struct{}, len(spawned))
	for i := range spawned {
		if spawnErrs[i] == nil && spawned[i].ChildID != "" {
			childIDs = append(childIDs, spawned[i].ChildID)
			tracked[spawned[i].ChildID] = struct{}{}
		}
	}
	if len(childIDs) == 0 {
		return s.buildCollectedResponse(plans, spawned, spawnErrs, nil, nil, parentTainted, false), nil
	}

	untrackWaiters := s.bus.TrackWaiters(childIDs)
	defer untrackWaiters()

	notify := make(chan struct{}, 1)
	signalNotify := func(childID string) {
		if _, ok := tracked[childID]; !ok {
			return
		}
		select {
		case notify <- struct{}{}:
		default:
		}
	}
	unsubSettle := s.backend.SubscribeSettlement(signalNotify)
	defer unsubSettle()
	unsubClarify := s.bus.Subscribe(signalNotify)
	defer unsubClarify()

	waitDur := waitDeadline.Sub(s.now().UTC())
	if waitDur < 0 {
		waitDur = 0
	}
	timer := time.NewTimer(waitDur)
	defer timer.Stop()

	for {
		records, allTerminal, err := s.loadDelegationRecords(ctx, childIDs)
		if err != nil {
			return DelegateResponse{}, err
		}
		pendingClarifications, err := s.store.ListPendingByChildIDs(ctx, childIDs)
		if err != nil {
			return DelegateResponse{}, err
		}
		if len(pendingClarifications) > 0 {
			now := s.now().UTC()
			for i := range pendingClarifications {
				_ = s.store.MarkWakeupDeliveredIfPending(ctx, pendingClarifications[i].TokenID, now)
			}
			return s.buildCollectedResponse(plans, spawned, spawnErrs, records, pendingClarifications, parentTainted, false), nil
		}
		if allTerminal {
			return s.buildCollectedResponse(plans, spawned, spawnErrs, records, nil, parentTainted, false), nil
		}

		select {
		case <-notify:
		case <-timer.C:
			finalRecords, _, _ := s.loadDelegationRecords(ctx, childIDs)
			return s.buildCollectedResponse(plans, spawned, spawnErrs, finalRecords, nil, parentTainted, true), nil
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				finalRecords, _, _ := s.loadDelegationRecords(context.WithoutCancel(ctx), childIDs)
				return s.buildCollectedResponse(plans, spawned, spawnErrs, finalRecords, nil, parentTainted, true), nil
			}
			return DelegateResponse{}, ctx.Err()
		}
	}
}

func (s *Service) loadDelegationRecords(ctx context.Context, childIDs []string) (records map[string]DelegationRecord, allTerminal bool, err error) {
	records = make(map[string]DelegationRecord, len(childIDs))
	allTerminal = true
	for _, id := range childIDs {
		rec, found, getErr := s.backend.Get(ctx, id)
		if getErr != nil {
			return nil, false, getErr
		}
		if !found {
			allTerminal = false
			continue
		}
		records[id] = rec
		if !isTerminalChildState(rec.State) {
			allTerminal = false
		}
	}
	return records, allTerminal, nil
}

func buildBackgroundResponse(plans []resolvedTaskPlan, spawned []SpawnedDelegation, spawnErrs []error, parentTainted bool) DelegateResponse {
	resp := DelegateResponse{
		Delegations:           make([]DelegationOutcome, 0, len(plans)),
		PendingClarifications: []PendingClarificationView{},
		Tainted:               parentTainted,
		Missing:               []MissingDelegation{},
		Attribution:           make([]AttributionEntry, 0, len(plans)),
	}
	for i := range plans {
		plan := plans[i]
		if spawnErrs[i] != nil {
			resp.FailedCount++
			resp.Missing = append(resp.Missing, MissingDelegation{
				SpecialistID:   plan.spec.ID,
				SpecialistName: plan.spec.Name,
				Reason:         "spawn_failed",
				Detail:         spawnErrs[i].Error(),
			})
			continue
		}
		sp := spawned[i]
		resp.Delegations = append(resp.Delegations, DelegationOutcome{
			ChildID:        sp.ChildID,
			ChildSessionID: sp.ChildSessionID,
			SpecialistID:   plan.spec.ID,
			SpecialistName: plan.spec.Name,
			TaskSummary:    plan.summary,
			State:          sp.State,
			Background:     true,
			BudgetTokens:   plan.budgetTokens,
			Tainted:        parentTainted,
			WorkspaceRoot:  sp.WorkspaceRoot,
			WorktreeBranch: sp.WorktreeBranch,
		})
		resp.Attribution = append(resp.Attribution, AttributionEntry{
			ChildID:        sp.ChildID,
			SpecialistID:   plan.spec.ID,
			SpecialistName: plan.spec.Name,
			State:          sp.State,
		})
	}
	resp.Guidance = "Background persona delegations are running. Continue conversing with the owner, steer an active run with aura_staff_message, inspect progress with aura_staff_list, or stop a delegation with aura_staff_cancel."
	return resp
}

func (s *Service) buildCollectedResponse(
	plans []resolvedTaskPlan,
	spawned []SpawnedDelegation,
	spawnErrs []error,
	records map[string]DelegationRecord,
	pendingClarifications []ClarificationRecord,
	parentTainted bool,
	waitTimedOut bool,
) DelegateResponse {
	resp := DelegateResponse{
		Delegations:           make([]DelegationOutcome, 0, len(plans)),
		PendingClarifications: make([]PendingClarificationView, 0, len(pendingClarifications)),
		AwaitingClarification: len(pendingClarifications) > 0,
		Tainted:               parentTainted || len(pendingClarifications) > 0,
		Missing:               []MissingDelegation{},
		Attribution:           make([]AttributionEntry, 0, len(plans)),
	}
	for i := range plans {
		plan := plans[i]
		if spawnErrs[i] != nil {
			resp.FailedCount++
			resp.Missing = append(resp.Missing, MissingDelegation{
				SpecialistID:   plan.spec.ID,
				SpecialistName: plan.spec.Name,
				Reason:         "spawn_failed",
				Detail:         spawnErrs[i].Error(),
			})
			continue
		}
		sp := spawned[i]
		rec, ok := records[sp.ChildID]
		if !ok {
			rec = DelegationRecord{
				ChildID:        sp.ChildID,
				ChildSessionID: sp.ChildSessionID,
				AgentID:        plan.spec.ID,
				TaskSummary:    plan.summary,
				State:          sp.State,
			}
		}
		if rec.Tainted {
			resp.Tainted = true
		}
		outcome := DelegationOutcome{
			ChildID:        rec.ChildID,
			ChildSessionID: rec.ChildSessionID,
			SpecialistID:   plan.spec.ID,
			SpecialistName: plan.spec.Name,
			TaskSummary:    plan.summary,
			State:          rec.State,
			Status:         rec.Status,
			Output:         rec.Output,
			Background:     rec.Background,
			BudgetTokens:   plan.budgetTokens,
			TokensUsed:     rec.TokensUsed,
			CostMicros:     rec.CostMicros,
			Tainted:        rec.Tainted,
			ErrorCode:      rec.ErrorCode,
			ErrorMessage:   rec.ErrorMessage,
			FailedTool:     rec.FailedTool,
			WorkspaceRoot:  rec.WorkspaceRoot,
			WorktreeBranch: rec.WorktreeBranch,
			ChangedFiles:   slices.Clone(rec.ChangedFiles),
			CommitsAhead:   rec.CommitsAhead,
			Dirty:          rec.Dirty,
			DiffStat:       rec.DiffStat,
		}
		resp.Delegations = append(resp.Delegations, outcome)
		resp.Attribution = append(resp.Attribution, AttributionEntry{
			ChildID:        rec.ChildID,
			SpecialistID:   plan.spec.ID,
			SpecialistName: plan.spec.Name,
			State:          rec.State,
			TokensUsed:     rec.TokensUsed,
			CostMicros:     rec.CostMicros,
		})
		switch rec.State {
		case "succeeded":
			resp.CompletedCount++
		case "deadline_exceeded":
			resp.TimedOutCount++
			detail := rec.ErrorMessage
			if rec.ErrorCode != "" && detail != "" {
				detail = rec.ErrorCode + ": " + detail
			} else if rec.ErrorCode != "" {
				detail = rec.ErrorCode
			}
			resp.Missing = append(resp.Missing, MissingDelegation{
				ChildID:        rec.ChildID,
				SpecialistID:   plan.spec.ID,
				SpecialistName: plan.spec.Name,
				Reason:         "timed_out",
				Detail:         detail,
			})
		case "failed", "cancelled", "interrupted":
			resp.FailedCount++
			detail := rec.ErrorMessage
			if rec.ErrorCode != "" && detail != "" {
				detail = rec.ErrorCode + ": " + detail
			} else if rec.ErrorCode != "" {
				detail = rec.ErrorCode
			}
			resp.Missing = append(resp.Missing, MissingDelegation{
				ChildID:        rec.ChildID,
				SpecialistID:   plan.spec.ID,
				SpecialistName: plan.spec.Name,
				Reason:         rec.State,
				Detail:         detail,
			})
		default:
			if waitTimedOut {
				resp.TimedOutCount++
				resp.Missing = append(resp.Missing, MissingDelegation{
					ChildID:        rec.ChildID,
					SpecialistID:   plan.spec.ID,
					SpecialistName: plan.spec.Name,
					Reason:         "timed_out",
					Detail:         "delegation still running after synchronous wait timeout",
				})
			}
		}
	}

	for i := range pendingClarifications {
		c := &pendingClarifications[i]
		name := c.SpecialistAgentID
		if info, ok := s.catalog.Lookup(c.SpecialistAgentID); ok && strings.TrimSpace(info.Name) != "" {
			name = info.Name
		}
		resp.PendingClarifications = append(resp.PendingClarifications, PendingClarificationView{
			TokenID:        c.TokenID,
			ChildID:        c.ChildID,
			SpecialistID:   c.SpecialistAgentID,
			SpecialistName: name,
			Question:       turn.NeutralizeUntrustedMarkers(c.Question),
			ContextSummary: turn.NeutralizeUntrustedMarkers(c.ContextSummary),
			ExpiresAt:      c.ExpiresAt.UTC().Format(time.RFC3339Nano),
		})
	}

	resp.Guidance = buildSynthesisGuidance(&resp)
	return resp
}

func buildSynthesisGuidance(resp *DelegateResponse) string {
	if resp.AwaitingClarification {
		return "One or more specialists paused with a clarification question in pending_clarifications. Answer directly with aura_staff_answer(token_id, answer) if you know the answer, or ask the owner via ask_question first, then check remaining delegations with aura_staff_list."
	}
	var parts []string
	parts = append(parts, "Synthesize the specialist outputs in one coherent voice with clear attribution.")
	if resp.CompletedCount >= 2 {
		parts = append(parts, "If specialists disagree or present conflicting conclusions, surface each position explicitly rather than silently choosing one.")
	}
	if len(resp.Missing) > 0 {
		parts = append(parts, "Explicitly report the missing or failed specialist pieces listed in missing[].")
	}
	return strings.Join(parts, " ")
}

func (s *Service) Snapshot(ctx context.Context, filter *ListFilter) (StaffSnapshot, error) {
	if s == nil || s.backend == nil || s.store == nil {
		return StaffSnapshot{}, Errorf(ErrorCodeUnavailable, "staff service is unavailable")
	}
	var f ListFilter
	if filter != nil {
		f = *filter
	}
	if f.Limit <= 0 || f.Limit > maxListedDelegations {
		f.Limit = maxListedDelegations
	}
	records, err := s.backend.List(ctx, &DelegationFilter{
		ParentSessionID: strings.TrimSpace(f.ParentSessionID),
		State:           strings.TrimSpace(f.State),
		Limit:           f.Limit,
	})
	if err != nil {
		return StaffSnapshot{}, err
	}
	pending, err := s.store.ListPendingByParent(ctx, strings.TrimSpace(f.ParentSessionID), f.Limit)
	if err != nil {
		return StaffSnapshot{}, err
	}
	pendingByChild := make(map[string]string, len(pending))
	for i := range pending {
		pendingByChild[pending[i].ChildID] = pending[i].TokenID
	}
	rows := make([]StaffSnapshotItem, 0, len(records))
	for i := range records {
		rec := &records[i]
		name := rec.AgentID
		if s.catalog != nil {
			if info, ok := s.catalog.Lookup(rec.AgentID); ok && strings.TrimSpace(info.Name) != "" {
				name = info.Name
			}
		}
		rows = append(rows, StaffSnapshotItem{
			ChildID:              rec.ChildID,
			ChildSessionID:       rec.ChildSessionID,
			SpecialistID:         rec.AgentID,
			SpecialistName:       name,
			TaskSummary:          rec.TaskSummary,
			State:                rec.State,
			Background:           rec.Background,
			BudgetTokens:         rec.BudgetTokens,
			TokensUsed:           rec.TokensUsed,
			CostMicros:           rec.CostMicros,
			Tainted:              rec.Tainted,
			PendingClarification: pendingByChild[rec.ChildID],
			ErrorCode:            rec.ErrorCode,
			ErrorMessage:         rec.ErrorMessage,
			FailedTool:           rec.FailedTool,
			WorkspaceRoot:        rec.WorkspaceRoot,
			WorktreeBranch:       rec.WorktreeBranch,
			ChangedFiles:         slices.Clone(rec.ChangedFiles),
			CommitsAhead:         rec.CommitsAhead,
			Dirty:                rec.Dirty,
			DiffStat:             rec.DiffStat,
		})
	}
	return StaffSnapshot{
		SchemaVersion: SnapshotSchemaVersion,
		Rows:          rows,
	}, nil
}

func (s *Service) PrepareCancel(ctx context.Context, req *CancelRequest) ([]CancelTarget, error) {
	if s == nil || s.backend == nil || s.store == nil {
		return nil, Errorf(ErrorCodeUnavailable, "staff service is unavailable")
	}
	if req == nil {
		return nil, errNilArgument("request")
	}
	now := s.now().UTC()
	if req.All {
		targets, err := s.backend.PrepareCancelAll(ctx, strings.TrimSpace(req.ParentSessionID), strings.TrimSpace(req.ParentTurnID), now)
		if err != nil {
			return nil, err
		}
		for i := range targets {
			if err := s.store.CancelByChild(ctx, targets[i].ChildID, now); err != nil {
				return nil, err
			}
		}
		return targets, nil
	}
	childID := strings.TrimSpace(req.ChildID)
	if childID == "" {
		return nil, Errorf(ErrorCodeInvalidArgument, "child_id is required when all is false")
	}
	target, err := s.backend.PrepareCancelOne(ctx, strings.TrimSpace(req.ParentSessionID), childID, now)
	if err != nil {
		return nil, err
	}
	if err := s.store.CancelByChild(ctx, target.ChildID, now); err != nil {
		return nil, err
	}
	return []CancelTarget{target}, nil
}

func (s *Service) FinalizeCancel(ctx context.Context, targets []CancelTarget) error {
	if s == nil || s.backend == nil {
		return Errorf(ErrorCodeUnavailable, "staff service is unavailable")
	}
	var firstErr error
	for i := range targets {
		if strings.TrimSpace(targets[i].DurableKey) == "" {
			continue
		}
		if err := s.backend.CancelDurable(ctx, targets[i].DurableKey); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *Service) resolveTaskBudgetTokens(explicit, personaDefault, perTaskTokenCap int64) int64 {
	budget := explicit
	if budget <= 0 {
		switch {
		case personaDefault > 0:
			budget = personaDefault
		case s.cfg != nil && s.cfg.DefaultBudgetTokens > 0:
			budget = s.cfg.DefaultBudgetTokens
		default:
			budget = defaultStaffBudgetTokens
		}
	}
	floor := int64(defaultMinBudgetTokensFloor)
	if s.cfg != nil && s.cfg.MinBudgetTokensFloor > 0 {
		floor = s.cfg.MinBudgetTokensFloor
	}
	if budget < floor {
		budget = floor
	}
	if perTaskTokenCap > 0 && budget > perTaskTokenCap {
		budget = perTaskTokenCap
	}
	return budget
}

func isTerminalChildState(state string) bool {
	switch state {
	case "succeeded", "failed", "cancelled", "deadline_exceeded", "interrupted":
		return true
	default:
		return false
	}
}

func summarizeDelegationTask(task string, screen secret.Screen) string {
	collapsed := strings.Join(strings.Fields(strings.TrimSpace(task)), " ")
	if collapsed == "" {
		return ""
	}
	if _, matched := secret.MatchSensitive(collapsed, screen); matched {
		return "[redacted task summary]"
	}
	runes := []rune(collapsed)
	if len(runes) > maxTaskSummaryRunes {
		return string(runes[:maxTaskSummaryRunes-3]) + "..."
	}
	return collapsed
}
