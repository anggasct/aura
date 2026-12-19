package telephony_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/telephony"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/telephony/telephonytest"
)

func TestTelephonyOutboundRequiresFreshOwnerApprovalCard(t *testing.T) {
	t.Parallel()

	db := openTestDB(t)
	store, err := telephony.NewSQLiteStore(db, nil)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	cfg := telephony.Default()
	cfg.Enabled = true
	cfg.Provider.CallerIDE164 = "+14155550100"

	gate := &testConstitutionGate{halted: false}
	provider := telephonytest.NewFakeProvider("secret")
	effectExec := &testEffectExecutor{}

	svc, err := telephony.NewService(&telephony.ServiceDeps{
		Store:            store,
		Config:           cfg,
		Provider:         provider,
		ConstitutionGate: gate,
		EffectExecutor:   effectExec,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	ops, err := telephony.NewOperations(svc)
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	var outboundBinding operation.Binding
	for _, b := range ops.Bindings() {
		if b.ID == "telephony.call-outbound" {
			outboundBinding = b
		}
	}

	briefJSON, err := json.Marshal(telephony.CallBrief{
		CalleeName:         "Osteria \u202eEvil",
		CalleeNumberE164:   "+14155550155",
		Purpose:            "Reserve table for 2 at 7pm",
		AllowedCommitments: []string{"Book table for 2 at 7:00 PM"},
		ForbiddenActions:   []string{"Share credit card"},
	})
	if err != nil {
		t.Fatalf("json.Marshal brief: %v", err)
	}

	decision, err := outboundBinding.DynamicPolicy(t.Context(), &operation.Call{
		Caller: operation.Caller{PrincipalID: "owner-1"},
		Input:  briefJSON,
	})
	if err != nil {
		t.Fatalf("DynamicPolicy: %v", err)
	}
	if decision.Outcome != operation.PolicyRequireApproval || !decision.NoStandingGrant || !decision.FreshApproval {
		t.Fatalf("expected L0 fresh approval with no standing grant, got %+v", decision)
	}
	if len(decision.PreviewLines) == 0 || !strings.HasPrefix(decision.PreviewLines[0], "Target:") || strings.Contains(decision.PreviewLines[0], "\u202e") {
		t.Fatalf("preview must render target-first with bidi escaped, got %v", decision.PreviewLines)
	}

	oversizedBrief := telephony.CallBrief{
		CalleeName:       "Oversized",
		CalleeNumberE164: "+14155550155",
		Purpose:          strings.Repeat("x", telephony.MaxApprovalPreviewRunes+100),
	}
	if _, err := telephony.BuildOutboundApprovalPreview(&oversizedBrief, "Hello", 0.1); !fault.HasCode(err, telephony.ErrorCodeApprovalDisplayTooLarge) {
		t.Fatalf("oversized preview err = %v, want %s", err, telephony.ErrorCodeApprovalDisplayTooLarge)
	}

	if _, err := svc.CallOutbound(t.Context(), &telephony.OutboundCallRequest{
		OwnerID: "owner-1",
		Brief: telephony.CallBrief{
			CalleeName:       "Bistro",
			CalleeNumberE164: "+14155550155",
			Purpose:          "Book table",
		},
	}); !fault.HasCode(err, telephony.ErrorCodeApprovalRequired) {
		t.Fatalf("missing approval err = %v, want %s", err, telephony.ErrorCodeApprovalRequired)
	}

	gate.halted = true
	if _, err := svc.CallOutbound(t.Context(), &telephony.OutboundCallRequest{
		OwnerID:         "owner-1",
		ApprovalGrantID: "grant-1",
		Brief: telephony.CallBrief{
			CalleeName:       "Bistro",
			CalleeNumberE164: "+14155550155",
			Purpose:          "Book table",
		},
	}); !fault.HasCode(err, telephony.ErrorCodeConstitutionHalted) {
		t.Fatalf("halted err = %v, want %s", err, telephony.ErrorCodeConstitutionHalted)
	}

	gate.halted = false
	effectExec.failAfter = true
	if _, err := svc.CallOutbound(t.Context(), &telephony.OutboundCallRequest{
		OwnerID:         "owner-1",
		ApprovalGrantID: "grant-2",
		EffectIntentID:  "intent-1",
		Brief: telephony.CallBrief{
			CalleeName:       "Bistro",
			CalleeNumberE164: "+14155550155",
			Purpose:          "Book table",
		},
	}); err == nil {
		t.Fatalf("expected error on simulated mid-dial crash")
	}
	if len(provider.DialCalls) != 1 || effectExec.calls != 1 {
		t.Fatalf("mid-dial crash must never auto-redial: dials=%d effects=%d", len(provider.DialCalls), effectExec.calls)
	}
}
