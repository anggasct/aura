package app

import (
	"context"
	"net/netip"
	"sync/atomic"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/desktop"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/speech"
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
		"cloud": {
			Provider: "gemini",
			Model:    "gemini-2.5-flash",
		},
	}

	var live atomic.Pointer[appconfig.Config]
	live.Store(&cfg)
	pairedPeer := netip.MustParseAddr("100.64.2.10")
	checker := &appLocalOnlyEgressChecker{
		liveCfg: &live,
		cfg:     &cfg,
		peerIPsFn: func(context.Context) []netip.Addr {
			return []netip.Addr{pairedPeer}
		},
	}
	if err := checker.VerifyLocalOnlyEgress(t.Context()); err != nil {
		t.Fatalf("all-local config must pass VerifyLocalOnlyEgress: %v", err)
	}

	cloudLLM := cfg
	cloudLLM.Models.Routing = map[string]string{"agent": "cloud"}
	live.Store(&cloudLLM)
	if err := checker.VerifyLocalOnlyEgress(t.Context()); !fault.HasCode(err, desktop.ErrorCodeLocalEgressRequired) {
		t.Fatalf("cloud turn LLM must fail astral_local_egress_required, got %v", err)
	}

	routeFallback := cfg
	routeFallback.ModelRoutes = model.Routes{
		"agent_route": {Candidates: []string{"primary", "cloud"}},
	}
	routeFallback.Models.Routing = map[string]string{"agent": "agent_route"}
	live.Store(&routeFallback)
	if err := checker.VerifyLocalOnlyEgress(t.Context()); !fault.HasCode(err, desktop.ErrorCodeLocalEgressRequired) {
		t.Fatalf("ModelRoutes with cloud fallback candidate must fail astral_local_egress_required, got %v", err)
	}

	adaptiveCloud := cfg
	adaptiveCloud.Models.Adaptive = &model.AdaptiveConfig{
		Enabled:   true,
		FastRoute: "primary",
		DeepRoute: "cloud",
	}
	live.Store(&adaptiveCloud)
	if err := checker.VerifyLocalOnlyEgress(t.Context()); !fault.HasCode(err, desktop.ErrorCodeLocalEgressRequired) {
		t.Fatalf("adaptive cloud deep_route must fail astral_local_egress_required, got %v", err)
	}

	personaCloud := cfg
	agentsCopy := *cfg.Agents
	agentsCopy.Definitions = []auraagent.Persona{
		{ID: "researcher", ModelRoute: "cloud"},
	}
	personaCloud.Agents = &agentsCopy
	live.Store(&personaCloud)
	if err := checker.VerifyLocalOnlyEgress(t.Context()); !fault.HasCode(err, desktop.ErrorCodeLocalEgressRequired) {
		t.Fatalf("persona cloud model_route must fail astral_local_egress_required, got %v", err)
	}

	cloudTalk := cfg
	cloudTalk.Talk.Realtime.Adapter = multimodal.AdapterGeminiLive
	live.Store(&cloudTalk)
	if err := checker.VerifyLocalOnlyEgress(t.Context()); !fault.HasCode(err, desktop.ErrorCodeLocalEgressRequired) {
		t.Fatalf("cloud realtime talk adapter must fail astral_local_egress_required, got %v", err)
	}

	unknownAdapter := cfg
	unknownAdapter.Talk.Realtime.Adapter = "custom_cloud_ws"
	live.Store(&unknownAdapter)
	if err := checker.VerifyLocalOnlyEgress(t.Context()); !fault.HasCode(err, desktop.ErrorCodeLocalEgressRequired) {
		t.Fatalf("unknown realtime adapter must fail-closed with astral_local_egress_required, got %v", err)
	}

	cloudSpeech := cfg
	cloudSpeech.Speech.STTProvider = "openai_stt"
	cloudSpeech.Speech.Providers = map[string]speech.ProviderConfig{
		"openai_stt": {
			BaseURL:              "https://api.openai.com/v1",
			AllowPrivateEndpoint: false,
		},
	}
	live.Store(&cloudSpeech)
	if err := checker.VerifyLocalOnlyEgress(t.Context()); !fault.HasCode(err, desktop.ErrorCodeLocalEgressRequired) {
		t.Fatalf("cloud STT provider in cascade mode must fail astral_local_egress_required, got %v", err)
	}

	cloudSpeechFallback := cfg
	cloudSpeechFallback.Speech.TTSProvider = "local_tts"
	cloudSpeechFallback.Speech.TTSFallback = []string{"elevenlabs"}
	cloudSpeechFallback.Speech.Providers = map[string]speech.ProviderConfig{
		"local_tts": {
			BaseURL:              "http://127.0.0.1:8880/v1",
			AllowPrivateEndpoint: true,
		},
		"elevenlabs": {
			BaseURL:              "https://api.elevenlabs.io/v1",
			AllowPrivateEndpoint: false,
		},
	}
	live.Store(&cloudSpeechFallback)
	if err := checker.VerifyLocalOnlyEgress(t.Context()); !fault.HasCode(err, desktop.ErrorCodeLocalEgressRequired) {
		t.Fatalf("cloud TTS fallback must fail astral_local_egress_required, got %v", err)
	}

	localSpeech := cfg
	localSpeech.Speech.STTProvider = "local_stt"
	localSpeech.Speech.TTSProvider = "local_tts"
	localSpeech.Speech.Providers = map[string]speech.ProviderConfig{
		"local_stt": {
			BaseURL:              "http://127.0.0.1:8881/v1",
			AllowPrivateEndpoint: true,
		},
		"local_tts": {
			BaseURL:              "http://127.0.0.1:8880/v1",
			AllowPrivateEndpoint: true,
		},
	}
	live.Store(&localSpeech)
	if err := checker.VerifyLocalOnlyEgress(t.Context()); err != nil {
		t.Fatalf("local loopback speech providers must pass VerifyLocalOnlyEgress: %v", err)
	}

	omniMetadata := cfg
	omniMetadata.Talk.Realtime.Adapter = multimodal.AdapterGenericOmniWS
	omniMetadata.Talk.Realtime.OmniWS.EndpointURL = "ws://169.254.169.254/ws"
	live.Store(&omniMetadata)
	if err := checker.VerifyLocalOnlyEgress(t.Context()); !fault.HasCode(err, desktop.ErrorCodeLocalEgressRequired) {
		t.Fatalf("generic_omni_ws pointing to cloud metadata IP must fail astral_local_egress_required, got %v", err)
	}

	omniPeer := cfg
	omniPeer.Desktop.Grounding.AllowLANLocalHTTP = true
	omniPeer.Talk.Realtime.Adapter = multimodal.AdapterGenericOmniWS
	omniPeer.Talk.Realtime.OmniWS.EndpointURL = "ws://100.64.2.10:8080/ws"
	live.Store(&omniPeer)
	if err := checker.VerifyLocalOnlyEgress(t.Context()); err != nil {
		t.Fatalf("generic_omni_ws on paired mesh peer with allow_lan_local_http=true must pass: %v", err)
	}

	badGrounder := cfg
	badGrounder.Desktop.Grounding.LocalEndpointURL = "https://api.openai.com/v1"
	live.Store(&badGrounder)
	if err := checker.VerifyLocalOnlyEgress(t.Context()); !fault.HasCode(err, desktop.ErrorCodeLocalEgressRequired) {
		t.Fatalf("cloud grounder endpoint must fail astral_local_egress_required, got %v", err)
	}
}

