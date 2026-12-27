package toolbroker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolcall"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type TrustLevel string

const (
	TrustLevelL0 TrustLevel = "L0"
	TrustLevelL1 TrustLevel = "L1"
	TrustLevelL2 TrustLevel = "L2"
)

type PreGateOutcome string

const (
	PreGateAllow        PreGateOutcome = "allow"
	PreGateDeny         PreGateOutcome = "deny"
	PreGateRequireOwner PreGateOutcome = "require_owner"
)

type PreGateDecision struct {
	Outcome       PreGateOutcome
	MaxTrustLevel TrustLevel
	ReasonCode    string
	Reason        string
}

type PolicyPreGate interface {
	EvaluatePreGate(ctx context.Context, req *ToolRequest, def *tools.Definition) (PreGateDecision, error)
}

type ReviewerVerdict string

const (
	ReviewerApprove       ReviewerVerdict = "approve"
	ReviewerEscalate      ReviewerVerdict = "escalate"
	ReviewerDeny          ReviewerVerdict = "deny"
	ReviewerAdvisoryOnly  ReviewerVerdict = "advisory"
	ReviewerErrorFallback ReviewerVerdict = "error_fallback"
)

type ReviewerAssessment struct {
	Signal         string   `json:"signal"`
	Summary        string   `json:"summary"`
	MatchedRuleIDs []string `json:"matched_rule_ids,omitempty"`
}

type ReviewRequest struct {
	Request      *ToolRequest
	Definition   *tools.Definition
	Decision     approval.PolicyDecision
	PreviewLines []string
	TrustTier    TrustLevel
	AdvisoryOnly bool
	ExpiresAt    time.Time
}

type ReviewResult struct {
	DecisionID     string              `json:"decision_id,omitempty"`
	Verdict        ReviewerVerdict     `json:"verdict"`
	RuleID         string              `json:"rule_id,omitempty"`
	RuleVersion    int                 `json:"rule_version,omitempty"`
	RequestDigest  string              `json:"request_digest,omitempty"`
	ArgumentsHash  string              `json:"arguments_hash,omitempty"`
	SessionID      string              `json:"session_id,omitempty"`
	ExpiresAt      time.Time           `json:"expires_at,omitempty"`
	Reason         string              `json:"reason,omitempty"`
	FallbackReason string              `json:"fallback_reason,omitempty"`
	Assessment     *ReviewerAssessment `json:"assessment,omitempty"`
}

type ActionReviewer interface {
	Review(ctx context.Context, req *ReviewRequest) (ReviewResult, error)
	LinkEffectIntent(ctx context.Context, decisionID, effectIntentID string) error
	ObserveOwnerDecision(ctx context.Context, prompt *ApprovalPrompt, approved bool)
}

type reviewerActionRecord struct {
	RequestDigest string       `json:"request_digest"`
	Result        ReviewResult `json:"result"`
	Verified      bool         `json:"verified,omitempty"`
	BoundedExpiry time.Time    `json:"bounded_expiry,omitempty"`
}

type evaluatedReview struct {
	Result        ReviewResult
	Verified      bool
	BoundedExpiry time.Time
}

const maxReviewerGrantTTL = 5 * time.Minute

func isReadModeExfilGuardActive(req *ToolRequest) bool {
	if req == nil {
		return false
	}
	if req.ReadModeExfilGuard {
		return true
	}
	if req.Delegation == nil {
		return false
	}
	return !strings.EqualFold(strings.TrimSpace(req.Delegation.Access), "write") && req.Delegation.HasPrivateContext
}

