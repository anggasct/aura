package toolbroker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/toolcall"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type DurableWaitOpenRequest struct {
	RunKey      string
	SignalName  string
	SlotKey     string
	Request     *ToolRequest
	Constraints approval.Constraints
	OpenedAt    time.Time
	ExplicitEnd time.Time
}

type DurableWaitFailure struct {
	Class     ResultClass `json:"class"`
	ErrorCode string      `json:"error_code,omitempty"`
	Detail    string      `json:"detail"`
}

type DurableWaitOpenResult struct {
	TokenID    string
	SignalName string
	OpenedAt   time.Time
	ExpiresAt  time.Time
	Refused    bool
	Failure    *DurableWaitFailure
}

type DurableWaitHandler interface {
	OpenWait(ctx context.Context, req *DurableWaitOpenRequest) (DurableWaitOpenResult, error)
	FinishWait(ctx context.Context, open *DurableWaitOpenResult, payload []byte, timedOut bool, endedAt time.Time) (ToolResult, error)
	CancelWait(ctx context.Context, tokenID string, now time.Time) error
}

type durableWaitOpenRecord struct {
	Refused    bool                `json:"refused,omitempty"`
	Failure    *DurableWaitFailure `json:"failure,omitempty"`
	TokenID    string              `json:"token_id,omitempty"`
	SignalName string              `json:"signal_name,omitempty"`
	OpenedAt   time.Time           `json:"opened_at,omitempty"`
	ExpiresAt  time.Time           `json:"expires_at,omitempty"`
}

type durableWaitExecRecord struct {
	Result       *ToolResult         `json:"result,omitempty"`
	Failure      *DurableWaitFailure `json:"failure,omitempty"`
	WaitOpenedAt *time.Time          `json:"wait_opened_at,omitempty"`
	WaitEndedAt  *time.Time          `json:"wait_ended_at,omitempty"`
}

func decodeDurableWaitOpen(raw []byte) (durableWaitOpenRecord, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var rec durableWaitOpenRecord
	if err := decoder.Decode(&rec); err != nil {
		return durableWaitOpenRecord{}, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return durableWaitOpenRecord{}, false
	}
	if rec.Refused {
		return rec, rec.Failure != nil && recordableClass(rec.Failure.Class)
	}
	if rec.TokenID == "" || rec.SignalName == "" || rec.ExpiresAt.IsZero() {
		return durableWaitOpenRecord{}, false
	}
	return rec, true
}

func decodeDurableWaitExec(raw []byte) (durableWaitExecRecord, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var rec durableWaitExecRecord
	if err := decoder.Decode(&rec); err != nil {
		return durableWaitExecRecord{}, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return durableWaitExecRecord{}, false
	}
	if rec.Result == nil && rec.Failure == nil {
		return durableWaitExecRecord{}, false
	}
	return rec, true
}

