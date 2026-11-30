package commandcenter

import (
	"context"
	"strings"

	"github.com/anggasct/aura/internal/platform/operation"
)

type Operations struct {
	mgr *Manager
}

func NewOperations(mgr *Manager) *Operations {
	return &Operations{mgr: mgr}
}

func UnavailableOperations() *Operations {
	return &Operations{}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationStatus, Handle: o.status},
		{ID: operationLog, Handle: o.log},
		{ID: operationCancel, Handle: o.cancel},
		{ID: operationSteer, Handle: o.steer},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func usage(detail string) error {
	return operation.NewError(operation.ErrorCodeInputInvalid, detail)
}

func (o *Operations) ready(call *operation.Call, into any) error {
	if o == nil || o.mgr == nil {
		return moduleFailure(Errorf(ErrorCodeUnavailable, "command center is disabled"))
	}
	return call.Decode(into)
}

type statusOpInput struct {
	RunID string `json:"run_id"`
}

type logOpInput struct {
	RunID string `json:"run_id"`
	Since int64  `json:"since"`
	Limit int    `json:"limit"`
}

type cancelOpInput struct {
	RunID string `json:"run_id"`
}

type steerOpInput struct {
	RunID   string `json:"run_id"`
	Message string `json:"message"`
	Target  string `json:"target"`
}

type logRow struct {
	Seq        int64  `json:"seq"`
	SenderRole string `json:"sender_role"`
	SenderName string `json:"sender_name"`
	Body       string `json:"body"`
	Tainted    bool   `json:"tainted"`
}

func (o *Operations) status(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in statusOpInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	runID := strings.TrimSpace(in.RunID)
	if runID == "" {
		runs, err := o.mgr.ListRuns(ctx, "", 20)
		if err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		return operation.JSONResult(map[string]any{"runs": runs})
	}
	snap, err := o.mgr.GetSnapshot(ctx, runID, true)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"run_id":       snap.RunID,
		"title":        snap.Title,
		"focus":        snap.Focus,
		"state":        snap.State,
		"tainted":      snap.Tainted,
		"workers":      snap.Workers,
		"steps":        snap.Steps,
		"verification": snap.Verification,
	})
}

func (o *Operations) log(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in logOpInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	runID := strings.TrimSpace(in.RunID)
	if runID == "" {
		return operation.Result{}, usage("run_id must not be blank")
	}
	msgs, err := o.mgr.ListMessages(ctx, runID, in.Since, in.Limit)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]logRow, 0, len(msgs))
	for i := range msgs {
		msg := &msgs[i]
		rows = append(rows, logRow{
			Seq:        msg.Seq,
			SenderRole: msg.SenderRole,
			SenderName: msg.SenderName,
			Body:       msg.Body,
			Tainted:    msg.Tainted,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) cancel(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in cancelOpInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	runID := strings.TrimSpace(in.RunID)
	if runID == "" {
		return operation.Result{}, usage("run_id must not be blank")
	}
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		state, err := o.mgr.CancelRun(txCtx, runID)
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{"run_id": runID, "state": state})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	return result, nil
}

func (o *Operations) steer(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in steerOpInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	runID := strings.TrimSpace(in.RunID)
	if runID == "" {
		return operation.Result{}, usage("run_id must not be blank")
	}
	message := strings.TrimSpace(in.Message)
	if message == "" {
		return operation.Result{}, usage("message must not be blank")
	}
	target := strings.TrimSpace(in.Target)
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		seq, err := o.mgr.SteerRun(txCtx, runID, message, target)
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{"run_id": runID, "seq": seq})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	return result, nil
}
