package desktop

import (
	"net/url"
	"strings"

	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/multimodal"
)

type AstralProviderCandidate struct {
	Protocol     string
	ProviderName string
	BaseURL      string
	ModelName    string
	HasAPIKey    bool
	Vision       bool
	Audio        bool
	EgressZone   string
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
	return ResolveAstralProfileForPreset(candidates, preferredAdapter, speechConfigured, GroundingPresetCloudLive)
}

func ResolveAstralProfileForPreset(candidates []AstralProviderCandidate, preferredAdapter string, speechConfigured bool, groundingPreset string) AstralProfile {
	localOnly := strings.EqualFold(strings.TrimSpace(groundingPreset), GroundingPresetLocalOnly)
	var hasGeminiLive, hasOpenAIRealtime, hasCascadeVision, hasAnyModel bool
	for i := range candidates {
		c := &candidates[i]
		proto := strings.ToLower(strings.TrimSpace(c.Protocol))
		modelName := strings.ToLower(strings.TrimSpace(c.ModelName))
		if modelName == "" {
			continue
		}
		isLocal := c.EgressZone == model.EgressZoneLocal
		if localOnly && !isLocal {
			continue
		}
		if !c.HasAPIKey && !isLocal {
			continue
		}
		hasAnyModel = true
		if c.Vision || proto == model.ProtocolGeminiNative || proto == model.ProtocolOpenAIResponses || proto == model.ProtocolAnthropicMessages {
			hasCascadeVision = true
		}
		if isLocal {
			continue
		}
		if proto == model.ProtocolGeminiNative && IsCanonicalGeminiVendor(c.ProviderName, c.BaseURL) && IsGeminiLiveCapable(modelName) {
			hasGeminiLive = true
		}
		if (proto == model.ProtocolOpenAIResponses || proto == model.ProtocolOpenAIChatCompat) && IsCanonicalOpenAIVendor(c.ProviderName, c.BaseURL) && IsOpenAIRealtimeCapable(modelName) {
			hasOpenAIRealtime = true
		}
	}

	if localOnly {
		if hasAnyModel {
			prof := cascadeProfile(hasCascadeVision, speechConfigured)
			prof.ZeroGPUReady = false
			return prof
		}
		return AstralProfile{
			Transport:    "unavailable",
			VoiceMode:    "text_only",
			VisionMode:   "disabled",
			DisplayLabel: "Local AI model required",
			ZeroGPUReady: false,
			Remediation:  "100% Local mode requires a local or homelab AI model. Add Ollama, MLX, or vLLM in Settings → Models & Budget, or switch to Cloud Live.",
		}
	}

	pref := strings.ToLower(strings.TrimSpace(preferredAdapter))
	if pref == multimodal.AdapterOpenAIWS && hasOpenAIRealtime {
		return openAIRealtimeProfile()
	}
	if pref == multimodal.AdapterGeminiLive && hasGeminiLive {
		return geminiLiveProfile()
	}

	if hasGeminiLive {
		return geminiLiveProfile()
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
		Remediation:  "Add a Gemini, OpenAI, Anthropic, or OpenRouter API key in Settings → Models & Budget to enable Aura Astral.",
	}
}

func geminiLiveProfile() AstralProfile {
	return AstralProfile{
		Transport:    multimodal.AdapterGeminiLive,
		VoiceMode:    "full_duplex",
		VisionMode:   "native_live",
		DisplayLabel: "Gemini Live (Live Voice & Vision)",
		ZeroGPUReady: true,
	}
}

func openAIRealtimeProfile() AstralProfile {
	return AstralProfile{
		Transport:    multimodal.AdapterOpenAIWS,
		VoiceMode:    "full_duplex",
		VisionMode:   "on_demand",
		DisplayLabel: "OpenAI Realtime (Live Voice + On-Demand Vision)",
		ZeroGPUReady: true,
	}
}

func cascadeProfile(hasVision, speechConfigured bool) AstralProfile {
	voiceMode := "text_only"
	if speechConfigured {
		voiceMode = "cascade"
	}
	visionMode := "disabled"
	if hasVision {
		visionMode = "adaptive_keyframe"
	}
	label := "Adaptive Co-Pilot (Text & Accessibility)"
	switch {
	case speechConfigured && hasVision:
		label = "Adaptive Co-Pilot (Voice & Screen Vision)"
	case speechConfigured:
		label = "Adaptive Co-Pilot (Voice & Accessibility)"
	case hasVision:
		label = "Adaptive Co-Pilot (Text & Screen Vision)"
	}
	return AstralProfile{
		Transport:    multimodal.AdapterCascade,
		VoiceMode:    voiceMode,
		VisionMode:   visionMode,
		DisplayLabel: label,
		ZeroGPUReady: true,
	}
}

func IsCanonicalGeminiVendor(providerName, baseURL string) bool {
	prov := strings.ToLower(strings.TrimSpace(providerName))
	if prov != "" && prov != "gemini" {
		return false
	}
	rawURL := strings.TrimSpace(baseURL)
	if rawURL == "" {
		return true
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	return strings.EqualFold(parsed.Hostname(), "generativelanguage.googleapis.com")
}

func IsCanonicalOpenAIVendor(providerName, baseURL string) bool {
	prov := strings.ToLower(strings.TrimSpace(providerName))
	if prov != "" && prov != "openai" {
		return false
	}
	rawURL := strings.TrimSpace(baseURL)
	if rawURL == "" {
		return true
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	return strings.EqualFold(parsed.Hostname(), "api.openai.com")
}

func IsGeminiLiveCapable(modelName string) bool {
	m := strings.ToLower(strings.TrimSpace(modelName))
	return strings.Contains(m, "gemini-2.0") ||
		strings.Contains(m, "gemini-2.5") ||
		strings.Contains(m, "gemini-live") ||
		strings.Contains(m, "gemini-3")
}

func IsOpenAIRealtimeCapable(modelName string) bool {
	m := strings.ToLower(strings.TrimSpace(modelName))
	return strings.Contains(m, "realtime") ||
		strings.Contains(m, "gpt-4o") ||
		strings.Contains(m, "gpt-5")
}
