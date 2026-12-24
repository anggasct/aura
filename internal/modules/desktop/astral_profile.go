package desktop

import (
	"strings"

	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/multimodal"
)

type AstralProviderCandidate struct {
	Protocol   string
	ModelName  string
	HasAPIKey  bool
	Vision     bool
	Audio      bool
	EgressZone string
}

type AstralProfile struct {
	Transport    string `json:"transport"`
	VoiceMode    string `json:"voice_mode"`
	VisionMode   string `json:"vision_mode"`
	DisplayLabel string `json:"display_label"`
	ZeroGPUReady bool   `json:"zero_gpu_ready"`
	Remediation  string `json:"remediation,omitempty"`
}

func ResolveAstralProfile(candidates []AstralProviderCandidate, preferredAdapter string, speechConfigured bool) AstralProfile {
	var hasGeminiLive, hasOpenAIRealtime, hasCascadeVision, hasAnyModel bool
	for i := range candidates {
		c := &candidates[i]
		proto := strings.ToLower(strings.TrimSpace(c.Protocol))
		modelName := strings.ToLower(strings.TrimSpace(c.ModelName))
		if modelName == "" {
			continue
		}
		hasAnyModel = true
		if c.Vision || proto == model.ProtocolGeminiNative || proto == model.ProtocolOpenAIResponses || proto == model.ProtocolAnthropicMessages {
			hasCascadeVision = true
		}
		if !c.HasAPIKey && c.EgressZone != model.EgressZoneLocal {
			continue
		}
		if proto == model.ProtocolGeminiNative && isGeminiLiveCapable(modelName) {
			hasGeminiLive = true
		}
		if (proto == model.ProtocolOpenAIResponses || proto == model.ProtocolOpenAIChatCompat) && isOpenAIRealtimeCapable(modelName) {
			hasOpenAIRealtime = true
		}
	}

	pref := strings.ToLower(strings.TrimSpace(preferredAdapter))
	if pref == multimodal.AdapterOpenAIWS && hasOpenAIRealtime {
		return openAIRealtimeProfile()
	}
	if pref == multimodal.AdapterCascade && hasAnyModel {
		return cascadeProfile(hasCascadeVision, speechConfigured)
	}

	if hasGeminiLive {
		return AstralProfile{
			Transport:    multimodal.AdapterGeminiLive,
			VoiceMode:    "full_duplex",
			VisionMode:   "native_live",
			DisplayLabel: "Gemini Live (Full-Duplex Voice & Live Vision)",
			ZeroGPUReady: true,
		}
	}
	if hasOpenAIRealtime {
		return openAIRealtimeProfile()
	}
	if hasAnyModel {
		return cascadeProfile(hasCascadeVision, speechConfigured)
	}
	return AstralProfile{
		Transport:    "unavailable",
		VoiceMode:    "text_only",
		VisionMode:   "disabled",
		DisplayLabel: "No AI model configured",
		ZeroGPUReady: true,
		Remediation:  "Add a Gemini, OpenAI, Anthropic, or OpenRouter API key in Settings → Models to enable Aura Astral.",
	}
}

func openAIRealtimeProfile() AstralProfile {
	return AstralProfile{
		Transport:    multimodal.AdapterOpenAIWS,
		VoiceMode:    "full_duplex",
		VisionMode:   "on_demand",
		DisplayLabel: "OpenAI Realtime (Full-Duplex Voice + On-Demand Vision)",
		ZeroGPUReady: true,
	}
}

func cascadeProfile(hasVision, speechConfigured bool) AstralProfile {
	voiceMode := "text_only"
	label := "Adaptive Co-Pilot (Text + Accessibility & Vision)"
	if speechConfigured {
		voiceMode = "cascade"
		label = "Adaptive Co-Pilot (Voice Cascade + Accessibility & Vision)"
	}
	visionMode := "disabled"
	if hasVision {
		visionMode = "adaptive_keyframe"
	}
	return AstralProfile{
		Transport:    multimodal.AdapterCascade,
		VoiceMode:    voiceMode,
		VisionMode:   visionMode,
		DisplayLabel: label,
		ZeroGPUReady: true,
	}
}

func isGeminiLiveCapable(modelName string) bool {
	return strings.Contains(modelName, "gemini-2.0") ||
		strings.Contains(modelName, "gemini-2.5") ||
		strings.Contains(modelName, "gemini-live") ||
		strings.Contains(modelName, "gemini-3")
}

func isOpenAIRealtimeCapable(modelName string) bool {
	return strings.Contains(modelName, "realtime") ||
		strings.Contains(modelName, "gpt-4o") ||
		strings.Contains(modelName, "gpt-5")
}
