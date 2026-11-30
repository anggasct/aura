package toolbroker

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
)

func TestApprovalScoperDurableReplayAndDigestBinding(t *testing.T) {
	hosted := startHostedRuntime(t)
	var scoperCalls atomic.Int32
	broker := newProbeBroker(t)
	rule := probeRule("scoped_probe")
	rule.RequiresApproval = true
	probe := &probeTool{rule: rule}
	def := tools.Definition{
		Name:             "scoped_probe",
		Version:          tools.Version,
		Schema:           []byte(`{"type":"object"}`),
		RequiresApproval: true,
		Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	if err := broker.RegisterProvider(singleScopedProvider{
		reg: ToolRegistration{
			Definition: def,
			Adapter:    probe.adapter,
			Rule:       *rule,
			ApprovalScoper: func(context.Context, *ToolRequest) (ApprovalScope, error) {
				scoperCalls.Add(1)
				return ApprovalScope{AutoOnTainted: true, AutoOnClean: true}, nil
			},
		},
	}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	var firstErr error
	key := hosted.run(t, func(ctx context.Context, inv durable.Invocation) error {
		scoped := inTurn(ctx, inv)
		req := probeRequest("scoped_probe")
		req.PrincipalID = principal.OwnerID
		req.PrincipalClass = principal.ClassOwner
		req.Origin = "terminal"
		_, firstErr = broker.Execute(scoped, req)
		return nil
	})
	if firstErr != nil {
		t.Fatalf("durable scoped execute: %v", firstErr)
	}
	if scoperCalls.Load() != 1 {
		t.Fatalf("scoperCalls = %d, want 1", scoperCalls.Load())
	}

	foundScopeAction := false
	var recordedScopeRaw []byte
	for _, row := range hosted.actionRows(t, key) {
		if strings.HasSuffix(row.key, "approval-scope") {
			foundScopeAction = true
			recordedScopeRaw = row.result
		}
	}
	if !foundScopeAction {
		t.Fatalf("expected recorded approval-scope action for run %s", key)
	}

	var positiveReplayErr error
	hosted.run(t, func(ctx context.Context, inv durable.Invocation) error {
		scoped := inTurn(ctx, inv)
		slot := callSlot(scoped)
		_, _ = inv.RunAction(ctx, slot.Action("approval-scope"), func(context.Context) ([]byte, error) {
			return recordedScopeRaw, nil
		})
		req := probeRequest("scoped_probe")
		req.PrincipalID = principal.OwnerID
		req.PrincipalClass = principal.ClassOwner
		req.Origin = "terminal"
		_, positiveReplayErr = broker.Execute(scoped, req)
		return nil
	})
	if positiveReplayErr != nil {
		t.Fatalf("positive approval-scope replay err = %v, want nil", positiveReplayErr)
	}
	if scoperCalls.Load() != 1 {
		t.Fatalf("positive replay re-invoked scoper: calls = %d, want 1", scoperCalls.Load())
	}

	rawBad, err := json.Marshal(approvalScopeRecord{
		Scope:         ApprovalScope{AutoOnTainted: true},
		RequestDigest: "mismatched-digest",
	})
	if err != nil {
		t.Fatal(err)
	}
	var replayErr error
	hosted.run(t, func(ctx context.Context, inv durable.Invocation) error {
		scoped := inTurn(ctx, inv)
		slot := callSlot(scoped)
		_, _ = inv.RunAction(ctx, slot.Action("approval-scope"), func(context.Context) ([]byte, error) {
			return rawBad, nil
		})
		req := probeRequest("scoped_probe")
		req.PrincipalID = principal.OwnerID
		req.PrincipalClass = principal.ClassOwner
		req.Origin = "terminal"
		_, replayErr = broker.Execute(scoped, req)
		return nil
	})
	if !fault.HasCode(replayErr, ResultPolicyDenied) {
		t.Fatalf("mismatched approval-scope RequestDigest err = %v, want policy_denied", replayErr)
	}

	broker.UnregisterTool("scoped_probe", def.Version)
	broker.mu.RLock()
	_, stillRegistered := broker.scopers["scoped_probe"]
	broker.mu.RUnlock()
	if stillRegistered {
		t.Fatal("UnregisterTool left approval scoper registered")
	}
}

type singleScopedProvider struct {
	reg ToolRegistration
}

func (p singleScopedProvider) Tools() []ToolRegistration {
	return []ToolRegistration{p.reg}
}
