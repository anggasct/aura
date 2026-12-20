package purchases

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
)

type Operations struct {
	service *Service
}

func NewOperations(service *Service) (*Operations, error) {
	if service == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "purchases operations require service")
	}
	return &Operations{service: service}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: OperationPrepare, Handle: o.handlePrepare},
		{ID: OperationCheckout, Handle: o.handleCheckout, Preview: o.previewCheckout, DynamicPolicy: o.policyCheckout},
		{ID: OperationList, Handle: o.handleList},
		{ID: OperationShow, Handle: o.handleShow},
		{ID: OperationReconcile, Handle: o.handleReconcile},
		{ID: OperationPolicyShow, Handle: o.handlePolicyShow},
		{ID: OperationPolicySet, Handle: o.handlePolicySet, Preview: o.previewPolicySet},
		{ID: OperationDisputeDraft, Handle: o.handleDisputeDraft},
		{ID: OperationDisputeSubmit, Handle: o.handleDisputeSubmit, Preview: o.previewDisputeSubmit},
	}
}

func Behaviors() []operation.Behavior {
	return []operation.Behavior{
		{
			ID:      GroupName,
			Group:   GroupName,
			Summary: "Closes expired single-use virtual cards and reconciles pending purchase transactions",
		},
	}
}

func (o *Operations) Behaviors() []operation.Behavior {
	if !o.service.Enabled() {
		return nil
	}
	return Behaviors()
}

func marshalOpResult(v any) (operation.Result, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return operation.Result{}, wrapError(ErrorCodeCheckoutFailed, "marshal operation result", err)
	}
	return operation.Result{Data: raw}, nil
}

func ownerIDFromCall(call *operation.Call) string {
	if call == nil {
		return "owner"
	}
	return cmp.Or(strings.TrimSpace(call.Caller.PrincipalID), "owner")
}

func (o *Operations) handlePrepare(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var req PrepareOrderRequest
	if err := json.Unmarshal(call.Input, &req); err != nil {
		return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode purchases.prepare input", err)
	}
	order, err := o.service.PrepareOrder(ctx, ownerIDFromCall(call), call.Caller.SessionID, call.Caller.Tainted, call.Caller.TaintSource, &req)
	if err != nil {
		return operation.Result{}, err
	}
	return marshalOpResult(order)
}

func (o *Operations) previewCheckout(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var req CheckoutRequest
	if err := json.Unmarshal(call.Input, &req); err != nil {
		return operation.Preview{}, wrapError(ErrorCodeInvalidArgument, "decode purchases.checkout preview input", err)
	}
	payload, _, err := o.service.BuildApprovalPayload(ctx, ownerIDFromCall(call), req.OrderID, req.OrderDigest)
	if err != nil {
		return operation.Preview{}, err
	}
	lines := []string{
		fmt.Sprintf("Merchant: %s (%s)", payload.MerchantName, payload.MerchantDomain),
		fmt.Sprintf("Total: %d %s (single-use card cap: %d %s)", payload.TotalMinor, payload.Currency, payload.MaxChargeMinor, payload.Currency),
		fmt.Sprintf("Checkout mode: %s | Order: %s", payload.CheckoutMode, payload.OrderID),
	}
	if payload.ReturnPolicySummary != "" {
		lines = append(lines, "Return policy: "+payload.ReturnPolicySummary)
	}
	return operation.Preview{
		Lines:  lines,
		Digest: payload.OrderDigest,
	}, nil
}

func (o *Operations) policyCheckout(ctx context.Context, call *operation.Call) (operation.PolicyDecision, error) {
	var req CheckoutRequest
	if err := json.Unmarshal(call.Input, &req); err != nil {
		return operation.PolicyDecision{}, operation.NotPerformed(ErrorCodeInvalidArgument, wrapError(ErrorCodeInvalidArgument, "decode purchases.checkout policy input", err))
	}
	_, payloadJSON, err := o.service.BuildApprovalPayload(ctx, ownerIDFromCall(call), req.OrderID, req.OrderDigest)
	if err != nil {
		if code, ok := fault.CodeOf[ErrorCode](err); ok {
			return operation.PolicyDecision{}, operation.NotPerformed(code, err)
		}
		return operation.PolicyDecision{}, err
	}
	return operation.PolicyDecision{
		Outcome:             operation.PolicyRequireApproval,
		NoStandingGrant:     true,
		FreshApproval:       true,
		PurchasePayloadJSON: payloadJSON,
	}, nil
}

func (o *Operations) handleCheckout(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var req CheckoutRequest
	if err := json.Unmarshal(call.Input, &req); err != nil {
		err = wrapError(ErrorCodeInvalidArgument, "decode purchases.checkout input", err)
		return operation.Result{}, operation.NotPerformed(ErrorCodeInvalidArgument, err)
	}
	if req.EffectIntentID == "" {
		req.EffectIntentID = call.EffectIntentID
	}
	res, err := o.service.Checkout(ctx, ownerIDFromCall(call), &req)
	if err != nil {
		if code, ok := fault.CodeOf[ErrorCode](err); ok && isPreSubmitErrorCode(code) {
			return operation.Result{}, operation.NotPerformed(code, err)
		}
		return operation.Result{}, err
	}
	return marshalOpResult(res)
}

