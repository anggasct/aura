package diagnostics

import (
	"context"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
)

type OperationDeps struct {
	Store         *Store
	SentryEnabled func() bool
}

type Operations struct {
	store         *Store
	sentryEnabled func() bool
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Store == nil {
		return nil, newError(ErrorCodeInvalidArgument, "diagnostics operations require a store")
	}
	sentryEnabled := deps.SentryEnabled
	if sentryEnabled == nil {
		sentryEnabled = func() bool { return false }
	}
	return &Operations{
		store:         deps.Store,
		sentryEnabled: sentryEnabled,
	}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: OperationErrors, Handle: o.listErrors},
		{ID: OperationResolve, Handle: o.resolveError},
		{ID: OperationPrune, Handle: o.pruneErrors},
	}
}

func mapOperationError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case fault.HasCode(err, ErrorCodeInvalidArgument):
		return operation.NewError(operation.ErrorCodeInputInvalid, err.Error())
	default:
		return operation.ModuleFailure[ErrorCode](err)
	}
}

func (o *Operations) listErrors(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "diagnostics store is unavailable")
	}
	var in struct {
		Status   string `json:"status"`
		Platform string `json:"platform"`
		Severity string `json:"severity"`
		Limit    int    `json:"limit"`
	}
	if call != nil {
		if err := call.Decode(&in); err != nil {
			return operation.Result{}, err
		}
	}
	status := strings.TrimSpace(in.Status)
	if status == "" {
		status = StatusOpen
	}
	page, err := o.store.List(ctx, ListFilter{
		Status:   status,
		Platform: in.Platform,
		Severity: in.Severity,
		Limit:    in.Limit,
	})
	if err != nil {
		return operation.Result{}, mapOperationError(err)
	}
	summary, err := o.store.Summary(ctx, o.sentryEnabled())
	if err != nil {
		return operation.Result{}, mapOperationError(err)
	}
	return operation.JSONResult(map[string]any{
		"summary":     summary,
		"groups":      page.Groups,
		"next_cursor": page.NextCursor,
	})
}

func (o *Operations) resolveError(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "diagnostics store is unavailable")
	}
	if call == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeInvalidArgument, "call must not be nil")
	}
	var in struct {
		GroupID string `json:"group_id"`
		Status  string `json:"status"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	targetStatus := strings.TrimSpace(in.Status)
	if targetStatus == "" {
		targetStatus = StatusResolved
	}
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		group, err := o.store.SetStatus(txCtx, in.GroupID, targetStatus)
		if err != nil {
			return operation.Result{}, mapOperationError(err)
		}
		return operation.JSONResult(map[string]any{
			"group": group,
		})
	})
}

func (o *Operations) pruneErrors(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o == nil || o.store == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeFailed, "diagnostics store is unavailable")
	}
	var in struct {
		OlderThan string `json:"older_than"`
	}
	if call != nil {
		if err := call.Decode(&in); err != nil {
			return operation.Result{}, err
		}
	}
	olderThan, err := ParsePruneDuration(in.OlderThan)
	if err != nil {
		return operation.Result{}, mapOperationError(err)
	}
	res, err := o.store.Prune(ctx, olderThan)
	if err != nil {
		return operation.Result{}, mapOperationError(err)
	}
	return operation.JSONResult(map[string]any{
		"deleted_groups": res.DeletedGroups,
		"deleted_events": res.DeletedEvents,
	})
}
