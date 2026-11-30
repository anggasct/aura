package toolbroker

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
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

func TestDurableHTTPOriginUnattendedGateAndScoper(t *testing.T) {
	hosted := startHostedRuntime(t)
	bridge := &testDurableBridge{
		store:        durablesqlite.NewApprovalCardStore(hosted.db),
		reachable:    true,
		openedSignal: make(chan DurableApprovalOpenResult, 4),
	}
	broker, err := New(&Options{
		HostCapabilities: capabilitytest.Host(t),
		DurableApprovals: bridge,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	var scoperCalls atomic.Int32
	var autoOnClean atomic.Bool
	rule := probeRule("http_scoped_probe")
	rule.RequiresApproval = true
	probe := &probeTool{rule: rule}
	def := tools.Definition{
		Name:             "http_scoped_probe",
		Version:          tools.Version,
		Schema:           []byte(`{"type":"object"}`),
		RequiresApproval: true,
		NoStandingGrant:  true,
		Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	if err := broker.RegisterProvider(singleScopedProvider{
		reg: ToolRegistration{
			Definition: def,
			Adapter:    probe.adapter,
			Rule:       *rule,
			ApprovalScoper: func(context.Context, *ToolRequest) (ApprovalScope, error) {
				scoperCalls.Add(1)
				if autoOnClean.Load() {
					return ApprovalScope{AutoOnClean: true}, nil
				}
				return ApprovalScope{GrantKey: "cmd:ls", GrantLabel: "ls commands"}, nil
			},
		},
	}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	newReq := func(origin turn.Origin, unattended bool) *ToolRequest {
		req := probeRequest("http_scoped_probe")
		req.PrincipalID = principal.OwnerID
		req.PrincipalClass = principal.ClassOwner
		req.Origin = origin
		req.Unattended = unattended
		return req
	}

	if _, err := broker.Execute(t.Context(), newReq(turn.OriginHTTP, false)); !fault.HasCode(err, ResultApprovalRequired) {
		t.Fatalf("non-durable OriginHTTP err = %v, want approval_required", err)
	}

	var scheduleErr error
	hosted.run(t, func(ctx context.Context, inv durable.Invocation) error {
		_, scheduleErr = broker.Execute(inTurn(ctx, inv), newReq(turn.OriginSchedule, false))
		return nil
	})
	if !fault.HasCode(scheduleErr, ResultApprovalRequired) {
		t.Fatalf("durable OriginSchedule err = %v, want approval_required", scheduleErr)
	}

	var explicitUnattendedErr error
	hosted.run(t, func(ctx context.Context, inv durable.Invocation) error {
		_, explicitUnattendedErr = broker.Execute(inTurn(ctx, inv), newReq(turn.OriginHTTP, true))
		return nil
	})
	if !fault.HasCode(explicitUnattendedErr, ResultApprovalRequired) {
		t.Fatalf("durable explicit Unattended OriginHTTP err = %v, want approval_required", explicitUnattendedErr)
	}
	if scoperCalls.Load() != 0 {
		t.Fatalf("scoper called on refused unattended turns: %d, want 0", scoperCalls.Load())
	}

	autoOnClean.Store(true)
	var scopedAutoErr error
	hosted.run(t, func(ctx context.Context, inv durable.Invocation) error {
		_, scopedAutoErr = broker.Execute(inTurn(ctx, inv), newReq(turn.OriginHTTP, false))
		return nil
	})
	if scopedAutoErr != nil {
		t.Fatalf("durable reachable OriginHTTP scoped auto-allow err = %v, want nil", scopedAutoErr)
	}
	if scoperCalls.Load() != 1 {
		t.Fatalf("scoperCalls after scoped auto-allow = %d, want 1", scoperCalls.Load())
	}

	autoOnClean.Store(false)
	var durableHTTPErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		hosted.run(t, func(ctx context.Context, inv durable.Invocation) error {
			_, durableHTTPErr = broker.Execute(inTurn(ctx, inv), newReq(turn.OriginHTTP, false))
			return nil
		})
	}()

	var opened DurableApprovalOpenResult
	select {
	case opened = <-bridge.openedSignal:
	case <-done:
		t.Fatalf("durable HTTP run exited before opening card: err=%v", durableHTTPErr)
	}
	bridge.mu.Lock()
	prompt := bridge.lastPrompt
	bridge.mu.Unlock()
	if prompt == nil || prompt.ScopedGrantKey != "cmd:ls" || prompt.ScopedGrantLabel != "ls commands" {
		t.Fatalf("durable HTTP prompt = %+v, want ScopedGrantKey=cmd:ls ScopedGrantLabel='ls commands'", prompt)
	}
	payload, err := (&durable.ApprovalDecisionPayload{
		Decision:        durable.ApprovalDecisionApproved,
		ArgumentsDigest: prompt.ArgumentsDigest,
		PreviewDigest:   prompt.PreviewDigest,
		ResolvedBy:      principal.OwnerID,
		ResolvedAt:      time.Now().UTC(),
	}).Encode()
	if err != nil {
		t.Fatalf("encode approval payload: %v", err)
	}
	if err := hosted.rt.ResolveApproval(t.Context(), durable.ResolveApprovalRequest{
		ApprovalID: opened.ApprovalID,
		Payload:    payload,
	}); err != nil {
		t.Fatalf("ResolveApproval: %v", err)
	}
	<-done
	if durableHTTPErr != nil {
		t.Fatalf("durable reachable OriginHTTP approval flow err = %v, want nil", durableHTTPErr)
	}
}
