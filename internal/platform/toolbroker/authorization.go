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
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolcall"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type authorization struct {
	canonical  *ToolRequest
	definition *tools.Definition
	decision   approval.PolicyDecision
	expiry     time.Time
	standing   bool
	scopedAuto bool
	bypass     bool

	previewLines []string

	standingAllowed  bool
	scopedGrantKey   string
	scopedGrantLabel string
}

func (a *authorization) forOperation() bool {
	return a.definition != nil && a.definition.Operation != ""
}

type authorizationRecord struct {
	State         string           `json:"state"`
	RequestDigest string           `json:"request_digest"`
	Failure       *recordedFailure `json:"failure,omitempty"`
	WaitOpenedAt  *time.Time       `json:"wait_opened_at,omitempty"`
	WaitEndedAt   *time.Time       `json:"wait_ended_at,omitempty"`
}

func (b *Broker) authorize(ctx context.Context, slot *toolcall.Slot, call *authorization) (string, error) {
	scope, ok := durable.TurnScopeFrom(ctx)
	if !ok {
		return b.decideAuthorization(ctx, call)
	}
	if b.durableApprovals != nil && call.decision.Outcome == approval.OutcomeRequireApproval && !call.standing && !call.scopedAuto && !call.bypass {
		return b.authorizeDurable(ctx, scope, slot, call)
	}
	raw, err := scope.Invocation().RunAction(ctx, slot.Action("authorization"), func(ctx context.Context) ([]byte, error) {
		return b.recordAuthorization(ctx, call)
	})
	if err != nil {
		return ApprovalRejected, b.unrecordedAuthorization(call.canonical, err)
	}
	return b.readAuthorization(ctx, raw, call.canonical)
}

func (b *Broker) authorizeDurable(ctx context.Context, scope *durable.TurnScope, slot *toolcall.Slot, call *authorization) (string, error) {
	outcome, err := b.waitDurableApproval(ctx, scope, durableApprovalParams{
		request:       call.canonical,
		openActionKey: slot.Action("approval-open"),
		slotKey:       slot.Key(),
		buildPrompt: func(actionCtx context.Context) (*ApprovalPrompt, error) {
			if err := b.contextError(actionCtx, call.canonical.Deadline); err != nil {
				return nil, err
			}
			key := toolKey(call.canonical)
			if call.forOperation() && !b.sessionReachable(call.canonical) {
				return nil, operationNoApprover(call.canonical, call.definition)
			}
			if call.canonical.Tainted && requestClass(call.canonical) == principal.ClassPublic {
				return nil, errorf(ResultUntrustedInputNoApprover, "tool %q needs approval because this turn carries untrusted input, and a public principal's turn never asks the owner", key)
			}
			if call.canonical.Tainted && !b.sessionReachable(call.canonical) {
				return nil, errorf(ResultUntrustedInputNoApprover, "tool %q needs approval because this turn carries untrusted input, and nobody can be asked", key)
			}
			prompt, promptErr := b.buildApprovalPrompt(call)
			if promptErr != nil {
				return nil, promptErr
			}
			if prompt.ReasonCode == approval.ReasonUntrustedTrustGrant {
				b.recordTaintedTrustGrant(actionCtx, "card")
			}
			return prompt, nil
		},
	})
	if err != nil {
		return ApprovalRejected, err
	}

	raw, err := scope.Invocation().RunAction(ctx, slot.Action("authorization"), func(actionCtx context.Context) ([]byte, error) {
		record := authorizationRecord{
			RequestDigest: call.canonical.RequestDigest,
		}
		if !outcome.WaitOpenedAt.IsZero() && !outcome.WaitEndedAt.IsZero() {
			opened := outcome.WaitOpenedAt.UTC()
			ended := outcome.WaitEndedAt.UTC()
			record.WaitOpenedAt = &opened
			record.WaitEndedAt = &ended
		}
		if outcome.Failure != nil {
			record.State = ApprovalRejected
			if outcome.Failure.Class == ResultUntrustedInputNoApprover || outcome.Failure.Class == ResultOwnerTurnRequired {
				record.State = ApprovalMissing
			}
			record.Failure = outcome.Failure
			return json.Marshal(record)
		}
		if ctrl := turn.DeadlineControllerFrom(actionCtx); ctrl != nil {
			if refreshed := ctrl.CurrentSoftDeadline(); !refreshed.IsZero() && refreshed.After(call.expiry) {
				call.expiry = refreshed
			}
		}
		callCtx, cancel := b.withCallDeadline(actionCtx, call.expiry)
		defer cancel()
		if err := b.contextError(actionCtx, call.expiry); err != nil {
			return nil, b.redactedAuthorizationError(err)
		}
		grant, grantErr := b.engine.GrantUntil(callCtx, toApprovalRequest(call.canonical, b.PolicyVersion()), call.expiry)
		if grantErr != nil {
			return nil, b.redactedAuthorizationError(mapApprovalError(grantErr))
		}
		if consumeErr := b.engine.ValidateAndConsume(callCtx, toApprovalRequest(call.canonical, b.PolicyVersion()), &grant); consumeErr != nil {
			return nil, b.redactedAuthorizationError(mapApprovalError(consumeErr))
		}
		record.State = ApprovalApproved
		return json.Marshal(record)
	})
	if err != nil {
		return ApprovalRejected, b.unrecordedAuthorization(call.canonical, err)
	}
	return b.readAuthorization(ctx, raw, call.canonical)
}