func trustTierFor(req *ToolRequest, def *tools.Definition, preGate PreGateDecision) TrustLevel {
	if req == nil || def == nil {
		return TrustLevelL0
	}
	if def.Risk == tools.RiskTrustGrant || def.Risk == tools.RiskDestructive {
		return TrustLevelL0
	}
	if def.FreshApproval || def.PreviewUntilApply {
		return TrustLevelL0
	}
	if def.ActionCategory == tools.ActionCategoryPurchase || def.ActionCategory == tools.ActionCategoryOutboundCall {
		return TrustLevelL0
	}
	if def.IsExternalSink() && isReadModeExfilGuardActive(req) {
		return TrustLevelL0
	}
	if req.Tainted && def.IsExternalSink() {
		return TrustLevelL0
	}
	if def.Name == "exec" || def.Name == "code_execute" {
		return TrustLevelL0
	}
	if strings.HasPrefix(def.Operation, "reviewer.") || strings.HasPrefix(def.Operation, "constitution.") {
		return TrustLevelL0
	}
	if requestClass(req) != principal.ClassOwner {
		return TrustLevelL0
	}
	if preGate.Outcome == PreGateRequireOwner || preGate.MaxTrustLevel == TrustLevelL0 {
		return TrustLevelL0
	}
	if def.Risk == tools.RiskRead || (def.Operation == "" && !def.Effectful && !def.StateChanging && !def.ExternalSink) {
		return TrustLevelL1
	}
	if preGate.MaxTrustLevel == TrustLevelL1 {
		return TrustLevelL0
	}
	return TrustLevelL2
}

func reviewerEligible(req *ToolRequest, def *tools.Definition, preGate PreGateDecision, strict bool) (TrustLevel, bool) {
	tier := trustTierFor(req, def, preGate)
	if strict || tier == TrustLevelL0 {
		return tier, false
	}
	return tier, true
}

func canReviewerEvaluateUnattended(req *ToolRequest, def *tools.Definition, preGate PreGateDecision, strict bool) bool {
	if req == nil || def == nil {
		return false
	}
	if req.Origin != turn.OriginSchedule || req.Tainted {
		return false
	}
	_, eligible := reviewerEligible(req, def, preGate, strict)
	return eligible
}

func (b *Broker) evaluatePreGate(ctx context.Context, req *ToolRequest, def *tools.Definition) (PreGateDecision, error) {
	if b.preGate == nil {
		return PreGateDecision{Outcome: PreGateAllow, MaxTrustLevel: TrustLevelL2}, nil
	}
	dec, err := b.preGate.EvaluatePreGate(ctx, req, def)
	if err != nil {
		return PreGateDecision{}, errorf(ResultPolicyDenied, "tool %q policy pre-gate failed closed", toolKey(req))
	}
	switch dec.Outcome {
	case "", PreGateAllow:
		dec.Outcome = PreGateAllow
		if dec.MaxTrustLevel == "" {
			dec.MaxTrustLevel = TrustLevelL2
		}
		return dec, nil
	case PreGateRequireOwner:
		dec.MaxTrustLevel = TrustLevelL0
		return dec, nil
	case PreGateDeny:
		reason := strings.TrimSpace(dec.Reason)
		if reason == "" {
			reason = strings.TrimSpace(dec.ReasonCode)
		}
		if reason == "" {
			reason = "denied by policy pre-gate"
		}
		return dec, errorf(ResultPolicyDenied, "tool %q denied by policy pre-gate: %s", toolKey(req), redact([]byte(reason), b.secretValues()))
	default:
		return PreGateDecision{}, errorf(ResultPolicyDenied, "tool %q policy pre-gate returned unknown outcome", toolKey(req))
	}
}

