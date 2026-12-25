package child

import (
	stdcontext "context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type MergeGuard interface {
	CheckAgentMerge(ctx stdcontext.Context, childID string, generation int) error
}

type PrivacyGuard interface {
	IsLocalOnly(agentID string) bool
}

type OperationDeps struct {
	Store               Store
	Harvests            HarvestRecorder
	Sessions            SessionStore
	Registry            CancelRegistry
	Runs                Canceller
	ActivityBus         *ActivityBus
	Checkpoints         *workspace.CheckpointManager
	Tracker             *workspace.Tracker
	Vault               *secret.Vault
	MergeGuard          MergeGuard
	PrivacyGuard        PrivacyGuard
	LatestEventSequence func(ctx stdcontext.Context, sessionID string) (uint64, error)
	Logger              *slog.Logger
	Now                 func() time.Time
}

type Operations struct {
	store               Store
	harvests            HarvestRecorder
	sessions            SessionStore
	registry            CancelRegistry
	runs                Canceller
	activityBus         *ActivityBus
	checkpoints         *workspace.CheckpointManager
	tracker             *workspace.Tracker
	vault               *secret.Vault
	mergeGuard          MergeGuard
	privacyGuard        PrivacyGuard
	latestEventSequence func(ctx stdcontext.Context, sessionID string) (uint64, error)
	logger              *slog.Logger
	now                 func() time.Time
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Store == nil {
		return nil, errNilArgument("store")
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	harvests := deps.Harvests
	if harvests == nil {
		if hr, ok := deps.Store.(HarvestRecorder); ok {
			harvests = hr
		}
	}
	return &Operations{
		store:               deps.Store,
		harvests:            harvests,
		sessions:            deps.Sessions,
		registry:            deps.Registry,
		runs:                deps.Runs,
		activityBus:         deps.ActivityBus,
		checkpoints:         deps.Checkpoints,
		tracker:             deps.Tracker,
		vault:               deps.Vault,
		mergeGuard:          deps.MergeGuard,
		privacyGuard:        deps.PrivacyGuard,
		latestEventSequence: deps.LatestEventSequence,
		logger:              logger,
		now:                 now,
	}, nil
}

func UnavailableOperations() *Operations {
	return &Operations{now: time.Now}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationCancel, Handle: o.cancel},
		{ID: operationList, Handle: o.list},
		{ID: operationShow, Handle: o.show},
		{ID: operationDiff, Handle: o.diff},
		{ID: operationMerge, Handle: o.merge, Preview: o.previewMerge},
		{ID: operationDiscard, Handle: o.discard, Preview: o.previewDiscard},
	}
}

func moduleFailure(err error) error {
	if fault.HasCode(err, ErrorCodeChildForbidden) {
		return fault.New(operation.ErrorCodePolicyDenied, "child access denied")
	}
	return operation.ModuleFailure[ErrorCode](err)
}

func usage(detail string) error {
	return operation.NewError(operation.ErrorCodeInputInvalid, detail)
}

func (o *Operations) ready(call *operation.Call, into any) error {
	if o.store == nil {
		return moduleFailure(Errorf(ErrorCodeChildUnavailable, "child store is not available"))
	}
	return call.Decode(into)
}

type listInput struct {
	State string `json:"state"`
}

