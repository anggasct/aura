package child

import (
	stdcontext "context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/operation"
)

type OperationDeps struct {
	Store    Store
	Registry CancelRegistry
	Runs     Canceller
	Logger   *slog.Logger
	Now      func() time.Time
}

type Operations struct {
	store    Store
	registry CancelRegistry
	runs     Canceller
	logger   *slog.Logger
	now      func() time.Time
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Store == nil {
		return nil, errNilArgument("store")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &Operations{
		store:    deps.Store,
		registry: deps.Registry,
		runs:     deps.Runs,
		logger:   logger,
		now:      now,
	}, nil
}

func UnavailableOperations() *Operations {
	return &Operations{logger: slog.New(slog.DiscardHandler), now: time.Now}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationCancel, Handle: o.cancel},
		{ID: operationList, Handle: o.list},
		{ID: operationShow, Handle: o.show},
	}
}

func moduleFailure(err error) error {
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
	ID       string `json:"id"`
	Session  string `json:"session"`
	State    string `json:"state"`
	Durable  string `json:"durable"`
	Deadline string `json:"deadline"`
	Parent   string `json:"parent"`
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
	rows := make([]listRow, 0, len(runs))
	for i := range runs {
		run := &runs[i]
		rows = append(rows, listRow{
			ID:       run.ID,
			Session:  run.ChildSessionID,
			State:    run.State,
			Durable:  run.DurableKey,
			Deadline: run.Deadline.UTC().Format("2006-01-02T15:04:05Z"),
			Parent:   run.ParentInvocation,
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
	resultStatus := run.ResultStatus
	if resultStatus == "" {
		resultStatus = run.State
	}
	completedAt := ""
	if !run.CompletedAt.IsZero() {
		completedAt = run.CompletedAt.UTC().Format("2006-01-02T15:04:05Z")
	}
	return operation.JSONResult(shownChild{
		ID:                run.ID,
		ChildSession:      run.ChildSessionID,
		State:             run.State,
		DurableKey:        run.DurableKey,
		Deadline:          run.Deadline.UTC().Format("2006-01-02T15:04:05Z"),
		ParentSession:     run.ParentSessionID,
		ParentTurn:        run.ParentTurnID,
		ParentInvocation:  run.ParentInvocation,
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
	var durableKey string
	var didTransition bool
	result, err := call.Commit(ctx, func(ctx stdcontext.Context) (operation.Result, error) {
		spawn, found, err := o.registry.Get(ctx, id)
		if err != nil {
			return operation.Result{}, err
		}
		if !found {
			return operation.Result{}, Errorf(ErrorCodeChildNotFound, "child is not found")
		}
		state, err := o.registry.RunState(ctx, id)
		if err != nil {
			return operation.Result{}, err
		}
		if isTerminalState(state) {
			return operation.JSONResult(map[string]any{"id": id, "state": state})
		}
		now := o.now().UTC()
		targetState := StatusCancelled
		if !spawn.Deadline.IsZero() && !now.Before(spawn.Deadline.UTC()) {
			targetState = StatusDeadline
		}
		if err := o.registry.SetChildState(ctx, id, targetState, now); err != nil {
			return operation.Result{}, err
		}
		durableKey = spawn.DurableKey
		didTransition = true
		return operation.JSONResult(map[string]any{"id": id, "state": targetState})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	if didTransition && durableKey != "" {
		if err := o.runs.CancelRun(ctx, durableKey); err != nil && !errors.Is(err, durable.ErrUnknownRun) {
			o.logger.WarnContext(ctx, "child durable cancel failed", "component", "child", "error", err)
		}
	}
	return result, nil
}
