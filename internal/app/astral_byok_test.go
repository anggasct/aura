package app

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/secret"
)

func TestResolveBYOKRealtimeEndpointsBuiltinAndNoThirdPartyLeak(t *testing.T) {
	t.Parallel()
	geminiKey, err := secret.ParseRef("env://GEMINI_API_KEY")
	if err != nil {
		t.Fatalf("ParseRef gemini: %v", err)
	}
	openaiKey, err := secret.ParseRef("env://OPENAI_API_KEY")
	if err != nil {
		t.Fatalf("ParseRef openai: %v", err)
	}
	openrouterKey, err := secret.ParseRef("env://OPENROUTER_API_KEY")
	if err != nil {
		t.Fatalf("ParseRef openrouter: %v", err)
	}

	cfg := &model.Config{
		Definitions: map[string]model.Definition{
			"builtin_gemini": {
				Provider:  "gemini",
				Model:     "gemini-2.5-flash",
				APIKeyRef: geminiKey,
			},
			"builtin_openai": {
				Provider:  "openai",
				Model:     "gpt-4o-realtime-preview",
				APIKeyRef: openaiKey,
			},
			"openrouter_gpt": {
				Provider:  "openrouter",
				Model:     "openai/gpt-4o",
				APIKeyRef: openrouterKey,
			},
			"local_ollama": {
				Protocol:  model.ProtocolOpenAIChatCompat,
				BaseURL:   "http://127.0.0.1:11434/v1",
				Model:     "gpt-4o-local",
				APIKeyRef: openrouterKey,
				Capabilities: model.Capabilities{
					EgressZone: model.EgressZoneLocal,
				},
			},
		},
	}

	targets := resolveBYOKRealtimeEndpoints(cfg, multimodal.AdapterOpenAIWS, "gpt-realtime-custom", secret.Ref{})
	if len(targets) != 2 {
		t.Fatalf("resolved targets = %d, want 2: %+v", len(targets), targets)
	}
	byProfile := map[string]byokRealtimeTarget{}
	for _, tgt := range targets {
		byProfile[tgt.profile] = tgt
	}
	gem, ok := byProfile[multimodal.AdapterGeminiLive]
	if !ok {
		t.Fatalf("missing gemini_live target: %+v", targets)
	}
	if gem.apiKeyRef != geminiKey || gem.modelName != "gemini-2.5-flash" {
		t.Fatalf("gemini target contaminated: %+v", gem)
	}
	oai, ok := byProfile[multimodal.AdapterOpenAIWS]
	if !ok {
		t.Fatalf("missing openai_realtime target: %+v", targets)
	}
	if oai.apiKeyRef != openaiKey || oai.modelName != "gpt-realtime-custom" {
		t.Fatalf("openai target unexpected: %+v", oai)
	}

	thirdPartyOnly := &model.Config{
		Definitions: map[string]model.Definition{
			"openrouter_gpt": {
				Provider:  "openrouter",
				Model:     "openai/gpt-4o",
				APIKeyRef: openrouterKey,
			},
			"custom_proxy": {
				Protocol:  model.ProtocolOpenAIChatCompat,
				BaseURL:   "https://proxy.example.com/v1",
				Model:     "gpt-4o",
				APIKeyRef: openrouterKey,
			},
		},
	}
	if leaked := resolveBYOKRealtimeEndpoints(thirdPartyOnly, "", "", secret.Ref{}); len(leaked) != 0 {
		t.Fatalf("third-party/proxy providers must not register canonical realtime endpoints: %+v", leaked)
	}
}
