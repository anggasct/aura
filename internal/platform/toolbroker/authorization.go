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

	previewLines        []string
	targetDeviceName    string
	containment         string
	containmentReason   string
	purchasePayloadJSON string

	exactDisplay       bool
	freshApproval      bool
	standingAllowed    bool
	scopedGrantKey     string
	scopedGrantLabel   string
	preGate            PreGateDecision
	strict             bool
	alwaysAskException bool
	unattended         bool
	scheduleAskParked  bool
	parkedWaitUntil    time.Time
	maxParkedRuns      int
	reviewerApproved   bool
	reviewerDecisionID string
	reviewerRuleID     string
	reviewerAssessment *ReviewerAssessment
}

type authorizationOutcome struct {
	State              string
	ReviewerDecisionID string
	ReviewerRuleID     string
}

func (a *authorization) forOperation() bool {
	return a.definition != nil && a.definition.Operation != ""
}

type authorizationRecord struct {
	State              string           `json:"state"`
	RequestDigest      string           `json:"request_digest"`
	ReviewerDecisionID string           `json:"reviewer_decision_id,omitempty"`
	ReviewerRuleID     string           `json:"reviewer_rule_id,omitempty"`
	Failure            *recordedFailure `json:"failure,omitempty"`
	WaitOpenedAt       *time.Time       `json:"wait_opened_at,omitempty"`
	WaitEndedAt        *time.Time       `json:"wait_ended_at,omitempty"`
}

func (b *Broker) authorize(ctx context.Context, slot *toolcall.Slot, call *authorization) (authorizationOutcome, error) {
	scope, ok := durable.TurnScopeFrom(ctx)
	if b.activeReviewer() != nil && call.decision.Outcome == approval.OutcomeRequireApproval && !call.standing && !call.scopedAuto && !call.bypass && !call.alwaysAskException {
		tier, eligible := reviewerEligible(call.canonical, call.definition, call.preGate, call.strict)
		if eligible {
			eval, reviewErr := b.evaluateReviewer(ctx, scope, slot, call, tier, false)
			if reviewErr == nil {
				res := eval.Result
				switch res.Verdict {
				case ReviewerApprove:
					if eval.Verified {
						call.reviewerApproved = true
						call.reviewerDecisionID = res.DecisionID
						call.reviewerRuleID = res.RuleID
						call.expiry = eval.BoundedExpiry
					} else if call.unattended {
						return authorizationOutcome{State: ApprovalMissing}, unattendedRefusal(call.canonical, call.definition)
					}
				case ReviewerDeny:
					reason := res.Reason
					if reason == "" {
						reason = "denied by action reviewer"
					}
					return authorizationOutcome{
						State:              ApprovalRejected,
						ReviewerDecisionID: res.DecisionID,
						ReviewerRuleID:     res.RuleID,
					}, errorf(ResultPolicyDenied, "tool %q denied by action reviewer: %s", toolKey(call.canonical), redact([]byte(reason), b.secretValues()))
				default:
					if res.Assessment != nil {
						call.reviewerAssessment = res.Assessment
					}
					if call.unattended {
						return authorizationOutcome{State: ApprovalMissing}, unattendedRefusal(call.canonical, call.definition)
					}
				}
			} else if call.unattended {
				return authorizationOutcome{State: ApprovalMissing}, unattendedRefusal(call.canonical, call.definition)
			}
		} else {
			if call.unattended {
				return authorizationOutcome{State: ApprovalMissing}, unattendedRefusal(call.canonical, call.definition)
			}
			if eval, advErr := b.evaluateReviewer(ctx, scope, slot, call, tier, true); advErr == nil && eval.Result.Assessment != nil {
				call.reviewerAssessment = eval.Result.Assessment
			}
		}
	} else if call.unattended && call.decision.Outcome == approval.OutcomeRequireApproval && !call.standing && !call.scopedAuto && !call.bypass {
		return authorizationOutcome{State: ApprovalMissing}, unattendedRefusal(call.canonical, call.definition)
	}
	if !ok {
		return b.decideAuthorization(ctx, call)
	}
	if b.durableApprovals != nil && call.decision.Outcome == approval.OutcomeRequireApproval && !call.standing && !call.scopedAuto && !call.bypass && !call.reviewerApproved {
		return b.authorizeDurable(ctx, scope, slot, call)
	}
	raw, err := scope.Invocation().RunAction(ctx, slot.Action("authorization"), func(ctx context.Context) ([]byte, error) {
		return b.recordAuthorization(ctx, call)
	})
	if err != nil {
		return authorizationOutcome{State: ApprovalRejected}, b.unrecordedAuthorization(call.canonical, err)
	}
	return b.readAuthorization(ctx, raw, call.canonical)
}

