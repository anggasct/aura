package operation

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestAnAgentCallIsNeverConfirmedWithoutACode(t *testing.T) {
	registry := &Registry{}
	coded := &Descriptor{Exposure: ExposureOwner, Risk: RiskChange, Preview: true, Confirmation: ConfirmPreviewWithCode}
	agentGrant := &Descriptor{Exposure: ExposureAgent, Risk: RiskTrustGrant, Preview: true, Confirmation: ConfirmPreviewWithCode}
	plain := &Descriptor{Preview: true, Confirmation: ConfirmPreviewUntilApply}
	agent := &Call{Caller: Caller{Surface: SurfaceAgent}, PreviewDigest: "digest", Confirmation: "ABCD-EFGH"}

	if err := registry.confirmed(t.Context(), &entry{descriptor: coded}, agent); !fault.HasCode(err, ErrorCodeConfirmation) {
		t.Errorf("an agent call of a code-confirmed non-agent operation = %v, want %s", err, ErrorCodeConfirmation)
	}
	if err := registry.confirmed(t.Context(), &entry{descriptor: agentGrant}, agent); err != nil {
		t.Errorf("an agent call of a trust grant = %v, want nil (broker approval card gates agent calls)", err)
	}
	if err := registry.confirmed(t.Context(), &entry{descriptor: plain}, agent); err != nil {
		t.Errorf("an agent call of an operation that needs no code = %v, want it left to the other checks", err)
	}
}