func (b *Broker) evaluateReviewer(ctx context.Context, scope *durable.TurnScope, slot *toolcall.Slot, call *authorization, tier TrustLevel, advisoryOnly bool) (evaluatedReview, error) {
	rev := b.activeReviewer()
	if rev == nil {
		return evaluatedReview{Result: ReviewResult{Verdict: ReviewerEscalate}}, nil
	}
	reviewReq := &ReviewRequest{
		Request:      call.canonical,
		Definition:   call.definition,
		Decision:     call.decision,
		PreviewLines: slicesCloneStrings(call.previewLines),
		TrustTier:    tier,
		AdvisoryOnly: advisoryOnly,
		ExpiresAt:    call.expiry,
	}
	if scope == nil || slot == nil {
		res, err := rev.Review(ctx, reviewReq)
		if err != nil {
			return evaluatedReview{}, err
		}
		out := evaluatedReview{Result: res}
		if !advisoryOnly && res.Verdict == ReviewerApprove {
			if bounded, ok := b.verifyReviewerApproval(call, &res); ok {
				out.Verified = true
				out.BoundedExpiry = bounded
			}
		}
		return out, nil
	}
	actionName := "reviewer"
	if advisoryOnly {
		actionName = "reviewer-advisory"
	}
	raw, err := scope.Invocation().RunAction(ctx, slot.Action(actionName), func(actionCtx context.Context) ([]byte, error) {
		res, reviewErr := rev.Review(actionCtx, reviewReq)
		if reviewErr != nil {
			if advisoryOnly {
				res = ReviewResult{Verdict: ReviewerAdvisoryOnly, FallbackReason: "advisory_error"}
			} else {
				res = ReviewResult{Verdict: ReviewerErrorFallback, FallbackReason: "reviewer_error"}
			}
		}
		rec := reviewerActionRecord{
			RequestDigest: call.canonical.RequestDigest,
			Result:        res,
		}
		if !advisoryOnly && res.Verdict == ReviewerApprove {
			if bounded, ok := b.verifyReviewerApproval(call, &res); ok {
				rec.Verified = true
				rec.BoundedExpiry = bounded
			}
		}
		return json.Marshal(rec)
	})
	if err != nil {
		return evaluatedReview{Result: ReviewResult{Verdict: ReviewerErrorFallback, FallbackReason: "durable_action_error"}}, err
	}
	rec, ok := decodeReviewerActionRecord(raw)
	if !ok || rec.RequestDigest != call.canonical.RequestDigest {
		return evaluatedReview{Result: ReviewResult{Verdict: ReviewerErrorFallback, FallbackReason: "invalid_recorded_review"}}, nil
	}
	return evaluatedReview{
		Result:        rec.Result,
		Verified:      rec.Verified,
		BoundedExpiry: rec.BoundedExpiry,
	}, nil
}

func decodeReviewerActionRecord(raw []byte) (reviewerActionRecord, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var rec reviewerActionRecord
	if err := decoder.Decode(&rec); err != nil {
		return reviewerActionRecord{}, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return reviewerActionRecord{}, false
	}
	if rec.RequestDigest == "" {
		return reviewerActionRecord{}, false
	}
	return rec, true
}

func (b *Broker) verifyReviewerApproval(call *authorization, res *ReviewResult) (time.Time, bool) {
	if call == nil || call.canonical == nil || res == nil {
		return time.Time{}, false
	}
	if res.Verdict != ReviewerApprove {
		return time.Time{}, false
	}
	if res.DecisionID == "" || res.RuleID == "" {
		return time.Time{}, false
	}
	if res.RequestDigest != call.canonical.RequestDigest {
		return time.Time{}, false
	}
	expectedArgsHash := approval.HashArguments(call.canonical.Arguments)
	if res.ArgumentsHash != expectedArgsHash {
		return time.Time{}, false
	}
	if res.SessionID != call.canonical.SessionID {
		return time.Time{}, false
	}
	now := b.clock.Now().UTC()
	if res.ExpiresAt.IsZero() || now.After(res.ExpiresAt) {
		return time.Time{}, false
	}
	bounded := res.ExpiresAt.UTC()
	maxExpiry := now.Add(maxReviewerGrantTTL)
	if bounded.After(maxExpiry) {
		bounded = maxExpiry
	}
	if !call.expiry.IsZero() && bounded.After(call.expiry) {
		bounded = call.expiry
	}
	if now.After(bounded) {
		return time.Time{}, false
	}
	return bounded, true
}

func slicesCloneStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}