func (b *Broker) authorizeDurable(ctx context.Context, scope *durable.TurnScope, slot *toolcall.Slot, call *authorization) (authorizationOutcome, error) {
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
		return authorizationOutcome{State: ApprovalRejected}, err
	}

	raw, err := scope.Invocation().RunAction(ctx, slot.Action("authorization"), func(actionCtx context.Context) ([]byte, error) {
		if rev := b.activeReviewer(); rev != nil && (outcome.Approved || outcome.Decision == durable.ApprovalDecisionRejected) {
			obsPrompt := &ApprovalPrompt{
				ToolName:      call.canonical.ToolName,
				ToolVersion:   call.canonical.ToolVersion,
				SessionID:     call.canonical.SessionID,
				TurnID:        call.canonical.TurnID,
				PrincipalID:   call.canonical.PrincipalID,
				Arguments:     string(call.canonical.Arguments),
				RiskClass:     string(call.definition.Risk),
				ReasonCode:    call.decision.ReasonCode,
				FreshApproval: call.definition.FreshApproval || call.freshApproval,
				TaintSource:   taintSourceOf(call.canonical),
			}
			rev.ObserveOwnerDecision(actionCtx, obsPrompt, outcome.Approved)
		}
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
		return authorizationOutcome{State: ApprovalRejected}, b.unrecordedAuthorization(call.canonical, err)
	}
	return b.readAuthorization(ctx, raw, call.canonical)
}

func (b *Broker) decideAuthorization(ctx context.Context, call *authorization) (authorizationOutcome, error) {
	return b.decideAuthorizationWith(ctx, ctx, call)
}

