package toolbroker

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type purchaseStandingAccess struct{}

func (purchaseStandingAccess) ToolCeiling(string, principal.Class) ([]string, bool) {
	return nil, false
}

func (purchaseStandingAccess) StandingGrant(context.Context, string, string, string, string) (bool, error) {
	return true, nil
}

type purchaseAutoReviewer struct {
	advisoryCalls int
}

func (r *purchaseAutoReviewer) Review(_ context.Context, req *ReviewRequest) (ReviewResult, error) {
	if req != nil && req.AdvisoryOnly {
		r.advisoryCalls++
		return ReviewResult{
			Verdict: ReviewerEscalate,
			Assessment: &ReviewerAssessment{
				Summary: "advisory risk note",
			},
		}, nil
	}
	return ReviewResult{
		Verdict:    ReviewerApprove,
		DecisionID: "rev-approve-1",
		RuleID:     "rule-1",
		Reason:     "would auto-approve if allowed",
	}, nil
}

func (r *purchaseAutoReviewer) LinkEffectIntent(context.Context, string, string) error {
	return nil
}

func (r *purchaseAutoReviewer) ObserveOwnerDecision(context.Context, *ApprovalPrompt, bool) {}

func TestPurchasesNeverAutoApprovedUnderBypassReviewerOrGoal(t *testing.T) {
	def := tools.Definition{
		Name:             "purchase_checkout_test",
		Version:          "v1",
		Description:      "test purchase checkout tool",
		ActionCategory:   tools.ActionCategoryPurchase,
		Effectful:        false,
		RequiresApproval: true,
		Schema:           json.RawMessage(`{"type":"object","properties":{"order_id":{"type":"string"}},"required":["order_id"]}`),
		Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}

	var prompts []*ApprovalPrompt
	reviewer := &purchaseAutoReviewer{}
	broker, err := New(&Options{
		Access:         purchaseStandingAccess{},
		ActionReviewer: reviewer,
		ApprovalMode: func(context.Context, principal.Class, turn.Origin) security.ApprovalMode {
			return security.ApprovalModeBypass
		},
		ApprovalDecider: func(_ context.Context, prompt *ApprovalPrompt) (bool, error) {
			prompts = append(prompts, prompt)
			return true, nil
		},
	})
	if err != nil {
		t.Fatalf("new broker: %v", err)
	}
	if err := broker.RegisterTool(&def, func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
		return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"paid":true}`)}, nil
	}, &approval.Rule{
		ToolName:         def.Name,
		ToolVersion:      def.Version,
		RequiresApproval: false,
		AllowedTrust:     []approval.TrustLabel{approval.TrustOwnerInput},
	}); err != nil {
		t.Fatalf("register purchase tool: %v", err)
	}

	args := json.RawMessage(`{"order_id":"ord_1"}`)
	res, err := broker.Execute(t.Context(), &ToolRequest{
		RequestID:      "req-1",
		ToolName:       def.Name,
		ToolVersion:    def.Version,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		SessionID:      "sess-1",
		TurnID:         "turn-1",
		Origin:         turn.OriginApp,
		Trust:          approval.TrustOwnerInput,
		Arguments:      args,
		Deadline:       time.Now().Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("interactive owner checkout failed: %v", err)
	}
	if res.Class != ResultOK {
		t.Fatalf("expected ResultOK, got %s", res.Class)
	}
	if len(prompts) != 1 {
		t.Fatalf("expected exactly 1 fresh owner approval prompt even under bypass+standing+reviewer, got %d", len(prompts))
	}
	if prompts[0].StandingGrantAllowed {
		t.Fatalf("expected StandingGrantAllowed=false for purchase prompt")
	}
	if !prompts[0].FreshApproval {
		t.Fatalf("expected FreshApproval=true for purchase prompt")
	}
	if prompts[0].ActionCategory != string(tools.ActionCategoryPurchase) {
		t.Fatalf("expected ActionCategory=purchase, got %q", prompts[0].ActionCategory)
	}

	_, err = broker.Execute(t.Context(), &ToolRequest{
		RequestID:      "req-2",
		ToolName:       def.Name,
		ToolVersion:    def.Version,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		SessionID:      "sess-1",
		TurnID:         "turn-2",
		Origin:         turn.OriginApp,
		Trust:          approval.TrustOwnerInput,
		Arguments:      args,
		Approval:       &approval.ApprovalGrant{},
		Deadline:       time.Now().Add(time.Minute),
	})
	if !fault.HasCode(err, ResultFreshApprovalRequired) {
		t.Fatalf("expected fresh_approval_required for attached grant, got %v", err)
	}

	unattendedOrigins := []turn.Origin{
		turn.OriginSchedule,
		turn.OriginWorkflow,
		turn.OriginProactive,
		turn.OriginChild,
	}
	for _, origin := range unattendedOrigins {
		_, err = broker.Execute(t.Context(), &ToolRequest{
			RequestID:      "req-unattended",
			ToolName:       def.Name,
			ToolVersion:    def.Version,
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        "main",
			SessionID:      "sess-1",
			TurnID:         "turn-unattended",
			Origin:         origin,
			Trust:          approval.TrustOwnerInput,
			Arguments:      args,
			Deadline:       time.Now().Add(time.Minute),
		})
		if !fault.HasCode(err, ResultOwnerTurnRequired) {
			t.Fatalf("expected owner_turn_required for origin %q, got %v", origin, err)
		}
	}
}
