package toolbroker

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestBrokerHookForceApprovalReasonEscalatesMonotonically(t *testing.T) {
	t.Parallel()
	var prompts []*ApprovalPrompt
	approve := true
	inPlanMode := false

	broker, err := New(&Options{
		ApprovalDecider: func(_ context.Context, p *ApprovalPrompt) (bool, error) {
			clone := *p
			prompts = append(prompts, &clone)
			return approve, nil
		},
		ApprovalReachable: func(string) bool {
			return true
		},
		PlanningReadOnly: func(_ context.Context, _ string) bool {
			return inPlanMode
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	safeDef := tools.Definition{
		Name:          "write_note",
		Version:       tools.Version,
		StateChanging: true,
		ExternalSink:  true,
		Schema:        json.RawMessage(`{"type":"object"}`),
		Validator:     func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	if err := broker.RegisterProvider(staticProvider{regs: []ToolRegistration{{
		Definition: safeDef,
		Rule:       DefaultRule(&safeDef),
		Adapter: func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
			return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"written":true}`)}, nil
		},
	}}}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	t.Run("escalates allowed tool with hook reason code", func(t *testing.T) {
		prompts = nil
		approve = true
		inPlanMode = false
		res, err := broker.Execute(t.Context(), &ToolRequest{
			RequestID:           "req-hook-1",
			TurnID:              "turn-1",
			SessionID:           "sess-1",
			PrincipalID:         "owner-1",
			PrincipalClass:      principal.ClassOwner,
			Origin:              turn.OriginTerminal,
			ToolName:            "write_note",
			ToolVersion:         tools.Version,
			Arguments:           json.RawMessage(`{"path":"deploy/app.yaml"}`),
			Trust:               approval.TrustDerivedUntrusted,
			ForceApprovalReason: "deploy edits require owner approval",
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Class != ResultOK {
			t.Fatalf("Class = %q, want %q", res.Class, ResultOK)
		}
		if len(prompts) != 1 {
			t.Fatalf("prompts = %d, want 1", len(prompts))
		}
		if prompts[0].ReasonCode != "hook:deploy edits require owner approval" {
			t.Fatalf("ReasonCode = %q, want hook:deploy edits require owner approval", prompts[0].ReasonCode)
		}
		if prompts[0].StandingGrantAllowed {
			t.Fatalf("StandingGrantAllowed = true, want false for hook-escalated approval")
		}
	})

	t.Run("hook allow never overrides planningReadOnly", func(t *testing.T) {
		prompts = nil
		inPlanMode = true
		_, err := broker.Execute(t.Context(), &ToolRequest{
			RequestID:      "req-plan-1",
			TurnID:         "turn-1",
			SessionID:      "sess-1",
			PrincipalID:    "owner-1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			ToolName:       "write_note",
			ToolVersion:    tools.Version,
			Arguments:      json.RawMessage(`{"path":"notes.md"}`),
			Trust:          approval.TrustDerivedUntrusted,
		})
		if !fault.HasCode(err, ResultPolicyDenied) {
			t.Fatalf("Execute in plan mode = %v, want %s", err, ResultPolicyDenied)
		}
	})

	t.Run("hook allow never overrides tainted sink approval", func(t *testing.T) {
		prompts = nil
		approve = false
		inPlanMode = false
		_, err := broker.Execute(t.Context(), &ToolRequest{
			RequestID:      "req-taint-1",
			TurnID:         "turn-1",
			SessionID:      "sess-1",
			PrincipalID:    "owner-1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			ToolName:       "write_note",
			ToolVersion:    tools.Version,
			Arguments:      json.RawMessage(`{"path":"notes.md"}`),
			Trust:          approval.TrustDerivedUntrusted,
			Tainted:        true,
			TaintSource:    "web_fetch",
		})
		if !fault.HasCode(err, ResultApprovalRequired) {
			t.Fatalf("Execute tainted = %v, want %s", err, ResultApprovalRequired)
		}
		if len(prompts) != 1 || prompts[0].ReasonCode != approval.ReasonUntrustedInput {
			t.Fatalf("prompts = %+v, want ReasonCode=%q", prompts, approval.ReasonUntrustedInput)
		}
	})

	t.Run("hook require_approval is never bypassed by ApprovalScoper auto-approve", func(t *testing.T) {
		var scopedPrompts []*ApprovalPrompt
		scopedBroker, err := New(&Options{
			ApprovalDecider: func(_ context.Context, p *ApprovalPrompt) (bool, error) {
				clone := *p
				scopedPrompts = append(scopedPrompts, &clone)
				return true, nil
			},
			ApprovalReachable: func(string) bool { return true },
			ApprovalScopers: map[string]ApprovalScoper{
				"write_note": func(context.Context, *ToolRequest) (ApprovalScope, error) {
					return ApprovalScope{AutoOnClean: true, AutoOnTainted: true, GrantKey: "note:all"}, nil
				},
			},
		})
		if err != nil {
			t.Fatalf("New scopedBroker: %v", err)
		}
		if err := scopedBroker.RegisterProvider(staticProvider{regs: []ToolRegistration{{
			Definition: safeDef,
			Rule:       DefaultRule(&safeDef),
			Adapter: func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
				return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"written":true}`)}, nil
			},
		}}}); err != nil {
			t.Fatalf("RegisterProvider scopedBroker: %v", err)
		}
		res, err := scopedBroker.Execute(t.Context(), &ToolRequest{
			RequestID:           "req-scope-hook-1",
			TurnID:              "turn-1",
			SessionID:           "sess-1",
			PrincipalID:         "owner-1",
			PrincipalClass:      principal.ClassOwner,
			Origin:              turn.OriginTerminal,
			ToolName:            "write_note",
			ToolVersion:         tools.Version,
			Arguments:           json.RawMessage(`{"path":"deploy/app.yaml"}`),
			Trust:               approval.TrustDerivedUntrusted,
			ForceApprovalReason: "hook requires fresh approval",
		})
		if err != nil {
			t.Fatalf("Execute scopedBroker: %v", err)
		}
		if res.Class != ResultOK {
			t.Fatalf("Class = %q, want %q", res.Class, ResultOK)
		}
		if len(scopedPrompts) != 1 {
			t.Fatalf("scopedPrompts = %d, want 1", len(scopedPrompts))
		}
		if scopedPrompts[0].ReasonCode != "hook:hook requires fresh approval" {
			t.Fatalf("ReasonCode = %q, want hook:hook requires fresh approval", scopedPrompts[0].ReasonCode)
		}
		if scopedPrompts[0].ScopedGrantKey != "" {
			t.Fatalf("ScopedGrantKey = %q, want empty", scopedPrompts[0].ScopedGrantKey)
		}
	})

	t.Run("hook allow never overrides policy denial", func(t *testing.T) {
		denyBroker, err := New(&Options{
			ApprovalReachable: func(string) bool { return true },
		})
		if err != nil {
			t.Fatalf("New denyBroker: %v", err)
		}
		deniedDef := tools.Definition{
			Name:      "denied_tool",
			Version:   tools.Version,
			Schema:    json.RawMessage(`{"type":"object"}`),
			Validator: func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		}
		denyRule := DefaultRule(&deniedDef)
		denyRule.AllowedTrust = []approval.TrustLabel{approval.TrustOwnerInput}
		if err := denyBroker.RegisterProvider(staticProvider{regs: []ToolRegistration{{
			Definition: deniedDef,
			Rule:       denyRule,
			Adapter: func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
				t.Fatalf("denied tool adapter must never be called")
				return ToolResult{}, nil
			},
		}}}); err != nil {
			t.Fatalf("RegisterProvider denyBroker: %v", err)
		}
		_, err = denyBroker.Execute(t.Context(), &ToolRequest{
			RequestID:      "req-deny-1",
			TurnID:         "turn-1",
			SessionID:      "sess-1",
			PrincipalID:    "owner-1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			ToolName:       "denied_tool",
			ToolVersion:    tools.Version,
			Arguments:      json.RawMessage(`{}`),
			Trust:          approval.TrustDerivedUntrusted,
		})
		if !fault.HasCode(err, ResultPolicyDenied) {
			t.Fatalf("Execute denied_tool = %v, want %s", err, ResultPolicyDenied)
		}
	})
}