func (b *Broker) decideAuthorizationWith(turnCtx, callCtx context.Context, call *authorization) (authorizationOutcome, error) {
	if err := b.contextError(turnCtx, call.canonical.Deadline); err != nil {
		return authorizationOutcome{State: ApprovalRejected}, err
	}
	key := toolKey(call.canonical)
	if call.decision.Outcome == approval.OutcomeRequireApproval && !call.standing && !call.scopedAuto && !call.bypass && !call.reviewerApproved {
		syncScheduleApprover := call.scheduleAskParked && b.decider != nil
		if call.forOperation() && !b.sessionReachable(call.canonical) && !syncScheduleApprover {
			return authorizationOutcome{State: ApprovalMissing}, operationNoApprover(call.canonical, call.definition)
		}
		if call.canonical.Tainted && requestClass(call.canonical) == principal.ClassPublic {
			return authorizationOutcome{State: ApprovalMissing}, errorf(ResultUntrustedInputNoApprover, "tool %q needs approval because this turn carries untrusted input, and a public principal's turn never asks the owner", key)
		}
		if call.canonical.Tainted && !b.sessionReachable(call.canonical) && !syncScheduleApprover {
			return authorizationOutcome{State: ApprovalMissing}, errorf(ResultUntrustedInputNoApprover, "tool %q needs approval because this turn carries untrusted input, and nobody can be asked", key)
		}
		if b.decider == nil {
			return authorizationOutcome{State: ApprovalMissing}, errorf(ResultApprovalRequired, "tool %q requires approval", key)
		}
	}
	state, err := b.approvalAnswer(callCtx, call)
	if err != nil {
		return authorizationOutcome{State: state}, err
	}
	if err := b.contextError(turnCtx, call.expiry); err != nil {
		return authorizationOutcome{State: ApprovalRejected}, err
	}
	grant, err := b.engine.GrantUntil(callCtx, toApprovalRequest(call.canonical, b.PolicyVersion()), call.expiry)
	if err != nil {
		return authorizationOutcome{State: state}, mapApprovalError(err)
	}
	if err := b.engine.ValidateAndConsume(callCtx, toApprovalRequest(call.canonical, b.PolicyVersion()), &grant); err != nil {
		return authorizationOutcome{State: state}, mapApprovalError(err)
	}
	return authorizationOutcome{
		State:              state,
		ReviewerDecisionID: call.reviewerDecisionID,
		ReviewerRuleID:     call.reviewerRuleID,
	}, nil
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
	if call.reviewerApproved {
		return ApprovalReviewer, nil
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
	decideCtx := ctx
	if call.scheduleAskParked {
		if !call.parkedWaitUntil.IsZero() {
			now := b.clock.Now().UTC()
			if !call.parkedWaitUntil.After(now) {
				return ApprovalRejected, errorf(ResultDeadlineExceeded, "not enough time before next scheduled run to wait for approval")
			}
			prompt.ExpiresAt = call.parkedWaitUntil.UTC()
			var cancel context.CancelFunc
			decideCtx, cancel = context.WithDeadline(ctx, call.parkedWaitUntil.UTC())
			defer cancel()
		}
		if call.maxParkedRuns > 0 {
			ownerKey := call.canonical.PrincipalID
			durableCount := 0
			if counter, ok := b.durableApprovals.(ParkedApprovalCounter); ok {
				n, cErr := counter.CountPendingOwnerCards(decideCtx, ownerKey)
				if cErr != nil {
					return ApprovalRejected, cErr
				}
				durableCount = n
			}
			b.syncParkedMu.Lock()
			if b.syncParkedByOwner == nil {
				b.syncParkedByOwner = make(map[string]int)
			}
			if durableCount+b.syncParkedByOwner[ownerKey] >= call.maxParkedRuns {
				b.syncParkedMu.Unlock()
				return ApprovalRejected, errorf(ResultParkedLimitReached, "too many automations are already waiting for your approval")
			}
			b.syncParkedByOwner[ownerKey]++
			b.syncParkedMu.Unlock()
			defer func() {
				b.syncParkedMu.Lock()
				if b.syncParkedByOwner[ownerKey] <= 1 {
					delete(b.syncParkedByOwner, ownerKey)
				} else {
					b.syncParkedByOwner[ownerKey]--
				}
				b.syncParkedMu.Unlock()
			}()
		}
	}
	accepted, err := b.decider(decideCtx, prompt)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return ApprovalRejected, errorf(ResultDeadlineExceeded, "tool request ended: %v", err)
		}
		return ApprovalRejected, errorf(ResultPolicyDenied, "tool %q approval failed closed: %s", key, redact([]byte(err.Error()), b.secretValues()))
	}
	if rev := b.activeReviewer(); rev != nil {
		rev.ObserveOwnerDecision(ctx, prompt, accepted)
	}
	if !accepted {
		return ApprovalRejected, errorf(ResultApprovalRequired, "tool %q approval was rejected", key)
	}
	return ApprovalApproved, nil
}

func (b *Broker) recordAuthorization(ctx context.Context, call *authorization) ([]byte, error) {
	callCtx, cancel := b.withCallDeadline(ctx, call.canonical.Deadline)
	defer cancel()
	outcome, err := b.decideAuthorizationWith(ctx, callCtx, call)
	record := authorizationRecord{
		State:              outcome.State,
		RequestDigest:      call.canonical.RequestDigest,
		ReviewerDecisionID: outcome.ReviewerDecisionID,
		ReviewerRuleID:     outcome.ReviewerRuleID,
	}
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

func (b *Broker) readAuthorization(ctx context.Context, raw []byte, canonical *ToolRequest) (authorizationOutcome, error) {
	record, ok := decodeAuthorization(raw)
	if !ok || record.RequestDigest != canonical.RequestDigest {
		return authorizationOutcome{State: ApprovalRejected}, errorf(ResultPolicyDenied, "tool %q has a recorded authorization that does not belong to this request", toolKey(canonical))
	}
	if record.WaitOpenedAt != nil && record.WaitEndedAt != nil {
		if ctrl := turn.DeadlineControllerFrom(ctx); ctrl != nil {
			ctrl.CreditCompletedWait(*record.WaitOpenedAt, *record.WaitEndedAt)
		}
	}
	out := authorizationOutcome{
		State:              record.State,
		ReviewerDecisionID: record.ReviewerDecisionID,
		ReviewerRuleID:     record.ReviewerRuleID,
	}
	if record.Failure == nil {
		return out, nil
	}
	return out, fault.New(record.Failure.Class, string(redact([]byte(record.Failure.Detail), b.secretValues())))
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
	case ApprovalAuto, ApprovalStanding, ApprovalApproved, ApprovalBypass, ApprovalReviewer:
		return true
	case ApprovalRejected, ApprovalMissing:
		return refused
	}
	return false
}
