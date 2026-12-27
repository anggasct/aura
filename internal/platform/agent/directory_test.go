package agent

import (
	"testing"
)

func TestApplySafetyTighteningPreservesToolsPolicyNoneAndTightensA2AExpose(t *testing.T) {
	frozen := Definition{
		ID:          "shop",
		Enabled:     true,
		Audience:    AudiencePublic,
		ToolsPolicy: ToolsPolicyNone,
		A2A: &PersonaA2A{
			Expose: true,
		},
	}
	live := Definition{
		ID:          "shop",
		Enabled:     true,
		Audience:    AudiencePublic,
		ToolsPolicy: ToolsPolicyListed,
		Tools:       []string{"kb_search", "web_search"},
		PublicTools: []string{"kb_search"},
		A2A: &PersonaA2A{
			Expose: false,
		},
	}

	out := ApplySafetyTightening(&frozen, &live)
	if out.EffectiveToolsPolicy() != ToolsPolicyNone {
		t.Fatalf("ToolsPolicy = %q, want %q", out.EffectiveToolsPolicy(), ToolsPolicyNone)
	}
	if len(out.Tools) != 0 || len(out.PublicTools) != 0 || len(out.PrincipalTools) != 0 {
		t.Fatalf("ToolsPolicyNone was widened: tools=%v public=%v principal=%v", out.Tools, out.PublicTools, out.PrincipalTools)
	}
	if out.ExposesA2A() {
		t.Fatalf("expected A2A.Expose=false tightening to apply immediately")
	}

	liveNilA2A := live
	liveNilA2A.A2A = nil
	outNilA2A := ApplySafetyTightening(&frozen, &liveNilA2A)
	if outNilA2A.ExposesA2A() {
		t.Fatalf("expected nil live A2A to tighten A2A.Expose to false")
	}

	frozenAll := Definition{
		ID:          "shop",
		Enabled:     true,
		Audience:    AudiencePublic,
		ToolsPolicy: ToolsPolicyAll,
		PublicTools: []string{"kb_search", "kb_read"},
	}
	outTightened := ApplySafetyTightening(&frozenAll, &live)
	if outTightened.EffectiveToolsPolicy() != ToolsPolicyListed || len(outTightened.Tools) != 2 || len(outTightened.PublicTools) != 1 {
		t.Fatalf("ToolsPolicyAll tightening failed: policy=%q tools=%v public=%v", outTightened.EffectiveToolsPolicy(), outTightened.Tools, outTightened.PublicTools)
	}
}
