package plan

import (
	"context"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type Operations struct {
	service *Service
}

func NewOperations(service *Service) *Operations {
	return &Operations{service: service}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationPlanStart, Handle: o.start},
		{ID: operationPlanShow, Handle: o.showPlan},
		{ID: operationPlanApprove, Handle: o.approve},
		{ID: operationPlanReject, Handle: o.reject},
		{ID: operationPlanExecute, Handle: o.execute},
		{ID: operationPlanCancel, Handle: o.cancel},
		{ID: operationTodoShow, Handle: o.showTodo},
		{ID: operationTodoClear, Handle: o.clearTodo},
	}
}

func resolveSessionID(paramSession string, call *operation.Call) (string, error) {
	if s := strings.TrimSpace(paramSession); s != "" {
		return s, nil
	}
	if call != nil && strings.TrimSpace(call.Caller.SessionID) != "" {
		return strings.TrimSpace(call.Caller.SessionID), nil
	}
	return "", errPlan(ErrorCodeInvalidArgument, "session id is required (pass --session or run from a chat session)")
}

func callerActor(call *operation.Call) string {
	if call != nil && strings.TrimSpace(call.Caller.PrincipalID) != "" {
		return strings.TrimSpace(call.Caller.PrincipalID)
	}
	return principal.OwnerID
}

func planResult(sessionID string, p *Plan) (operation.Result, error) {
	if p == nil {
		return operation.JSONResult(map[string]any{
			"plan_id":    "",
			"session_id": sessionID,
			"state":      "none",
			"revision":   0,
			"digest":     "",
			"goal":       "",
			"steps":      0,
			"rendered":   RenderPlan(nil),
		})
	}
	return operation.JSONResult(map[string]any{
		"plan_id":    p.ID,
		"session_id": p.SessionID,
		"state":      string(p.State),
		"revision":   p.Revision,
		"digest":     p.Digest,
		"goal":       p.Goal,
		"steps":      len(p.Steps),
		"rendered":   RenderPlan(p),
	})
}

func todoResult(sessionID string, st SessionState) (operation.Result, error) {
	return operation.JSONResult(map[string]any{
		"session_id": sessionID,
		"focus":      st.Focus,
		"count":      len(st.Todos),
		"rendered":   RenderTodos(st.Todos, st.Focus),
	})
}

func opErr(err error) error {
	if err == nil {
		return nil
	}
	if code, ok := fault.CodeOf[ErrorCode](err); ok {
		switch code {
		case ErrorCodeInvalidArgument, ErrorCodePlanTooLarge, ErrorCodePlanInvalidState, ErrorCodePlanNotFound, ErrorCodePlanStepBlocked, ErrorCodeApprovalRequired, ErrorCodePolicyDenied, ErrorCodeCapabilityUnavailable:
			return operation.NotPerformed(code, operation.RenderedOnce[ErrorCode](err))
		case ErrorCodeStorageFailed:
		}
	}
	return operation.ModuleFailure[ErrorCode](mapServiceError(err))
}

