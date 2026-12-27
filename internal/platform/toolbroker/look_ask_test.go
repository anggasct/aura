package toolbroker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type extraToolProvider struct {
	regs []ToolRegistration
}

func (p *extraToolProvider) Tools() []ToolRegistration { return p.regs }

func TestAccessLookAndDenyAutomationMutationsAndDryRunCapture(t *testing.T) {
	t.Parallel()
	rh := newReliefBroker(t, TaintedLimits{Fetches: 5, Queries: 5}, func(string) bool { return true }, nil)

	noopValidate := func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }
	extraDefs := []tools.Definition{
		{Name: "browser_navigate", Version: "v1", ExternalSink: true, Schema: json.RawMessage(`{"type":"object","additionalProperties":true}`), Validator: noopValidate},
		{Name: "code_execute", Version: "v1", Effectful: true, Schema: json.RawMessage(`{"type":"object","additionalProperties":true}`), Validator: noopValidate},
		{Name: "aura_cron_add", Version: "v1", Operation: "cron.add", Risk: tools.RiskTrustGrant, Effectful: true, RequiresApproval: true, NoStandingGrant: true, ExactDisplay: true, OptIn: true, OwnerOptIn: true, Schema: json.RawMessage(`{"type":"object","additionalProperties":true}`), Validator: noopValidate},
		{Name: "aura_reminder_add", Version: "v1", Operation: "reminder.add", Risk: tools.RiskChange, Effectful: true, ExactDisplay: true, OptIn: true, OwnerOptIn: true, Schema: json.RawMessage(`{"type":"object","additionalProperties":true}`), Validator: noopValidate},
		{Name: "plugin_unverified_read", Version: "v1", Plugin: &tools.PluginRef{ID: "thirdparty"}, Schema: json.RawMessage(`{"type":"object","additionalProperties":true}`), Validator: noopValidate},
	}
	regs := make([]ToolRegistration, 0, len(extraDefs))
	for i := range extraDefs {
		d := extraDefs[i]
		var prev Previewer
		if d.Risk == tools.RiskTrustGrant {
			prev = func(context.Context, *ToolRequest) (Preview, error) {
				return Preview{Lines: []string{"preview"}, Digest: "d1"}, nil
			}
		}
		regs = append(regs, ToolRegistration{
			Definition:    d,
			Preview:       prev,
			ArgumentCheck: func(json.RawMessage) error { return nil },
			Rule: approval.Rule{
				ToolName:         d.Name,
				ToolVersion:      d.Version,
				RequiresApproval: d.RequiresApproval,
				AllowedTrust:     []approval.TrustLabel{approval.TrustOwnerInput, approval.TrustDerivedUntrusted},
			},
			Adapter: func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				rh.calls[d.Name]++
				return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"executed":true}`)}, nil
			},
		})
	}
	if err := rh.broker.RegisterProvider(&extraToolProvider{regs: regs}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	lookRestriction := &turn.ToolRestriction{
		AccessLook:              true,
		DenyAutomationMutations: true,
		AllowReadOnlyExec:       false,
	}
	lookCtx := turn.WithToolRestriction(t.Context(), lookRestriction)

	denied := []struct {
		name string
		args string
	}{
		{name: "write_file", args: `{"path":"out.txt","content":"hi"}`},
		{name: "browser_navigate", args: `{}`},
		{name: "code_execute", args: `{}`},
		{name: "exec", args: `{"command":["echo","hi"]}`},
		{name: "aura_cron_add", args: `{}`},
		{name: "aura_reminder_add", args: `{}`},
		{name: "plugin_unverified_read", args: `{}`},
	}
	for idx, tc := range denied {
		_, err := rh.broker.Execute(lookCtx, &ToolRequest{
			RequestID:      "req-deny-" + tc.name,
			IdempotencyKey: "key-deny-" + tc.name,
			EventSequence:  uint64(idx + 1),
			SessionID:      "cron:job-1",
			TurnID:         "turn-look-1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginSchedule,
			Trust:          approval.TrustOwnerInput,
			ToolName:       tc.name,
			ToolVersion:    "v1",
			Arguments:      json.RawMessage(tc.args),
		})
		if !fault.HasCode(err, ResultPolicyDenied) {
			t.Errorf("AccessLook %s err = %v, want %s", tc.name, err, ResultPolicyDenied)
		}
		if rh.calls[tc.name] != 0 {
			t.Errorf("AccessLook %s adapter was invoked %d times, want 0", tc.name, rh.calls[tc.name])
		}
	}

	allowedRes, err := rh.broker.Execute(lookCtx, &ToolRequest{
		RequestID:      "req-allow-read",
		IdempotencyKey: "key-allow-read",
		EventSequence:  20,
		SessionID:      "cron:job-1",
		TurnID:         "turn-look-2",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginSchedule,
		Trust:          approval.TrustOwnerInput,
		ToolName:       "read_file",
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(`{"path":"notes.txt"}`),
	})
	if err != nil || allowedRes.Class != ResultOK {
		t.Fatalf("AccessLook read_file = (%s, %v), want ok", allowedRes.Class, err)
	}

	noReliefCtx := turn.WithToolRestriction(t.Context(), &turn.ToolRestriction{
		AccessLook:                true,
		DenyAutomationMutations:   true,
		DisableBoundedQueryRelief: true,
	})
	_, err = rh.broker.Execute(noReliefCtx, &ToolRequest{
		RequestID:      "req-no-relief",
		IdempotencyKey: "key-no-relief",
		EventSequence:  21,
		SessionID:      "cron:job-1",
		TurnID:         "turn-look-3",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginSchedule,
		Trust:          approval.TrustDerivedUntrusted,
		ToolName:       "web_search",
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(`{"query":"weather"}`),
		Tainted:        true,
	})
	if err == nil {
		t.Errorf("DisableBoundedQueryRelief=true allowed tainted web_search without error/refusal")
	}

	tel := turn.NewRunTelemetry()
	dryCtx := turn.WithRunTelemetry(turn.WithToolRestriction(t.Context(), &turn.ToolRestriction{
		AccessLook:              true,
		DryRunCapture:           true,
		DenyAutomationMutations: true,
	}), tel)
	dryRes, err := rh.broker.Execute(dryCtx, &ToolRequest{
		RequestID:      "req-dry-1",
		IdempotencyKey: "key-dry-1",
		EventSequence:  99,
		SessionID:      "cron:job-1",
		TurnID:         "turn-dry-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginSchedule,
		Trust:          approval.TrustOwnerInput,
		ToolName:       "write_file",
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(`{"path":"out.txt","content":"hi"}`),
	})
	if err != nil {
		t.Fatalf("DryRunCapture Execute: %v", err)
	}
	if dryRes.Class != ResultOK || !strings.Contains(string(dryRes.Output), "not done in a test") {
		t.Fatalf("DryRunCapture result = (%s, %s), want synthetic dry_run output", dryRes.Class, string(dryRes.Output))
	}
	if rh.calls["write_file"] != 0 {
		t.Errorf("DryRunCapture executed write_file adapter %d times, want 0", rh.calls["write_file"])
	}
	snap := tel.Snapshot()
	if len(snap.WouldAsk) != 1 || snap.WouldAsk[0] != "write_file" {
		t.Errorf("DryRunCapture WouldAsk = %v, want [write_file]", snap.WouldAsk)
	}
}

func TestAccessAskDisablesBypassAndRecordsTelemetryRefusals(t *testing.T) {
	t.Parallel()
	rh := newReliefBroker(t, TaintedLimits{Fetches: 5, Queries: 5}, func(string) bool { return true }, nil)
	rh.broker.approvalMode = func(context.Context, principal.Class, turn.Origin) security.ApprovalMode {
		return security.ApprovalModeBypass
	}
	rh.answer = false

	tel := turn.NewRunTelemetry()
	askCtx := turn.WithRunTelemetry(turn.WithToolRestriction(t.Context(), &turn.ToolRestriction{
		AccessAsk:               true,
		DenyAutomationMutations: true,
		MaxParkedRunsPerOwner:   10,
		ParkedWaitUntil:         time.Now().Add(time.Hour),
	}), tel)
	_, err := rh.broker.Execute(askCtx, &ToolRequest{
		RequestID:      "req-ask-1",
		IdempotencyKey: "key-ask-1",
		EventSequence:  1,
		SessionID:      "cron:job-ask",
		TurnID:         "turn-ask-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginSchedule,
		Trust:          approval.TrustOwnerInput,
		ToolName:       "write_file",
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(`{"path":"out.txt","content":"hi"}`),
	})
	if err == nil || rh.prompts != 1 {
		t.Fatalf("AccessAsk must disable bypass and prompt owner: err=%v prompts=%d", err, rh.prompts)
	}
	if snap := tel.Snapshot(); snap.ToolRefusalCount == 0 {
		t.Errorf("denied tool under AccessAsk did not increment ToolRefusalCount: %+v", snap)
	}
}

func TestDryRunBypassCapturesExecAndAccessLookAllowsReadOnlyExec(t *testing.T) {
	t.Parallel()
	rh := newReliefBroker(t, TaintedLimits{Fetches: 5, Queries: 5}, func(string) bool { return true }, nil)
	rh.broker.approvalMode = func(context.Context, principal.Class, turn.Origin) security.ApprovalMode {
		return security.ApprovalModeBypass
	}

	tel := turn.NewRunTelemetry()
	dryCtx := turn.WithRunTelemetry(turn.WithToolRestriction(t.Context(), &turn.ToolRestriction{
		AccessLook:              true,
		DryRunCapture:           true,
		AllowReadOnlyExec:       true,
		DenyAutomationMutations: true,
	}), tel)
	dryRes, err := rh.broker.Execute(dryCtx, &ToolRequest{
		RequestID:      "req-dry-exec",
		IdempotencyKey: "key-dry-exec",
		EventSequence:  1,
		SessionID:      "cron:test:t1",
		TurnID:         "turn-dry-exec",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginSchedule,
		Trust:          approval.TrustOwnerInput,
		ToolName:       "exec",
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(`{"command":["ls"]}`),
	})
	if err != nil {
		t.Fatalf("DryRunCapture exec under bypass err = %v", err)
	}
	if dryRes.Class != ResultOK || !strings.Contains(string(dryRes.Output), "not done in a test") {
		t.Fatalf("DryRunCapture exec result = (%s, %s)", dryRes.Class, string(dryRes.Output))
	}
	if rh.calls["exec"] != 0 {
		t.Fatalf("DryRunCapture executed exec %d times, want 0", rh.calls["exec"])
	}
	snap := tel.Snapshot()
	if snap.ToolRefusalCount != 0 {
		t.Errorf("DryRunCapture exec incremented ToolRefusalCount = %d, want 0", snap.ToolRefusalCount)
	}
	if len(snap.WouldAsk) != 1 || snap.WouldAsk[0] != "exec" {
		t.Errorf("DryRunCapture exec WouldAsk = %v, want [exec]", snap.WouldAsk)
	}

	rhDefault := newReliefBroker(t, TaintedLimits{Fetches: 5, Queries: 5}, func(string) bool { return true }, nil)
	lookExecCtx := turn.WithToolRestriction(t.Context(), &turn.ToolRestriction{
		AccessLook:              true,
		AllowReadOnlyExec:       true,
		DenyAutomationMutations: true,
	})
	res, err := rhDefault.broker.Execute(lookExecCtx, &ToolRequest{
		RequestID:      "req-look-exec",
		IdempotencyKey: "key-look-exec",
		EventSequence:  2,
		SessionID:      "session-1",
		TurnID:         "turn-look-exec",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginSchedule,
		Trust:          approval.TrustOwnerInput,
		ToolName:       "exec",
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(`{"command":["ls"]}`),
		Capabilities:   []string{"exec-linux"},
	})
	if err != nil || res.Class != ResultOK || rhDefault.calls["exec"] != 1 {
		t.Fatalf("AccessLook read-only exec = (%s, %v, calls=%d), want ok with 1 call", res.Class, err, rhDefault.calls["exec"])
	}

	_, err = rhDefault.broker.Execute(lookExecCtx, &ToolRequest{
		RequestID:      "req-look-exec-tainted",
		IdempotencyKey: "key-look-exec-tainted",
		EventSequence:  3,
		SessionID:      "session-1",
		TurnID:         "turn-look-exec-tainted",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginSchedule,
		Trust:          approval.TrustDerivedUntrusted,
		Tainted:        true,
		ToolName:       "exec",
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(`{"command":["ls"]}`),
		Capabilities:   []string{"exec-linux"},
	})
	if err == nil {
		t.Errorf("tainted AccessLook exec succeeded unexpectedly; must fail closed")
	}
}

func TestAccessAskParksNonAutomationOpsAndEnforcesSyncParkedLimitAndDeadline(t *testing.T) {
	t.Parallel()
	rh := newReliefBroker(t, TaintedLimits{Fetches: 5, Queries: 5}, func(string) bool { return false }, nil)
	noopValidate := func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }
	extraDefs := []tools.Definition{
		{Name: "aura_memory_forget", Version: "v1", Operation: "memory.forget", Risk: tools.RiskDestructive, Effectful: true, StateChanging: true, RequiresApproval: true, NoStandingGrant: true, ExactDisplay: true, OptIn: true, OwnerOptIn: true, Schema: json.RawMessage(`{"type":"object","additionalProperties":true}`), Validator: noopValidate},
		{Name: "aura_cron_add", Version: "v1", Operation: "cron.add", Risk: tools.RiskTrustGrant, Effectful: true, RequiresApproval: true, NoStandingGrant: true, ExactDisplay: true, OptIn: true, OwnerOptIn: true, Schema: json.RawMessage(`{"type":"object","additionalProperties":true}`), Validator: noopValidate},
	}
	regs := make([]ToolRegistration, 0, len(extraDefs))
	for i := range extraDefs {
		d := extraDefs[i]
		regs = append(regs, ToolRegistration{
			Definition: d,
			Preview: func(context.Context, *ToolRequest) (Preview, error) {
				return Preview{Lines: []string{"preview " + d.Name}, Digest: "digest-" + d.Name}, nil
			},
			ArgumentCheck: func(json.RawMessage) error { return nil },
			Rule: approval.Rule{
				ToolName:         d.Name,
				ToolVersion:      d.Version,
				RequiresApproval: true,
				AllowedTrust:     []approval.TrustLabel{approval.TrustOwnerInput, approval.TrustDerivedUntrusted},
			},
			Adapter: func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				rh.calls[d.Name]++
				return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
			},
		})
	}
	if err := rh.broker.RegisterProvider(&extraToolProvider{regs: regs}); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	rh.answer = true

	askCtx := turn.WithToolRestriction(t.Context(), &turn.ToolRestriction{
		AccessAsk:               true,
		DenyAutomationMutations: true,
		MaxParkedRunsPerOwner:   1,
		ParkedWaitUntil:         time.Now().Add(time.Hour),
	})
	res, err := rh.broker.Execute(askCtx, &ToolRequest{
		RequestID:      "req-ask-op",
		IdempotencyKey: "key-ask-op",
		EventSequence:  1,
		SessionID:      "session-1",
		TurnID:         "turn-ask-op",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginSchedule,
		Trust:          approval.TrustOwnerInput,
		ToolName:       "aura_memory_forget",
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(`{"query":"old"}`),
	})
	if err != nil || res.Class != ResultOK || rh.prompts != 1 {
		t.Fatalf("AccessAsk non-automation destructive op = (%s, %v, prompts=%d), want ok after 1 prompt", res.Class, err, rh.prompts)
	}

	_, err = rh.broker.Execute(askCtx, &ToolRequest{
		RequestID:      "req-ask-cron-add",
		IdempotencyKey: "key-ask-cron-add",
		EventSequence:  2,
		SessionID:      "session-1",
		TurnID:         "turn-ask-op2",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginSchedule,
		Trust:          approval.TrustOwnerInput,
		ToolName:       "aura_cron_add",
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(`{}`),
	})
	if !fault.HasCode(err, ResultPolicyDenied) {
		t.Errorf("AccessAsk aura_cron_add err = %v, want policy_denied", err)
	}

	expiredCtx := turn.WithToolRestriction(t.Context(), &turn.ToolRestriction{
		AccessAsk:               true,
		DenyAutomationMutations: true,
		MaxParkedRunsPerOwner:   5,
		ParkedWaitUntil:         time.Now().Add(-time.Minute),
	})
	_, err = rh.broker.Execute(expiredCtx, &ToolRequest{
		RequestID:      "req-ask-expired",
		IdempotencyKey: "key-ask-expired",
		EventSequence:  3,
		SessionID:      "session-1",
		TurnID:         "turn-ask-exp",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginSchedule,
		Trust:          approval.TrustOwnerInput,
		ToolName:       "write_file",
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(`{"path":"a.txt","content":"hi"}`),
	})
	if !fault.HasCode(err, ResultDeadlineExceeded) {
		t.Errorf("expired ParkedWaitUntil sync err = %v, want %s", err, ResultDeadlineExceeded)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	rh.broker.decider = func(ctx context.Context, prompt *ApprovalPrompt) (bool, error) {
		if prompt.ExpiresAt.IsZero() {
			t.Errorf("sync parked approval prompt missing ExpiresAt")
		}
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			t.Errorf("sync parked decider ctx missing deadline")
		}
		close(entered)
		<-release
		return true, nil
	}
	doneFirst := make(chan error, 1)
	go func() {
		_, e := rh.broker.Execute(askCtx, &ToolRequest{
			RequestID:      "req-park-1",
			IdempotencyKey: "key-park-1",
			EventSequence:  4,
			SessionID:      "session-1",
			TurnID:         "turn-p1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginSchedule,
			Trust:          approval.TrustOwnerInput,
			ToolName:       "write_file",
			ToolVersion:    "v1",
			Arguments:      json.RawMessage(`{"path":"p1.txt","content":"1"}`),
		})
		doneFirst <- e
	}()
	<-entered
	_, errSecond := rh.broker.Execute(askCtx, &ToolRequest{
		RequestID:      "req-park-2",
		IdempotencyKey: "key-park-2",
		EventSequence:  5,
		SessionID:      "session-1",
		TurnID:         "turn-p2",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginSchedule,
		Trust:          approval.TrustOwnerInput,
		ToolName:       "write_file",
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(`{"path":"p2.txt","content":"2"}`),
	})
	close(release)
	if errFirst := <-doneFirst; errFirst != nil {
		t.Fatalf("first parked call err = %v", errFirst)
	}
	if !fault.HasCode(errSecond, ResultParkedLimitReached) {
		t.Fatalf("second concurrent parked call err = %v, want %s", errSecond, ResultParkedLimitReached)
	}
}