func (b *Broker) durableWaitFor(definition *tools.Definition) DurableWaitHandler {
	if definition == nil {
		return nil
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.durableWaits[definition.Key()]
}

func (b *Broker) executeDurableWait(
	ctx context.Context,
	slot *toolcall.Slot,
	call *journaledTool,
	handler DurableWaitHandler,
	entryDeadline *time.Time,
) (result ToolResult, errorCode string, err error) {
	defer func() {
		if recovered := durable.RecoveredPanic(); recovered != nil && err == nil {
			err = b.classifyExecutionError(ctx, call.canonical, recovered)
		}
	}()
	scope, _ := durable.TurnScopeFrom(ctx)
	inv := scope.Invocation()
	req := call.canonical
	key := toolKey(req)

	openRaw, err := inv.RunAction(ctx, slot.Action("clarify-open"), func(actionCtx context.Context) ([]byte, error) {
		now := b.clock.Now().UTC()
		var explicitEnd time.Time
		if ctrl := turn.DeadlineControllerFrom(actionCtx); ctrl != nil {
			explicitEnd = ctrl.ExplicitDeadline()
		}
		openRes, openErr := handler.OpenWait(actionCtx, &DurableWaitOpenRequest{
			RunKey:      inv.Run().Key,
			SignalName:  scope.ClarificationSignal(slot.Key()),
			SlotKey:     slot.Key(),
			Request:     req,
			Constraints: call.constraints,
			OpenedAt:    now,
			ExplicitEnd: explicitEnd,
		})
		if openErr != nil {
			var refusal *fault.Error[ResultClass]
			if actionCtx.Err() == nil && errors.As(openErr, &refusal) && recordableClass(refusal.Code) {
				return json.Marshal(durableWaitOpenRecord{
					Refused: true,
					Failure: &DurableWaitFailure{
						Class:     refusal.Code,
						ErrorCode: extractObservedErrorCode(openErr),
						Detail:    string(redact([]byte(refusal.Detail), b.secretValues())),
					},
				})
			}
			return nil, openErr
		}
		if openRes.Refused && openRes.Failure != nil {
			return json.Marshal(durableWaitOpenRecord{
				Refused: true,
				Failure: &DurableWaitFailure{
					Class:     openRes.Failure.Class,
					ErrorCode: openRes.Failure.ErrorCode,
					Detail:    string(redact([]byte(openRes.Failure.Detail), b.secretValues())),
				},
			})
		}
		if openRes.OpenedAt.IsZero() {
			openRes.OpenedAt = now
		}
		if openRes.SignalName == "" {
			openRes.SignalName = scope.ClarificationSignal(slot.Key())
		}
		return json.Marshal(durableWaitOpenRecord{
			TokenID:    openRes.TokenID,
			SignalName: openRes.SignalName,
			OpenedAt:   openRes.OpenedAt.UTC(),
			ExpiresAt:  openRes.ExpiresAt.UTC(),
		})
	})
	if err != nil {
		return ToolResult{}, extractObservedErrorCode(err), b.classifyExecutionError(ctx, req, err)
	}
	openRec, valid := decodeDurableWaitOpen(openRaw)
	if !valid {
		return ToolResult{}, "", errorf(ResultExecutionFailed, "tool %q has an unreadable durable-wait open record", key)
	}
	if openRec.Refused {
		return ToolResult{}, openRec.Failure.ErrorCode, fault.New(openRec.Failure.Class, openRec.Failure.Detail)
	}

	ctrl := turn.DeadlineControllerFrom(ctx)
	waitCtx := ctx
	var cleanupWait func()
	if ctrl != nil {
		waitCtx, cleanupWait = ctrl.PauseForApproval(ctx)
		defer cleanupWait()
	}
	payload, timedOut, ok := inv.WaitUntil(waitCtx, openRec.SignalName, openRec.ExpiresAt)
	endedAt := b.clock.Now().UTC()
	if !ok {
		preempted := durable.Preempted(waitCtx) || durable.Preempted(ctx)
		if !preempted {
			_ = handler.CancelWait(context.WithoutCancel(ctx), openRec.TokenID, endedAt)
		}
		if ctrl != nil {
			ctrl.ResumeAfterApproval(time.Time{}, time.Time{})
		}
		if durable.Preempted(waitCtx) {
			return ToolResult{}, "", context.Cause(waitCtx)
		}
		if durable.Preempted(ctx) {
			return ToolResult{}, "", context.Cause(ctx)
		}
		if waitCtx.Err() != nil {
			return ToolResult{}, "", waitCtx.Err()
		}
		return ToolResult{}, "", context.Canceled
	}

	waitEnd := endedAt
	if timedOut {
		waitEnd = openRec.ExpiresAt.UTC()
	} else if !openRec.ExpiresAt.IsZero() && waitEnd.After(openRec.ExpiresAt.UTC()) {
		waitEnd = openRec.ExpiresAt.UTC()
	}
	if ctrl != nil {
		ctrl.ResumeAfterApproval(openRec.OpenedAt, waitEnd)
	}
	refreshDeadlines(ctx, &req.Deadline, entryDeadline)

	execRaw, err := inv.RunAction(ctx, slot.Action("execution"), func(actionCtx context.Context) ([]byte, error) {
		opened := openRec.OpenedAt.UTC()
		ended := waitEnd.UTC()
		res, finishErr := handler.FinishWait(actionCtx, &DurableWaitOpenResult{
			TokenID:    openRec.TokenID,
			SignalName: openRec.SignalName,
			OpenedAt:   opened,
			ExpiresAt:  openRec.ExpiresAt.UTC(),
		}, payload, timedOut, ended)
		if finishErr != nil {
			var refusal *fault.Error[ResultClass]
			if actionCtx.Err() == nil && errors.As(finishErr, &refusal) && recordableClass(refusal.Code) {
				return json.Marshal(durableWaitExecRecord{
					Failure: &DurableWaitFailure{
						Class:     refusal.Code,
						ErrorCode: extractObservedErrorCode(finishErr),
						Detail:    string(redact([]byte(refusal.Detail), b.secretValues())),
					},
					WaitOpenedAt: &opened,
					WaitEndedAt:  &ended,
				})
			}
			return nil, finishErr
		}
		return json.Marshal(durableWaitExecRecord{
			Result:       &res,
			WaitOpenedAt: &opened,
			WaitEndedAt:  &ended,
		})
	})
	if err != nil {
		return ToolResult{}, extractObservedErrorCode(err), b.classifyExecutionError(ctx, req, err)
	}
	execRec, validExec := decodeDurableWaitExec(execRaw)
	if !validExec {
		return ToolResult{}, "", unreadableOutcome()
	}
	if execRec.WaitOpenedAt != nil && execRec.WaitEndedAt != nil {
		if ctrl != nil {
			ctrl.CreditCompletedWait(*execRec.WaitOpenedAt, *execRec.WaitEndedAt)
		}
		refreshDeadlines(ctx, &req.Deadline, entryDeadline)
	}
	if execRec.Failure != nil {
		return ToolResult{}, execRec.Failure.ErrorCode, fault.New(execRec.Failure.Class, execRec.Failure.Detail)
	}
	return *execRec.Result, "", nil
}