func isPreSubmitErrorCode(code ErrorCode) bool {
	switch code {
	case ErrorCodeInvalidArgument,
		ErrorCodeDisabled,
		ErrorCodePolicyDenied,
		ErrorCodeLimitExceeded,
		ErrorCodeBiometricRequired,
		ErrorCodeOrderNotFound,
		ErrorCodeOrderExpired,
		ErrorCodeOrderMismatch,
		ErrorCodeCardIssueFailed,
		ErrorCodeCardDeclined,
		ErrorCodeVerificationRequired:
		return true
	default:
		return false
	}
}

func (o *Operations) handleList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var filter ListOrdersFilter
	if len(call.Input) > 0 {
		if err := json.Unmarshal(call.Input, &filter); err != nil {
			return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode purchases.list input", err)
		}
	}
	orders, err := o.service.ListOrders(ctx, ownerIDFromCall(call), filter)
	if err != nil {
		return operation.Result{}, err
	}
	if orders == nil {
		orders = []Order{}
	}
	return marshalOpResult(map[string]any{"rows": orders})
}

func (o *Operations) handleShow(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		OrderID string `json:"order_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode purchases.show input", err)
	}
	detail, err := o.service.GetOrderDetail(ctx, ownerIDFromCall(call), in.OrderID)
	if err != nil {
		return operation.Result{}, err
	}
	return marshalOpResult(detail)
}

func (o *Operations) handleReconcile(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		OrderID string `json:"order_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode purchases.reconcile input", err)
	}
	res, err := o.service.ReconcileOrder(ctx, ownerIDFromCall(call), in.OrderID)
	if err != nil {
		return operation.Result{}, err
	}
	return marshalOpResult(res)
}

func (o *Operations) handlePolicyShow(ctx context.Context, call *operation.Call) (operation.Result, error) {
	res, err := o.service.GetPolicyWithUsage(ctx, ownerIDFromCall(call))
	if err != nil {
		return operation.Result{}, err
	}
	return marshalOpResult(res)
}

func (o *Operations) previewPolicySet(_ context.Context, call *operation.Call) (operation.Preview, error) {
	var req SetPolicyRequest
	if err := json.Unmarshal(call.Input, &req); err != nil {
		return operation.Preview{}, wrapError(ErrorCodeInvalidArgument, "decode purchases.policy.set preview input", err)
	}
	var lines []string
	if req.PerPurchaseLimitMinor != nil {
		lines = append(lines, fmt.Sprintf("Per-purchase limit: %d minor", *req.PerPurchaseLimitMinor))
	}
	if req.DailyLimitMinor != nil {
		lines = append(lines, fmt.Sprintf("Daily limit: %d minor", *req.DailyLimitMinor))
	}
	if req.MonthlyLimitMinor != nil {
		lines = append(lines, fmt.Sprintf("Monthly limit: %d minor", *req.MonthlyLimitMinor))
	}
	if req.Timezone != "" {
		lines = append(lines, "Timezone: "+req.Timezone)
	}
	if len(lines) == 0 {
		lines = []string{"Update owner purchase spend policy"}
	}
	return operation.Preview{
		Lines:  lines,
		Digest: sha256PreviewDigest(lines),
	}, nil
}

func (o *Operations) handlePolicySet(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var req SetPolicyRequest
	if err := json.Unmarshal(call.Input, &req); err != nil {
		return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode purchases.policy.set input", err)
	}
	policy, err := o.service.SetPolicy(ctx, ownerIDFromCall(call), call.Caller.Tainted, &req)
	if err != nil {
		return operation.Result{}, err
	}
	return marshalOpResult(policy)
}

func (o *Operations) handleDisputeDraft(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var req DraftDisputeRequest
	if err := json.Unmarshal(call.Input, &req); err != nil {
		return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode purchases.dispute.draft input", err)
	}
	dispute, err := o.service.DraftDispute(ctx, ownerIDFromCall(call), &req)
	if err != nil {
		return operation.Result{}, err
	}
	return marshalOpResult(dispute)
}

func (o *Operations) previewDisputeSubmit(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var req SubmitDisputeRequest
	if err := json.Unmarshal(call.Input, &req); err != nil {
		return operation.Preview{}, wrapError(ErrorCodeInvalidArgument, "decode purchases.dispute.submit preview input", err)
	}
	dispute, found, err := o.service.store.GetDispute(ctx, strings.TrimSpace(req.DisputeID))
	if err != nil {
		return operation.Preview{}, err
	}
	if !found {
		return operation.Preview{}, errorf(ErrorCodeOrderNotFound, "purchase dispute not found")
	}
	lines := []string{
		fmt.Sprintf("Submit %s dispute %s for order %s", dispute.Kind, dispute.ID, dispute.OrderID),
		"Dispute ID: " + dispute.ID,
		"Order ID: " + dispute.OrderID,
		"Kind: " + dispute.Kind,
		"Reason: " + dispute.Reason,
	}
	return operation.Preview{
		Lines:  lines,
		Digest: sha256PreviewDigest(lines),
	}, nil
}

func sha256PreviewDigest(lines []string) string {
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

func (o *Operations) handleDisputeSubmit(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var req SubmitDisputeRequest
	if err := json.Unmarshal(call.Input, &req); err != nil {
		return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode purchases.dispute.submit input", err)
	}
	dispute, err := o.service.SubmitDispute(ctx, ownerIDFromCall(call), &req)
	if err != nil {
		return operation.Result{}, err
	}
	return marshalOpResult(dispute)
}