func (o *Operations) start(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if call == nil || o == nil || o.service == nil {
		return operation.Result{}, opErr(errPlan(ErrorCodeStorageFailed, "plan service unavailable"))
	}
	var in struct {
		Goal    string `json:"goal"`
		Session string `json:"session"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	sessionID, err := resolveSessionID(in.Session, call)
	if err != nil {
		return operation.Result{}, opErr(err)
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		p, startErr := o.service.Start(ctx, sessionID, callerActor(call), in.Goal)
		if startErr != nil {
			return operation.Result{}, startErr
		}
		return planResult(sessionID, p)
	})
	if err != nil {
		return operation.Result{}, opErr(err)
	}
	return committed, nil
}

func (o *Operations) showPlan(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if call == nil || o == nil || o.service == nil {
		return operation.Result{}, opErr(errPlan(ErrorCodeStorageFailed, "plan service unavailable"))
	}
	var in struct {
		Session string `json:"session"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	sessionID, err := resolveSessionID(in.Session, call)
	if err != nil {
		return operation.Result{}, opErr(err)
	}
	st, err := o.service.LoadState(ctx, sessionID)
	if err != nil {
		return operation.Result{}, opErr(err)
	}
	return planResult(sessionID, st.Plan)
}

func (o *Operations) approve(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if call == nil || o == nil || o.service == nil {
		return operation.Result{}, opErr(errPlan(ErrorCodeStorageFailed, "plan service unavailable"))
	}
	var in struct {
		Digest  string `json:"digest"`
		Session string `json:"session"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	sessionID, err := resolveSessionID(in.Session, call)
	if err != nil {
		return operation.Result{}, opErr(err)
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		p, approveErr := o.service.Approve(ctx, sessionID, callerActor(call), in.Digest)
		if approveErr != nil {
			return operation.Result{}, approveErr
		}
		return planResult(sessionID, p)
	})
	if err != nil {
		return operation.Result{}, opErr(err)
	}
	return committed, nil
}

func (o *Operations) reject(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if call == nil || o == nil || o.service == nil {
		return operation.Result{}, opErr(errPlan(ErrorCodeStorageFailed, "plan service unavailable"))
	}
	var in struct {
		Reason  string `json:"reason"`
		Session string `json:"session"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	sessionID, err := resolveSessionID(in.Session, call)
	if err != nil {
		return operation.Result{}, opErr(err)
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		p, rejErr := o.service.Reject(ctx, sessionID, callerActor(call), in.Reason)
		if rejErr != nil {
			return operation.Result{}, rejErr
		}
		return planResult(sessionID, p)
	})
	if err != nil {
		return operation.Result{}, opErr(err)
	}
	return committed, nil
}

func (o *Operations) execute(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if call == nil || o == nil || o.service == nil {
		return operation.Result{}, opErr(errPlan(ErrorCodeStorageFailed, "plan service unavailable"))
	}
	var in struct {
		Session string `json:"session"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	sessionID, err := resolveSessionID(in.Session, call)
	if err != nil {
		return operation.Result{}, opErr(err)
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		p, execErr := o.service.Execute(ctx, sessionID, callerActor(call))
		if execErr != nil {
			return operation.Result{}, execErr
		}
		return planResult(sessionID, p)
	})
	if err != nil {
		return operation.Result{}, opErr(err)
	}
	return committed, nil
}

func (o *Operations) cancel(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if call == nil || o == nil || o.service == nil {
		return operation.Result{}, opErr(errPlan(ErrorCodeStorageFailed, "plan service unavailable"))
	}
	var in struct {
		Reason  string `json:"reason"`
		Session string `json:"session"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	sessionID, err := resolveSessionID(in.Session, call)
	if err != nil {
		return operation.Result{}, opErr(err)
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		p, cancelErr := o.service.Cancel(ctx, sessionID, callerActor(call), in.Reason)
		if cancelErr != nil {
			return operation.Result{}, cancelErr
		}
		return planResult(sessionID, p)
	})
	if err != nil {
		return operation.Result{}, opErr(err)
	}
	return committed, nil
}

func (o *Operations) showTodo(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if call == nil || o == nil || o.service == nil {
		return operation.Result{}, opErr(errPlan(ErrorCodeStorageFailed, "plan service unavailable"))
	}
	var in struct {
		Session string `json:"session"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	sessionID, err := resolveSessionID(in.Session, call)
	if err != nil {
		return operation.Result{}, opErr(err)
	}
	st, err := o.service.LoadState(ctx, sessionID)
	if err != nil {
		return operation.Result{}, opErr(err)
	}
	return todoResult(sessionID, st)
}

func (o *Operations) clearTodo(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if call == nil || o == nil || o.service == nil {
		return operation.Result{}, opErr(errPlan(ErrorCodeStorageFailed, "plan service unavailable"))
	}
	var in struct {
		Session string `json:"session"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	sessionID, err := resolveSessionID(in.Session, call)
	if err != nil {
		return operation.Result{}, opErr(err)
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		st, clearErr := o.service.ClearTodos(ctx, sessionID, callerActor(call))
		if clearErr != nil {
			return operation.Result{}, clearErr
		}
		return todoResult(sessionID, st)
	})
	if err != nil {
		return operation.Result{}, opErr(err)
	}
	return committed, nil
}