func TestResolveAstralProfileLocalOnlyIgnoresCloudSpeech(t *testing.T) {
	t.Parallel()
	cfg := appconfig.Default()
	cfg.Desktop.Grounding.Preset = desktop.GroundingPresetLocalOnly
	cfg.Speech.STTProvider = "cloud_stt"
	cfg.Speech.Providers = map[string]speech.ProviderConfig{
		"cloud_stt": {
			BaseURL:              "https://api.openai.com/v1",
			AllowPrivateEndpoint: false,
		},
	}
	cfg.Models.Definitions = map[string]model.Definition{
		"local_vlm": {
			Protocol: model.ProtocolOpenAIChatCompat,
			BaseURL:  "http://127.0.0.1:11434/v1",
			Model:    "qwen3-vl:8b",
			Capabilities: model.Capabilities{
				Vision:     true,
				EgressZone: model.EgressZoneLocal,
			},
		},
	}
	adapter := &appDesktopServiceAdapter{cfg: &cfg}
	raw, err := adapter.ResolveAstralProfile(t.Context(), &appdevice.Device{ID: "dev_1", OwnerID: "owner_1"})
	if err != nil {
		t.Fatalf("ResolveAstralProfile: %v", err)
	}
	if string(raw) == "" {
		t.Fatal("expected JSON profile response")
	}
	if want := `"voice_mode":"text_only"`; !containsSubstring(string(raw), want) {
		t.Fatalf("local_only with cloud-only speech must report %s, got %s", want, string(raw))
	}
}

func TestExtractPeerIPsFromEndpoints(t *testing.T) {
	t.Parallel()
	ips := extractPeerIPsFromEndpoints([]string{
		"http://100.64.1.5:8443",
		"192.168.1.42:9000",
		"http://[::1%25eth0]:11434",
		"invalid-host",
		"100.64.1.5",
	})
	if len(ips) != 2 {
		t.Fatalf("expected 2 unique valid peer IPs, got %v", ips)
	}
}

func TestVerifyLocalOnlyEgressHandlesNilAgentsAndCloudVisionModelSelection(t *testing.T) {
	t.Parallel()
	cfg := appconfig.Default()
	cfg.Agents = nil
	cfg.Desktop.Grounding.Preset = desktop.GroundingPresetLocalOnly
	cfg.Desktop.Grounding.LocalEndpointURL = "http://127.0.0.1:11434/v1"
	cfg.Models.Routing = map[string]string{"agent": "primary"}
	cfg.Models.Definitions = map[string]model.Definition{
		"primary": {
			Protocol: model.ProtocolOpenAIChatCompat,
			BaseURL:  "http://127.0.0.1:11434/v1",
			Model:    "qwen3-vl:8b",
			Capabilities: model.Capabilities{
				Vision:     true,
				EgressZone: model.EgressZoneLocal,
			},
		},
	}
	checker := &appLocalOnlyEgressChecker{cfg: &cfg}
	if err := checker.VerifyLocalOnlyEgress(t.Context()); err != nil {
		t.Fatalf("nil Agents must not panic and should pass VerifyLocalOnlyEgress: %v", err)
	}

	grounder := &appCloudVisionGrounder{cfg: &cfg}
	if got := grounder.selectVisionModelID(&cfg); got != "qwen3-vl:8b" {
		t.Fatalf("selectVisionModelID = %q, want registered model name qwen3-vl:8b", got)
	}
}

func containsSubstring(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