func (b *Broker) decideAuthorization(ctx context.Context, call *authorization) (string, error) {
	return b.decideAuthorizationWith(ctx, ctx, call)
}

func (b *Broker) decideAuthorizationWith(turnCtx, callCtx context.Context, call *authorization) (string, error) {
	if err := b.contextError(turnCtx, call.canonical.Deadline); err != nil {
		return ApprovalRejected, err
	}
	key := toolKey(call.canonical)
	if call.decision.Outcome == approval.OutcomeRequireApproval && !call.standing && !call.scopedAuto && !call.bypass {
		if call.forOperation() && !b.sessionReachable(call.canonical) {
			return ApprovalMissing, operationNoApprover(call.canonical, call.definition)
		}
		if call.canonical.Tainted && requestClass(call.canonical) == principal.ClassPublic {
			return ApprovalMissing, errorf(ResultUntrustedInputNoApprover, "tool %q needs approval because this turn carries untrusted input, and a public principal's turn never asks the owner", key)
		}
		if call.canonical.Tainted && !b.sessionReachable(call.canonical) {
			return ApprovalMissing, errorf(ResultUntrustedInputNoApprover, "tool %q needs approval because this turn carries untrusted input, and nobody can be asked", key)
		}
		if b.decider == nil {
			return ApprovalMissing, errorf(ResultApprovalRequired, "tool %q requires approval", key)
		}
	}
	state, err := b.approvalAnswer(callCtx, call)
	if err != nil {
		return state, err
	}
	if err := b.contextError(turnCtx, call.expiry); err != nil {
		return ApprovalRejected, err
	}
	grant, err := b.engine.GrantUntil(callCtx, toApprovalRequest(call.canonical, b.PolicyVersion()), call.expiry)
	if err != nil {
		return state, mapApprovalError(err)
	}
	if err := b.engine.ValidateAndConsume(callCtx, toApprovalRequest(call.canonical, b.PolicyVersion()), &grant); err != nil {
		return state, mapApprovalError(err)
	}
	return state, nil
}

func unattendedRefusal(request *ToolRequest, definition *tools.Definition) error {
	key := toolKey(request)
	if definition != nil && definition.Operation != "" {
		return operationNoApprover(request, definition)
	}
	if request.Tainted {
		return errorf(ResultUntrustedInputNoApprover, "tool %q needs approval because this turn carries untrusted input, and an unattended call never asks", key)
	}
	return errorf(ResultApprovalRequired, "tool %q requires approval, and an unattended call never asks", key)
}

