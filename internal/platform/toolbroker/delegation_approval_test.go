package toolbroker

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type staticDelegationProvider struct {
	reg ToolRegistration
}

func (p staticDelegationProvider) Tools() []ToolRegistration {
	return []ToolRegistration{p.reg}
}

func TestOriginChildDisablesStandingGrantsAndScreensDelegationSecrets(t *testing.T) {
	t.Parallel()
	var captured *ApprovalPrompt
	def := tools.Definition{
		Name:             "write_note",
		Version:          tools.Version,
		Effectful:        false,
		RequiresApproval: true,
		Schema:           json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"],"additionalProperties":false}`),
		Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	broker, err := New(&Options{
		Secrets: []string{"super-secret-token-xyz"},
		ApprovalDecider: func(_ context.Context, prompt *ApprovalPrompt) (bool, error) {
			copied := *prompt
			captured = &copied
			return true, nil
		},
	})
	if err != nil {
		t.Fatalf("New broker: %v", err)
	}
	if err := broker.RegisterProvider(staticDelegationProvider{
		reg: ToolRegistration{
			Definition: def,
			Rule: approval.Rule{
				ToolName:         def.Name,
				ToolVersion:      def.Version,
				RequiresApproval: true,
				AllowedTrust:     []approval.TrustLabel{approval.TrustDerivedUntrusted},
				Constraints:      approval.Constraints{MaxOutputBytes: 4096, Timeout: time.Minute},
			},
			Adapter: func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
			},
		},
	}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	req := &ToolRequest{
		RequestID:      "req-child-1",
		TurnID:         "ch_1:g1",
		SessionID:      "child:ch_1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "finance",
		Origin:         turn.OriginChild,
		ToolName:       def.Name,
		ToolVersion:    def.Version,
		Arguments:      json.RawMessage(`{"text":"hello"}`),
		Trust:          approval.TrustDerivedUntrusted,
		Deadline:       time.Now().Add(time.Minute),
		Delegation: &turn.DelegationContext{
			ChildID:           "ch_1",
			ParentSessionID:   "sess-parent",
			ParentAgentID:     "main",
			SpecialistAgentID: "finance",
			SpecialistName:    "Finance",
			TaskSummary:       "Update ledger",
			ParentOrigin:      turn.OriginHTTP,
		},
	}
	if _, err := broker.Execute(t.Context(), req); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if captured == nil {
		t.Fatal("expected ApprovalDecider to receive prompt")
	}
	if captured.StandingGrantAllowed {
		t.Fatal("StandingGrantAllowed = true on OriginChild, want false")
	}
	if captured.Delegation == nil || captured.Delegation.SpecialistAgentID != "finance" || captured.Delegation.TaskSummary != "Update ledger" {
		t.Fatalf("captured Delegation = %+v, want finance / Update ledger", captured.Delegation)
	}

	secretPrompt := &ApprovalPrompt{
		ToolName:  def.Name,
		Arguments: `{"text":"safe"}`,
		Delegation: &turn.DelegationContext{
			SpecialistName: "Finance",
			TaskSummary:    "use super-secret-token-xyz now",
		},
	}
	if err := broker.screenApprovalText(def.Name, secretPrompt); !fault.HasCode(err, ResultPolicyDenied) {
		t.Fatalf("screenApprovalText(secret in delegation) = %v, want %q", err, ResultPolicyDenied)
	}
}
