package app

import (
	"sync/atomic"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/desktop"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/multimodal"
)

func TestAppLocalOnlyEgressCheckerEnforcesAllSessionLegs(t *testing.T) {
	t.Parallel()
	cfg := appconfig.Default()
	cfg.Desktop.Grounding.Preset = desktop.GroundingPresetLocalOnly
	cfg.Desktop.Grounding.LocalEndpointURL = "http://127.0.0.1:11434/v1"
	cfg.Desktop.Grounding.LocalModel = "qwen3-vl:8b"
	cfg.Models.Routing = map[string]string{"agent": "primary"}
	cfg.Models.Definitions = map[string]model.Definition{
		"primary": {
			Protocol: model.ProtocolOpenAIChatCompat,
			BaseURL:  "http://127.0.0.1:11434/v1",
			Model:    "qwen3-vl:8b",
			Capabilities: model.Capabilities{
				EgressZone: model.EgressZoneLocal,
			},
		},
	}

	var live atomic.Pointer[appconfig.Config]
	live.Store(&cfg)
	checker := &appLocalOnlyEgressChecker{liveCfg: &live, cfg: &cfg}
	if err := checker.VerifyLocalOnlyEgress(t.Context()); err != nil {
		t.Fatalf("all-local config must pass VerifyLocalOnlyEgress: %v", err)
	}

	cloudLLM := cfg
	cloudLLM.Models.Definitions = map[string]model.Definition{
		"primary": {
			Provider: "gemini",
			Model:    "gemini-2.5-flash",
		},
	}
	live.Store(&cloudLLM)
	if err := checker.VerifyLocalOnlyEgress(t.Context()); !fault.HasCode(err, desktop.ErrorCodeLocalEgressRequired) {
		t.Fatalf("cloud turn LLM must fail astral_local_egress_required, got %v", err)
	}

	cloudTalk := cfg
	cloudTalk.Talk.Realtime.Adapter = multimodal.AdapterGeminiLive
	live.Store(&cloudTalk)
	if err := checker.VerifyLocalOnlyEgress(t.Context()); !fault.HasCode(err, desktop.ErrorCodeLocalEgressRequired) {
		t.Fatalf("cloud realtime talk adapter must fail astral_local_egress_required, got %v", err)
	}

	badGrounder := cfg
	badGrounder.Desktop.Grounding.LocalEndpointURL = "https://api.openai.com/v1"
	live.Store(&badGrounder)
	if err := checker.VerifyLocalOnlyEgress(t.Context()); !fault.HasCode(err, desktop.ErrorCodeLocalEgressRequired) {
		t.Fatalf("cloud grounder endpoint must fail astral_local_egress_required, got %v", err)
	}
}