type listRow struct {
	ID           string `json:"id"`
	Session      string `json:"session"`
	State        string `json:"state"`
	Durable      string `json:"durable"`
	Deadline     string `json:"deadline"`
	Parent       string `json:"parent"`
	AgentID      string `json:"agent_id,omitempty"`
	TaskSummary  string `json:"task_summary,omitempty"`
	Background   bool   `json:"background"`
	TokensUsed   int64  `json:"tokens_used"`
	CostMicros   int64  `json:"cost_micros"`
	ErrorCode    string `json:"error_code,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
	FailedTool   string `json:"failed_tool,omitempty"`
}

func (o *Operations) canAgentReadPrivate(call *operation.Call) bool {
	if call == nil || call.Caller.Surface != operation.SurfaceAgent {
		return true
	}
	if o == nil || o.privacyGuard == nil {
		return false
	}
	return o.privacyGuard.IsLocalOnly(call.Caller.AgentID)
}

func (o *Operations) list(ctx stdcontext.Context, call *operation.Call) (operation.Result, error) {
	var in listInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	runs, err := o.store.List(ctx, in.State, listedChildCap)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	canReadPrivate := o.canAgentReadPrivate(call)
	rows := make([]listRow, 0, len(runs))
	for i := range runs {
		run := &runs[i]
		summary := run.TaskSummary
		errMsg := run.ErrorMessage
		failedTool := run.FailedTool
		if run.Private && !canReadPrivate {
			summary = ""
			errMsg = ""
			failedTool = ""
		}
		rows = append(rows, listRow{
			ID:           run.ID,
			Session:      run.ChildSessionID,
			State:        run.State,
			Durable:      run.DurableKey,
			Deadline:     run.Deadline.UTC().Format(time.RFC3339),
			Parent:       run.ParentInvocation,
			AgentID:      run.AgentID,
			TaskSummary:  summary,
			Background:   run.Background,
			TokensUsed:   run.TokensUsed,
			CostMicros:   run.CostMicros,
			ErrorCode:    run.ErrorCode,
			ErrorMessage: errMsg,
			FailedTool:   failedTool,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

type childIDInput struct {
	ID string `json:"id"`
}

type shownChild struct {
	ID                string `json:"id"`
	ChildSession      string `json:"child_session"`
	State             string `json:"state"`
	DurableKey        string `json:"durable_key"`
	Deadline          string `json:"deadline"`
	ParentSession     string `json:"parent_session"`
	ParentTurn        string `json:"parent_turn"`
	ParentInvocation  string `json:"parent_invocation"`
	AgentID           string `json:"agent_id,omitempty"`
	TaskSummary       string `json:"task_summary,omitempty"`
	Background        bool   `json:"background"`
	ContextDigest     string `json:"context_digest"`
	Grants            string `json:"grants"`
	Budget            string `json:"budget"`
	TokensUsed        int64  `json:"tokens_used"`
	CostMicros        int64  `json:"cost_micros"`
	ResultStatus      string `json:"result_status"`
	ResultCompletedAt string `json:"result_completed_at,omitempty"`
	ResultProvenance  string `json:"result_provenance,omitempty"`
	ResultModel       string `json:"result_model,omitempty"`
	ResultTrust       string `json:"result_trust,omitempty"`
	ErrorCode         string `json:"error_code,omitempty"`
	ErrorMessage      string `json:"error_message,omitempty"`
	FailedTool        string `json:"failed_tool,omitempty"`
	WorkspaceRoot     string `json:"workspace_root,omitempty"`
	WorktreeBranch    string `json:"worktree_branch,omitempty"`
	HarvestState      string `json:"harvest_state,omitempty"`
	HarvestCommit     string `json:"harvest_commit,omitempty"`
}

func (o *Operations) show(ctx stdcontext.Context, call *operation.Call) (operation.Result, error) {
	var in childIDInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		return operation.Result{}, usage("child id must not be blank")
	}
	run, found, err := o.store.GetRun(ctx, id)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if !found {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodeChildNotFound, "child is not found"))
	}
	if run.Private && !o.canAgentReadPrivate(call) {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodeStaffPrivateResult, "private result is kept on this computer"))
	}
	resultStatus := run.ResultStatus
	if resultStatus == "" {
		resultStatus = run.State
	}
	completedAt := ""
	if !run.CompletedAt.IsZero() {
		completedAt = run.CompletedAt.UTC().Format(time.RFC3339)
	}
	return operation.JSONResult(shownChild{
		ID:                run.ID,
		ChildSession:      run.ChildSessionID,
		State:             run.State,
		DurableKey:        run.DurableKey,
		Deadline:          run.Deadline.UTC().Format(time.RFC3339),
		ParentSession:     run.ParentSessionID,
		ParentTurn:        run.ParentTurnID,
		ParentInvocation:  run.ParentInvocation,
		AgentID:           run.AgentID,
		TaskSummary:       run.TaskSummary,
		Background:        run.Background,
		ContextDigest:     run.ContextDigest,
		Grants:            run.GrantsJSON,
		Budget:            run.BudgetJSON,
		TokensUsed:        run.TokensUsed,
		CostMicros:        run.CostMicros,
		ResultStatus:      resultStatus,
		ResultCompletedAt: completedAt,
		ResultProvenance:  run.ResultProvenance,
		ResultModel:       run.ResultModel,
		ResultTrust:       run.ResultTrust,
		ErrorCode:         run.ErrorCode,
		ErrorMessage:      run.ErrorMessage,
		FailedTool:        run.FailedTool,
		WorkspaceRoot:     run.WorkspaceRoot,
		WorktreeBranch:    run.WorktreeBranch,
		HarvestState:      run.HarvestState,
		HarvestCommit:     run.HarvestCommit,
	})
}

func (o *Operations) cancel(ctx stdcontext.Context, call *operation.Call) (operation.Result, error) {
	var in childIDInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		return operation.Result{}, usage("child id must not be blank")
	}
	if o.registry == nil || o.runs == nil {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodeChildUnavailable, "child canceller is not available"))
	}
	spawn, found, err := o.registry.Get(ctx, id)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if !found {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodeChildNotFound, "child is not found"))
	}
	state, err := o.registry.RunState(ctx, id)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if !isTerminalState(state) && spawn.DurableKey != "" {
		if err := o.runs.CancelRun(ctx, spawn.DurableKey); err != nil && !errors.Is(err, durable.ErrUnknownRun) {
			return operation.Result{}, moduleFailure(err)
		}
	}
	result, err := call.Commit(ctx, func(ctx stdcontext.Context) (operation.Result, error) {
		currentSpawn, found, err := o.registry.Get(ctx, id)
		if err != nil {
			return operation.Result{}, err
		}
		if !found {
			return operation.Result{}, Errorf(ErrorCodeChildNotFound, "child is not found")
		}
		currentState, err := o.registry.RunState(ctx, id)
		if err != nil {
			return operation.Result{}, err
		}
		if isTerminalState(currentState) {
			return operation.JSONResult(map[string]any{"id": id, "state": currentState})
		}
		now := o.now().UTC()
		targetState := StatusCancelled
		if !currentSpawn.Deadline.IsZero() && !now.Before(currentSpawn.Deadline.UTC()) {
			targetState = StatusDeadline
		}
		if err := o.registry.SetChildState(ctx, id, targetState, now); err != nil {
			return operation.Result{}, err
		}
		if o.activityBus != nil {
			o.activityBus.Publish(ActivityEvent{ChildID: id, State: targetState})
		}
		return operation.JSONResult(map[string]any{"id": id, "state": targetState})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	return result, nil
}