func (b *Broker) approvalAnswer(ctx context.Context, call *authorization) (string, error) {
	if call.bypass {
		return ApprovalBypass, nil
	}
	if call.scopedAuto {
		return ApprovalAuto, nil
	}
	if call.standing {
		return ApprovalStanding, nil
	}
	if call.decision.Outcome != approval.OutcomeRequireApproval {
		return ApprovalAuto, nil
	}
	key := toolKey(call.canonical)
	prompt, err := b.buildApprovalPrompt(call)
	if err != nil {
		return ApprovalRejected, err
	}
	if prompt.ReasonCode == approval.ReasonUntrustedTrustGrant {
		b.recordTaintedTrustGrant(ctx, "card")
	}
	accepted, err := b.decider(ctx, prompt)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return ApprovalRejected, errorf(ResultDeadlineExceeded, "tool request ended: %v", err)
		}
		return ApprovalRejected, errorf(ResultPolicyDenied, "tool %q approval failed closed: %s", key, redact([]byte(err.Error()), b.secretValues()))
	}
	if !accepted {
		return ApprovalRejected, errorf(ResultApprovalRequired, "tool %q approval was rejected", key)
	}
	return ApprovalApproved, nil
}

func (b *Broker) recordAuthorization(ctx context.Context, call *authorization) ([]byte, error) {
	callCtx, cancel := b.withCallDeadline(ctx, call.canonical.Deadline)
	defer cancel()
	state, err := b.decideAuthorizationWith(ctx, callCtx, call)
	record := authorizationRecord{State: state, RequestDigest: call.canonical.RequestDigest}
	if err != nil {
		var refusal *fault.Error[ResultClass]
		if ctx.Err() != nil || !errors.As(err, &refusal) || !recordableClass(refusal.Code) {
			return nil, b.redactedAuthorizationError(err)
		}
		record.Failure = &recordedFailure{Class: refusal.Code, Detail: string(redact([]byte(refusal.Detail), b.secretValues()))}
	}
	return json.Marshal(record)
}

func recordableClass(class ResultClass) bool {
	return class.stable() && class != ResultOK
}

func (b *Broker) redactedAuthorizationError(err error) error {
	secrets := b.secretValues()
	var coded *fault.Error[ResultClass]
	if errors.As(err, &coded) && recordableClass(coded.Code) {
		return fault.New(coded.Code, string(redact([]byte(coded.Detail), secrets)))
	}
	return fault.New(ResultPolicyDenied, string(redact([]byte(err.Error()), secrets)))
}

func (b *Broker) unrecordedAuthorization(canonical *ToolRequest, err error) error {
	class, ok := fault.CodeOf[ResultClass](err)
	if !ok || !recordableClass(class) {
		class = ResultPolicyDenied
	}
	return errorf(class, "tool %q authorization failed closed: %s", toolKey(canonical), redact([]byte(err.Error()), b.secretValues()))
}

func (b *Broker) readAuthorization(ctx context.Context, raw []byte, canonical *ToolRequest) (string, error) {
	record, ok := decodeAuthorization(raw)
	if !ok || record.RequestDigest != canonical.RequestDigest {
		return ApprovalRejected, errorf(ResultPolicyDenied, "tool %q has a recorded authorization that does not belong to this request", toolKey(canonical))
	}
	if record.WaitOpenedAt != nil && record.WaitEndedAt != nil {
		if ctrl := turn.DeadlineControllerFrom(ctx); ctrl != nil {
			ctrl.CreditCompletedWait(*record.WaitOpenedAt, *record.WaitEndedAt)
		}
	}
	if record.Failure == nil {
		return record.State, nil
	}
	return record.State, fault.New(record.Failure.Class, string(redact([]byte(record.Failure.Detail), b.secretValues())))
}

func decodeAuthorization(raw []byte) (authorizationRecord, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var record authorizationRecord
	if err := decoder.Decode(&record); err != nil {
		return authorizationRecord{}, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return authorizationRecord{}, false
	}
	if !record.consistent() {
		return authorizationRecord{}, false
	}
	return record, true
}

func (r *authorizationRecord) consistent() bool {
	refused := r.Failure != nil
	if refused && !recordableClass(r.Failure.Class) {
		return false
	}
	switch r.State {
	case ApprovalAuto, ApprovalStanding, ApprovalApproved, ApprovalBypass:
		return true
	case ApprovalRejected, ApprovalMissing:
		return refused
	}
	return false
}
