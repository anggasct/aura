package constitution

import (
	"cmp"
	"context"
	"encoding/json"
	"math"
	"net/url"
	"strings"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

type ToolBrokerPreGate struct {
	service *Service
	ownerID string
}

var _ toolbroker.PolicyPreGate = (*ToolBrokerPreGate)(nil)

func NewToolBrokerPreGate(service *Service, ownerID string) *ToolBrokerPreGate {
	return &ToolBrokerPreGate{
		service: service,
		ownerID: cmp.Or(strings.TrimSpace(ownerID), principal.OwnerID),
	}
}

func (g *ToolBrokerPreGate) EvaluatePreGate(ctx context.Context, req *toolbroker.ToolRequest, def *tools.Definition) (toolbroker.PreGateDecision, error) {
	if g == nil || g.service == nil {
		return toolbroker.PreGateDecision{
			Outcome:       toolbroker.PreGateDeny,
			MaxTrustLevel: toolbroker.TrustLevelL0,
			ReasonCode:    string(ErrorCodeUnavailable),
			Reason:        "constitution pre-gate is not initialized",
		}, errorf(ErrorCodeUnavailable, "constitution pre-gate is not initialized")
	}
	return g.evaluateFailClosed(ctx, req, def), nil
}

func (g *ToolBrokerPreGate) evaluateFailClosed(ctx context.Context, req *toolbroker.ToolRequest, def *tools.Definition) toolbroker.PreGateDecision {
	act, prepErr := g.buildActionContext(ctx, g.ownerID, req, def)
	if prepErr != nil {
		return toolbroker.PreGateDecision{
			Outcome:       toolbroker.PreGateDeny,
			MaxTrustLevel: toolbroker.TrustLevelL0,
			ReasonCode:    string(ErrorCodeDenied),
			Reason:        prepErr.Error(),
		}
	}
	verdict, err := g.service.Evaluate(ctx, &act)
	if err != nil {
		return toolbroker.PreGateDecision{
			Outcome:       toolbroker.PreGateDeny,
			MaxTrustLevel: toolbroker.TrustLevelL0,
			ReasonCode:    verdict.ReasonCode,
			Reason:        err.Error(),
		}
	}
	if !verdict.Allowed {
		return toolbroker.PreGateDecision{
			Outcome:       toolbroker.PreGateDeny,
			MaxTrustLevel: toolbroker.TrustLevelL0,
			ReasonCode:    verdict.ReasonCode,
			Reason:        verdict.ReasonCode,
		}
	}
	if verdict.RequireFreshBiometric {
		return toolbroker.PreGateDecision{
			Outcome:       toolbroker.PreGateRequireOwner,
			MaxTrustLevel: toolbroker.TrustLevelL0,
			ReasonCode:    verdict.ReasonCode,
			Reason:        verdict.ReasonCode,
		}
	}

	hasConst, err := g.service.HasActiveConstitution(ctx, act.OwnerID)
	if err != nil {
		return toolbroker.PreGateDecision{
			Outcome:       toolbroker.PreGateDeny,
			MaxTrustLevel: toolbroker.TrustLevelL0,
			ReasonCode:    string(ErrorCodeRollbackDetected),
			Reason:        err.Error(),
		}
	}
	if !hasConst {
		return toolbroker.PreGateDecision{
			Outcome:       toolbroker.PreGateAllow,
			MaxTrustLevel: toolbroker.TrustLevelL2,
			ReasonCode:    verdict.ReasonCode,
		}
	}

	effLevel, err := g.service.EffectiveTrustLevel(ctx, act.OwnerID, act.OperationClass, act.Risk, act.Tainted, act.ExternalSink)
	if err != nil {
		return toolbroker.PreGateDecision{
			Outcome:       toolbroker.PreGateDeny,
			MaxTrustLevel: toolbroker.TrustLevelL0,
			ReasonCode:    string(ErrorCodeRollbackDetected),
			Reason:        err.Error(),
		}
	}
	maxTrust := toolbroker.TrustLevelL0
	switch effLevel {
	case TrustLevelL1:
		maxTrust = toolbroker.TrustLevelL1
	case TrustLevelL2:
		maxTrust = toolbroker.TrustLevelL2
	}
	return toolbroker.PreGateDecision{
		Outcome:       toolbroker.PreGateAllow,
		MaxTrustLevel: maxTrust,
		ReasonCode:    verdict.ReasonCode,
	}
}

func (g *ToolBrokerPreGate) buildActionContext(ctx context.Context, ownerID string, req *toolbroker.ToolRequest, def *tools.Definition) (ActionContext, error) {
	act := ActionContext{
		OwnerID: ownerID,
	}
	if req != nil {
		act.PrincipalID = strings.TrimSpace(req.PrincipalID)
		act.Tainted = req.Tainted
		extractRequestHints(req.Arguments, &act)
	}
	if def != nil {
		act.OperationID = cmp.Or(strings.TrimSpace(def.Operation), strings.TrimSpace(def.Name))
		act.OperationClass = tools.CanonicalOperationClass(def)
		act.Risk = string(def.Risk)
		act.ReachesNetwork = def.ReachesNetwork
		act.ExternalSink = def.IsExternalSink()
		if IsOutboundCommunicationTool(def) {
			act.IsOutboundComm = true
			var rawArgs []byte
			if req != nil {
				rawArgs = req.Arguments
			}
			extracted := ExtractRecipients(def, rawArgs)
			act.Recipients = extracted.Recipients
			act.RecipientUnverifiable = extracted.Unverifiable
			act.GroupMembershipUnknown = extracted.GroupMembershipUnknown
			if act.Recipient == "" && len(extracted.Recipients) > 0 {
				act.Recipient = extracted.Recipients[0]
			}
		}
		if err := g.enrichPurchaseSpend(ctx, ownerID, req, def, &act); err != nil {
			return ActionContext{}, err
		}
	}
	return act, nil
}

func (g *ToolBrokerPreGate) enrichPurchaseSpend(ctx context.Context, ownerID string, req *toolbroker.ToolRequest, def *tools.Definition, act *ActionContext) error {
	if def == nil || req == nil {
		return nil
	}
	op := strings.ToLower(strings.TrimSpace(def.Operation))
	name := strings.ToLower(strings.TrimSpace(def.Name))
	isCheckout := op == "purchases.checkout" || name == "aura_purchases_checkout"
	isPrepare := op == "purchases.prepare" || name == "aura_purchases_prepare"
	if !isCheckout && !isPrepare && def.ActionCategory != tools.ActionCategoryPurchase {
		return nil
	}
	var m map[string]any
	if len(req.Arguments) > 0 {
		_ = json.Unmarshal(req.Arguments, &m)
	}
	if isCheckout {
		act.IsPurchaseAction = true
		orderID, _ := m["order_id"].(string)
		orderID = strings.TrimSpace(orderID)
		act.PurchaseOrderID = orderID
		if g.service != nil && g.service.purchaseSpend != nil && orderID != "" {
			quote, err := g.service.purchaseSpend.ResolveOrderSpend(ctx, ownerID, orderID)
			if err != nil {
				limits, hasLimits, lErr := g.service.ActiveSpendLimits(ctx, ownerID)
				if lErr != nil {
					return lErr
				}
				if hasLimits && limits.HasAnyLimit() {
					return wrapError(ErrorCodeDenied, "failed to resolve purchase order spend ceiling", err)
				}
				return nil
			}
			act.PurchaseAmountMinor = quote.MaxChargeMinor
			act.PurchaseCurrency = strings.ToUpper(strings.TrimSpace(quote.Currency))
		} else if amount, cur, ok := extractMinorSpend(m); ok {
			act.PurchaseAmountMinor = amount
			act.PurchaseCurrency = cur
		}
		return nil
	}
	if isPrepare || def.ActionCategory == tools.ActionCategoryPurchase {
		if amount, cur, ok := extractMinorSpend(m); ok {
			act.IsPurchaseAction = true
			act.PurchaseAmountMinor = amount
			act.PurchaseCurrency = cur
		}
	}
	return nil
}

func extractMinorSpend(m map[string]any) (amount int64, currency string, ok bool) {
	if m == nil {
		return 0, "", false
	}
	cur, _ := m["currency"].(string)
	cur = strings.ToUpper(strings.TrimSpace(cur))
	for _, key := range []string{"max_charge_minor", "total_minor", "amount_minor"} {
		if v, ok := m[key]; ok {
			if n, okNum := jsonNumberToInt64(v); okNum && n > 0 {
				return n, cur, true
			}
		}
	}
	return 0, cur, false
}

func jsonNumberToInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || n > float64(math.MaxInt64) || n < float64(math.MinInt64) {
			return 0, false
		}
		return int64(math.Round(n)), true
	case int64:
		return n, true
	case int:
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	default:
		return 0, false
	}
}

