package constitution

import (
	"cmp"
	"context"
	"encoding/json"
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
	act := buildActionContext(g.ownerID, req, def)
	verdict, err := g.service.Evaluate(ctx, act)
	if err != nil {
		return toolbroker.PreGateDecision{ //nolint:nilerr // fail-closed deny decision carries reason
			Outcome:       toolbroker.PreGateDeny,
			MaxTrustLevel: toolbroker.TrustLevelL0,
			ReasonCode:    verdict.ReasonCode,
			Reason:        err.Error(),
		}, nil
	}
	if !verdict.Allowed {
		return toolbroker.PreGateDecision{
			Outcome:       toolbroker.PreGateDeny,
			MaxTrustLevel: toolbroker.TrustLevelL0,
			ReasonCode:    verdict.ReasonCode,
			Reason:        verdict.ReasonCode,
		}, nil
	}
	if verdict.RequireFreshBiometric {
		return toolbroker.PreGateDecision{
			Outcome:       toolbroker.PreGateRequireOwner,
			MaxTrustLevel: toolbroker.TrustLevelL0,
			ReasonCode:    verdict.ReasonCode,
			Reason:        verdict.ReasonCode,
		}, nil
	}

	hasConst, err := g.service.HasActiveConstitution(ctx, act.OwnerID)
	if err != nil {
		return toolbroker.PreGateDecision{ //nolint:nilerr // fail-closed deny decision carries reason
			Outcome:       toolbroker.PreGateDeny,
			MaxTrustLevel: toolbroker.TrustLevelL0,
			ReasonCode:    string(ErrorCodeRollbackDetected),
			Reason:        err.Error(),
		}, nil
	}
	if !hasConst {
		return toolbroker.PreGateDecision{
			Outcome:       toolbroker.PreGateAllow,
			MaxTrustLevel: toolbroker.TrustLevelL2,
			ReasonCode:    verdict.ReasonCode,
		}, nil
	}

	effLevel, err := g.service.EffectiveTrustLevel(ctx, act.OwnerID, act.OperationClass, act.Risk, act.Tainted, act.ExternalSink)
	if err != nil {
		return toolbroker.PreGateDecision{ //nolint:nilerr // fail-closed deny decision carries reason
			Outcome:       toolbroker.PreGateDeny,
			MaxTrustLevel: toolbroker.TrustLevelL0,
			ReasonCode:    string(ErrorCodeRollbackDetected),
			Reason:        err.Error(),
		}, nil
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
	}, nil
}

func buildActionContext(ownerID string, req *toolbroker.ToolRequest, def *tools.Definition) ActionContext {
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
		act.OperationClass = act.OperationID
		act.Risk = string(def.Risk)
		act.ReachesNetwork = def.ReachesNetwork
		act.ExternalSink = def.IsExternalSink()
	}
	return act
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
