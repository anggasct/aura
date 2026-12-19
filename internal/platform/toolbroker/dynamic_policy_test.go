package toolbroker

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type staticToolProvider struct {
	regs []ToolRegistration
}

func (p staticToolProvider) Tools() []ToolRegistration { return p.regs }

func TestExternalDispatchPropagatesEffectIntentID(t *testing.T) {
	executor := newBrokerEffectExecutor(t)
	var seenIntentID string
	var attempts int
	def := tools.Definition{
		Name:             "aura_nodes_capture_test",
		Version:          tools.Version,
		Operation:        "nodes.capture",
		Risk:             tools.RiskRead,
		ExternalDispatch: true,
		Schema:           json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string"}},"additionalProperties":false}`),
		Validator: func(raw json.RawMessage) (json.RawMessage, error) {
			return raw, nil
		},
	}
	if err := def.ApplyOperationFlags(); err != nil {
		t.Fatalf("ApplyOperationFlags: %v", err)
	}
	if def.Effectful {
		t.Fatalf("expected Effectful == false on RiskRead with ExternalDispatch")
	}

	broker, err := newFixtureBrokerOrErr(t, &Options{
		HostCapabilities: capabilitytest.Host(t),
		Effects:          executor,
		Retry: RetryConfig{
			Enabled:     true,
			MaxAttempts: 3,
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rule := DefaultRule(&def)
	if err := broker.RegisterProvider(staticToolProvider{regs: []ToolRegistration{{
		Definition: def,
		Rule:       rule,
		Adapter: func(_ context.Context, req *ToolRequest, _ approval.Constraints) (ToolResult, error) {
			attempts++
			seenIntentID = req.EffectIntentID
			return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"artifact_id":"art_1"}`)}, nil
		},
	}}}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	req := &ToolRequest{
		RequestID:      "req-ext-1",
		TurnID:         "turn-1",
		SessionID:      "session-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "default",
		ToolName:       def.Name,
		ToolVersion:    def.Version,
		Arguments:      json.RawMessage(`{"kind":"photo"}`),
		Trust:          approval.TrustOwnerInput,
		Deadline:       time.Now().Add(time.Minute),
		IdempotencyKey: "idem-ext-1",
		EventSequence:  1,
		Origin:         turn.OriginTerminal,
	}
	res, err := broker.Execute(t.Context(), req)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Class != ResultOK || attempts != 1 {
		t.Fatalf("res = %+v, attempts = %d", res, attempts)
	}
	if seenIntentID == "" {
		t.Fatalf("expected non-empty EffectIntentID propagated to adapter")
	}
	intents, err := executor.Journal().ListByState(t.Context(), effect.StateSucceeded, 0)
	if err != nil {
		t.Fatalf("ListByState: %v", err)
	}
	if len(intents) != 1 || intents[0].ID != seenIntentID {
		t.Fatalf("intents = %+v, want ID %q", intents, seenIntentID)
	}

	failAttempts := 0
	failDef := def
	failDef.Name = "aura_nodes_capture_unknown"
	failRule := DefaultRule(&failDef)
	if err := broker.RegisterProvider(staticToolProvider{regs: []ToolRegistration{{
		Definition: failDef,
		Rule:       failRule,
		Adapter: func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
			failAttempts++
			return ToolResult{}, errors.New("socket closed mid-flight")
		},
	}}}); err != nil {
		t.Fatalf("RegisterProvider unknown: %v", err)
	}
	req2 := *req
	req2.RequestID = "req-ext-2"
	req2.ToolName = failDef.Name
	req2.IdempotencyKey = "idem-ext-2"
	req2.EventSequence = 2
	if _, err := broker.Execute(t.Context(), &req2); err == nil {
		t.Fatalf("expected error on unknown post-dispatch failure")
	}
	if failAttempts != 1 {
		t.Fatalf("expected zero retries for ExternalDispatch, got %d attempts", failAttempts)
	}
	unknowns, err := executor.Journal().ListByState(t.Context(), effect.StateUnknown, 0)
	if err != nil {
		t.Fatalf("ListByState unknown: %v", err)
	}
	if len(unknowns) != 1 || unknowns[0].Operation != failDef.Name {
		t.Fatalf("unknowns = %+v", unknowns)
	}
}

func TestDynamicPolicyRunsBeforePreviewAndTightensOnly(t *testing.T) {
	executor := newBrokerEffectExecutor(t)
	previewCalled := false
	destructiveDef := tools.Definition{
		Name:          "aura_nodes_delete_test",
		Version:       tools.Version,
		Operation:     "nodes.delete",
		Risk:          tools.RiskDestructive,
		FreshApproval: true,
		Schema:        json.RawMessage(`{"type":"object","properties":{"item_id":{"type":"string"}},"additionalProperties":false}`),
		Validator: func(raw json.RawMessage) (json.RawMessage, error) {
			return raw, nil
		},
	}
	if err := destructiveDef.ApplyOperationFlags(); err != nil {
		t.Fatalf("ApplyOperationFlags destructive: %v", err)
	}

	readDef := tools.Definition{
		Name:             "aura_nodes_capture_policy",
		Version:          tools.Version,
		Operation:        "nodes.capture",
		Risk:             tools.RiskRead,
		ExternalDispatch: true,
		Schema:           json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string"}},"additionalProperties":false}`),
		Validator: func(raw json.RawMessage) (json.RawMessage, error) {
			return raw, nil
		},
	}
	if err := readDef.ApplyOperationFlags(); err != nil {
		t.Fatalf("ApplyOperationFlags read: %v", err)
	}

	var capturedPrompt *ApprovalPrompt
	broker, err := newFixtureBrokerOrErr(t, &Options{
		HostCapabilities:  capabilitytest.Host(t),
		Effects:           executor,
		ApprovalReachable: func(string) bool { return true },
		ApprovalDecider: func(_ context.Context, prompt *ApprovalPrompt) (bool, error) {
			p := *prompt
			capturedPrompt = &p
			return true, nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	denyErr := NotPerformed("node_offline", errorf(ResultExecutionFailed, "device is offline"))
	if err := broker.RegisterProvider(staticToolProvider{regs: []ToolRegistration{
		{
			Definition: destructiveDef,
			Rule:       DefaultRule(&destructiveDef),
			Preview: func(_ context.Context, _ *ToolRequest) (Preview, error) {
				previewCalled = true
				return Preview{Lines: []string{"delete item"}}, nil
			},
			DynamicPolicy: func(_ context.Context, _ *ToolRequest) (DynamicPolicyDecision, error) {
				return DynamicPolicyDecision{Outcome: DynamicPolicyDeny, DenyErr: denyErr}, nil
			},
			Adapter: func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
				return ToolResult{Class: ResultOK, Output: json.RawMessage(`{}`)}, nil
			},
		},
		{
			Definition: readDef,
			Rule:       DefaultRule(&readDef),
			DynamicPolicy: func(_ context.Context, _ *ToolRequest) (DynamicPolicyDecision, error) {
				return DynamicPolicyDecision{
					Outcome:         DynamicPolicyRequireApproval,
					ReasonCode:      "node_policy_ask_each_time",
					NoStandingGrant: true,
					PreviewLines:    []string{"Device: Pixel 9", "Capability: camera.capture"},
				}, nil
			},
			Adapter: func(_ context.Context, _ *ToolRequest, _ approval.Constraints) (ToolResult, error) {
				return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
			},
		},
	}}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	baseReq := &ToolRequest{
		RequestID:      "req-dp-1",
		TurnID:         "turn-1",
		SessionID:      "session-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "default",
		ToolName:       destructiveDef.Name,
		ToolVersion:    destructiveDef.Version,
		Arguments:      json.RawMessage(`{"item_id":"ev_1"}`),
		Trust:          approval.TrustOwnerInput,
		Deadline:       time.Now().Add(time.Minute),
		IdempotencyKey: "idem-dp-1",
		EventSequence:  1,
		Origin:         turn.OriginTerminal,
	}
	_, err = broker.Execute(t.Context(), baseReq)
	if err == nil {
		t.Fatalf("expected deny error from DynamicPolicy")
	}
	if previewCalled {
		t.Fatalf("expected DynamicPolicy to fail before preview runs")
	}
	if code, ok := fault.CodeString(err); !ok || code == "" {
		t.Fatalf("expected coded error, got %v", err)
	}

	readReq := *baseReq
	readReq.RequestID = "req-dp-2"
	readReq.ToolName = readDef.Name
	readReq.Arguments = json.RawMessage(`{"kind":"photo"}`)
	readReq.IdempotencyKey = "idem-dp-2"
	readReq.EventSequence = 2
	res, err := broker.Execute(t.Context(), &readReq)
	if err != nil {
		t.Fatalf("Execute read with ask_each_time: %v", err)
	}
	if res.Class != ResultOK {
		t.Fatalf("res = %+v", res)
	}
	if capturedPrompt == nil {
		t.Fatalf("expected approval prompt for DynamicPolicy RequireApproval on RiskRead")
	}
	if capturedPrompt.StandingGrantAllowed {
		t.Fatalf("expected StandingGrantAllowed == false when NoStandingGrant is set")
	}
	if capturedPrompt.ReasonCode != "node_policy_ask_each_time" {
		t.Fatalf("ReasonCode = %q, want node_policy_ask_each_time", capturedPrompt.ReasonCode)
	}
	if !strings.Contains(capturedPrompt.Arguments, "Device: Pixel 9") {
		t.Fatalf("expected merged PreviewLines in prompt Arguments, got %q", capturedPrompt.Arguments)
	}
}
