package toolbroker

import (
	"context"
	"encoding/json"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/toolcall"
)

func (b *Broker) withCallDeadline(ctx context.Context, deadline time.Time) (context.Context, context.CancelFunc) {
	if deadline.IsZero() {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, deadline.Sub(b.now()))
}

func (b *Broker) evaluatePolicy(ctx context.Context, slot *toolcall.Slot, request *approval.ToolRequest) (approval.PolicyDecision, error) {
	scope, ok := durable.TurnScopeFrom(ctx)
	if !ok {
		return b.engine.Evaluate(ctx, request)
	}
	raw, err := scope.Invocation().RunAction(ctx, slot.Action("policy"), b.recordApproval(func(ctx context.Context) ([]byte, error) {
		if ctx.Err() == nil && !request.Deadline.IsZero() && !b.now().Before(request.Deadline) {
			return nil, errorf(ResultDeadlineExceeded, "tool request deadline exceeded")
		}
		callCtx, cancel := b.withCallDeadline(ctx, request.Deadline)
		defer cancel()
		decision, err := b.engine.Evaluate(callCtx, request)
		if err != nil {
			return nil, err
		}
		return json.Marshal(decision)
	}))
	if err != nil {
		return approval.PolicyDecision{}, err
	}
	recorded, err := b.readOutcome(raw)
	if err != nil {
		return approval.PolicyDecision{}, err
	}
	var decision approval.PolicyDecision
	if err := json.Unmarshal(recorded, &decision); err != nil {
		return approval.PolicyDecision{}, err
	}
	return decision, nil
}

func (b *Broker) executeDurable(ctx context.Context, slot *toolcall.Slot, call *journaledTool) (result ToolResult, cacheHit bool, errorCode string, err error) {
	defer func() {
		if recovered := durable.RecoveredPanic(); recovered != nil && err == nil {
			err = b.classifyExecutionError(ctx, call.canonical, recovered)
		}
	}()
	scope, _ := durable.TurnScopeFrom(ctx)
	freshCacheHit := false
	raw, err := scope.Invocation().RunAction(ctx, slot.Action("execution"), func(ctx context.Context) ([]byte, error) {
		out, hit, runErr := b.runJournaledTool(ctx, call)
		freshCacheHit = hit
		return out, runErr
	})
	if err != nil {
		return ToolResult{}, false, extractObservedErrorCode(err), b.classifyExecutionError(ctx, call.canonical, err)
	}
	recorded, failureMeta, err := b.readOutcomeWithMeta(raw)
	if err != nil {
		if !call.liveExecuted {
			call.retryAttempts = failureMeta.RetryAttempts
			call.retryExhausted = failureMeta.RetryExhausted
		}
		return ToolResult{}, false, failureMeta.ErrorCode, err
	}
	var decoded ToolResult
	if err := json.Unmarshal(recorded, &decoded); err != nil {
		return ToolResult{}, false, "", unreadableOutcome()
	}
	return decoded, freshCacheHit, "", nil
}

func (b *Broker) validateDurable(ctx context.Context, slot *toolcall.Slot, canonical *ToolRequest) error {
	grant := canonical.Approval
	scope, ok := durable.TurnScopeFrom(ctx)
	if !ok || grant == nil {
		return b.engine.ValidateAndConsume(ctx, toApprovalRequest(canonical, b.PolicyVersion()), grant)
	}
	raw, err := scope.Invocation().RunAction(ctx, slot.Action("grant-validation"), b.recordApproval(func(ctx context.Context) ([]byte, error) {
		if ctx.Err() == nil && !canonical.Deadline.IsZero() && !b.now().Before(canonical.Deadline) {
			return nil, errorf(ResultDeadlineExceeded, "tool request deadline exceeded")
		}
		callCtx, cancel := b.withCallDeadline(ctx, canonical.Deadline)
		defer cancel()
		if err := b.engine.ValidateAndConsume(callCtx, toApprovalRequest(canonical, b.PolicyVersion()), grant); err != nil {
			return nil, err
		}
		return []byte(`{}`), nil
	}))
	if err != nil {
		return err
	}
	_, err = b.readOutcome(raw)
	return err
}
