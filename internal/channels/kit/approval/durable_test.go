package approval

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/durable"
)

func TestDurableCallbackDataRoundTripAndValidation(t *testing.T) {
	tokenID, err := NewDurableTokenID()
	if err != nil {
		t.Fatalf("NewDurableTokenID: %v", err)
	}
	if len(tokenID) != DurableTokenLength || !IsValidDurableTokenID(tokenID) {
		t.Fatalf("tokenID = %q (len %d), want valid 26-char base32", tokenID, len(tokenID))
	}

	for _, action := range []string{ActionApprove, ActionReject, ActionStanding, ActionFullView} {
		data := DurableCallbackData(tokenID, action)
		if len(data) != 31 {
			t.Fatalf("DurableCallbackData(%q) len = %d, want 31", action, len(data))
		}
		gotToken, gotAction, ok := ParseDurableCallbackData(data)
		if !ok || gotToken != tokenID || gotAction != action {
			t.Fatalf("ParseDurableCallbackData(%q) = (%q, %q, %v), want (%q, %q, true)", data, gotToken, gotAction, ok, tokenID, action)
		}
	}

	invalid := []string{
		"",
		"aura:" + tokenID + ":a:deadbeef",
		"ad:short:a",
		"ad:ABCDEFGHIJKLMNOPQRSTUVWXYZ:a",
		"ad:01890189018901890189018901:a",
		"ad:" + tokenID + ":x",
		"ad:" + tokenID + ":a:extra",
	}
	for _, raw := range invalid {
		if _, _, ok := ParseDurableCallbackData(raw); ok {
			t.Fatalf("ParseDurableCallbackData(%q) = ok, want false", raw)
		}
	}
}

func TestDurableActionAndOutcomeMapping(t *testing.T) {
	if act, ok := DurableActionForCallback(ActionApprove, nil); !ok || act != durable.ApprovalActionApprove {
		t.Fatalf("approve = (%q, %v)", act, ok)
	}
	if act, ok := DurableActionForCallback(ActionReject, nil); !ok || act != durable.ApprovalActionReject {
		t.Fatalf("reject = (%q, %v)", act, ok)
	}
	if act, ok := DurableActionForCallback(ActionStanding, &durable.ApprovalCard{ScopedGrantKey: "exec:ls"}); !ok || act != durable.ApprovalActionAllowScoped {
		t.Fatalf("scoped = (%q, %v)", act, ok)
	}
	if act, ok := DurableActionForCallback(ActionStanding, &durable.ApprovalCard{StandingAllowed: true}); !ok || act != durable.ApprovalActionAllowStanding {
		t.Fatalf("standing = (%q, %v)", act, ok)
	}
	if _, ok := DurableActionForCallback(ActionStanding, &durable.ApprovalCard{}); ok {
		t.Fatal("standing on disallowed card should fail")
	}

	if got := DurableCardOutcome(durable.ApprovalCardStateResolved, durable.ApprovalDecisionAllowedScoped); got != CardOutcomeAllowedScoped {
		t.Fatalf("outcome = %q, want %q", got, CardOutcomeAllowedScoped)
	}
	if got := DurableCardOutcome(durable.ApprovalCardStateExpired, ""); got != CardOutcomeExpired {
		t.Fatalf("outcome = %q, want %q", got, CardOutcomeExpired)
	}
	if got := DurableCardOutcome(durable.ApprovalCardStateCancelled, ""); got != CardOutcomeCancelled {
		t.Fatalf("outcome = %q, want %q", got, CardOutcomeCancelled)
	}
}