func extractRequestHints(rawArgs []byte, act *ActionContext) {
	if len(rawArgs) == 0 {
		return
	}
	var m map[string]any
	if err := json.Unmarshal(rawArgs, &m); err != nil {
		return
	}
	if v, ok := m["estimated_spend_usd"].(float64); ok {
		act.EstimatedSpendUSD = v
	} else if v, ok := m["amount_usd"].(float64); ok {
		act.EstimatedSpendUSD = v
	}
	if v, ok := m["target_domain"].(string); ok && strings.TrimSpace(v) != "" {
		act.TargetDomain = strings.TrimSpace(v)
	} else if rawURL, ok := m["url"].(string); ok && strings.TrimSpace(rawURL) != "" {
		if u, err := url.Parse(rawURL); err == nil && u.Hostname() != "" {
			act.TargetDomain = u.Hostname()
		}
	}
	for _, key := range []string{"recipient", "to", "email"} {
		if v, ok := m[key].(string); ok && strings.TrimSpace(v) != "" {
			act.Recipient = strings.TrimSpace(v)
			break
		}
	}
	if v, ok := m["circle"].(string); ok && strings.TrimSpace(v) != "" {
		act.TargetCircle = strings.TrimSpace(v)
	} else if v, ok := m["target_circle"].(string); ok && strings.TrimSpace(v) != "" {
		act.TargetCircle = strings.TrimSpace(v)
	}
	if v, ok := m["resource_kind"].(string); ok && strings.TrimSpace(v) != "" {
		act.TargetResourceKind = strings.TrimSpace(v)
	}
	if v, ok := m["resource_id"].(string); ok && strings.TrimSpace(v) != "" {
		act.TargetResourceID = strings.TrimSpace(v)
	}
}
