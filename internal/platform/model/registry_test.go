package model

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/secret/secrettest"
	"github.com/anggasct/aura/internal/platform/usage"
)

func TestRegistryResolvesDefinitionsAndRoutes(t *testing.T) {
	t.Setenv("TEST_MODEL_API_KEY", "k")
	models := Config{
		Definitions: map[string]Definition{
			"primary":   configuredDefinition(ProtocolAnthropicMessages, "claude-reg-test-1", "https://api.anthropic.com"),
			"auxiliary": configuredDefinition(ProtocolOpenAIChatCompat, "gpt-reg-test-1", "https://api.openai.com"),
		},
	}
	registry, err := NewRegistry(t.Context(), &RegistryOptions{Models: models})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	primary, err := registry.LLM(t.Context(), "claude-reg-test-1")
	if err != nil {
		t.Fatalf("LLM(primary): %v", err)
	}
	if _, ok := primary.(*AnthropicAdapter); !ok {
		t.Errorf("primary = %T, want *AnthropicAdapter", primary)
	}

	auxiliary, err := registry.LLM(t.Context(), "gpt-reg-test-1")
	if err != nil {
		t.Fatalf("LLM(auxiliary): %v", err)
	}
	if _, ok := auxiliary.(*OpenAIAdapter); !ok {
		t.Errorf("auxiliary = %T, want *OpenAIAdapter", auxiliary)
	}
}

func TestRegistryRejectsDuplicateNames(t *testing.T) {
	t.Setenv("TEST_MODEL_API_KEY", "k")
	models := Config{
		Definitions: map[string]Definition{
			"primary":   configuredDefinition(ProtocolOpenAIChatCompat, "dup-reg-test-1", "https://api.openai.com"),
			"auxiliary": configuredDefinition(ProtocolAnthropicMessages, "dup-reg-test-1", "https://api.anthropic.com"),
		},
	}
	_, err := NewRegistry(t.Context(), &RegistryOptions{Models: models})
	if err == nil || !strings.Contains(err.Error(), "already registered") {
		t.Errorf("err = %v, want already registered error", err)
	}
}

func TestRegistrySkipsUnconfiguredDefinitions(t *testing.T) {
	if _, err := NewRegistry(t.Context(), &RegistryOptions{Models: Config{}}); err != nil {
		t.Fatalf("NewRegistry(unconfigured): %v", err)
	}
}

func TestRegistriesAreIndependent(t *testing.T) {
	t.Setenv("TEST_MODEL_API_KEY", "k")
	models := Config{
		Definitions: map[string]Definition{
			"primary": configuredDefinition(ProtocolOpenAIChatCompat, "indep-reg-test-1", "https://api.openai.com"),
		},
	}
	for range 2 {
		registry, err := NewRegistry(t.Context(), &RegistryOptions{Models: models})
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}
		if _, err := registry.LLM(t.Context(), "indep-reg-test-1"); err != nil {
			t.Fatalf("LLM: %v", err)
		}
	}
}

func TestRegistryUnknownNameIsNotFound(t *testing.T) {
	registry, err := NewRegistry(t.Context(), &RegistryOptions{})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	_, err = registry.LLM(t.Context(), "missing-reg-test-1")
	if !fault.HasCode(err, ErrorCodeNotFound) {
		t.Errorf("err = %v, want code %s", err, ErrorCodeNotFound)
	}
	if err == nil || !strings.Contains(err.Error(), "missing-reg-test-1") {
		t.Errorf("err = %v, want it to name the model", err)
	}
}

func TestSetResolvesOnlyItsNames(t *testing.T) {
	known := &stubLLM{name: "set-reg-test-1"}
	set := Set{"set-reg-test-1": known}
	got, err := set.LLM(t.Context(), "set-reg-test-1")
	if err != nil || got != known {
		t.Fatalf("LLM(known) = %v, %v, want the stored instance", got, err)
	}
	_, err = set.LLM(t.Context(), "set-reg-test-other")
	if !fault.HasCode(err, ErrorCodeNotFound) {
		t.Errorf("err = %v, want code %s", err, ErrorCodeNotFound)
	}
}

func TestRegistryCapabilitiesDirectAndFallbackRoutes(t *testing.T) {
	t.Setenv("TEST_MODEL_API_KEY", "k")
	big := configuredDefinition(ProtocolOpenAIChatCompat, "cap-big", "https://api.openai.com")
	big.Capabilities.ContextTokens = 128000
	big.Capabilities.Tokenizer = "o200k_base"
	small := configuredDefinition(ProtocolAnthropicMessages, "cap-small", "https://api.anthropic.com")
	small.Capabilities.ContextTokens = 8192
	small.Capabilities.Tokenizer = "anthropic"
	sameTok := configuredDefinition(ProtocolOpenAIChatCompat, "cap-same", "https://api.openai.com")
	sameTok.Capabilities.ContextTokens = 32768
	sameTok.Capabilities.Tokenizer = "o200k_base"

	models := Config{
		Definitions: map[string]Definition{
			"big":   big,
			"small": small,
			"same":  sameTok,
		},
	}
	routes := map[string]ModelRoute{
		"mixed": {Candidates: []string{"big", "small"}},
		"match": {Candidates: []string{"big", "same"}},
	}
	registry, err := NewRegistry(t.Context(), &RegistryOptions{Models: models, Routes: routes})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	gotBig, ok := registry.Capabilities("cap-big")
	if !ok || gotBig.ContextTokens != 128000 || gotBig.Tokenizer != "o200k_base" {
		t.Fatalf("Capabilities(cap-big) = (%+v, %v)", gotBig, ok)
	}
	gotMixed, ok := registry.Capabilities("mixed")
	if !ok || gotMixed.ContextTokens != 8192 || gotMixed.Tokenizer != "" {
		t.Fatalf("Capabilities(mixed) = (%+v, %v), want min window 8192 and empty tokenizer", gotMixed, ok)
	}
	gotMatch, ok := registry.Capabilities("match")
	if !ok || gotMatch.ContextTokens != 32768 || gotMatch.Tokenizer != "o200k_base" {
		t.Fatalf("Capabilities(match) = (%+v, %v), want min window 32768 and shared tokenizer", gotMatch, ok)
	}
	if _, ok := registry.Capabilities("missing"); ok {
		t.Fatal("Capabilities(missing) = true, want false")
	}
	var nilReg *Registry
	if _, ok := nilReg.Capabilities("cap-big"); ok {
		t.Fatal("nil Registry.Capabilities = true, want false")
	}

	fb, err := registry.LLM(t.Context(), "mixed")
	if err != nil {
		t.Fatalf("LLM(mixed): %v", err)
	}
	adapter, ok := fb.(*FallbackAdapter)
	if !ok {
		t.Fatalf("LLM(mixed) = %T, want *FallbackAdapter", fb)
	}
	fbCaps, ok := adapter.Capabilities()
	if !ok || fbCaps.ContextTokens != 8192 || fbCaps.Tokenizer != "" {
		t.Fatalf("FallbackAdapter.Capabilities() = (%+v, %v)", fbCaps, ok)
	}
}

func TestRegistryWiresCacheAndReasoningRates(t *testing.T) {
	prices := usage.NewPriceRegistry()
	cfg := Config{
		Definitions: map[string]Definition{
			"primary": {
				Protocol: ProtocolAnthropicMessages,
				Model:    "claude-sonnet-4-6",
				BaseURL:  "http://127.0.0.1:8080",
				Capabilities: Capabilities{
					ContextTokens:                    200000,
					Tokenizer:                        "cl100k_base",
					MicrosPerMillionInputTokens:      3_000_000,
					MicrosPerMillionOutputTokens:     15_000_000,
					MicrosPerMillionCacheTokens:      300_000,
					MicrosPerMillionCacheWriteTokens: 3_750_000,
					MicrosPerMillionReasoningTokens:  15_000_000,
				},
			},
		},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if _, err := NewRegistry(t.Context(), &RegistryOptions{Models: cfg, Prices: prices}); err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	p, err := prices.At("primary", "USD", time.Now())
	if err != nil || p == nil {
		t.Fatalf("prices.At = (%+v, %v)", p, err)
	}
	if p.MicrosPerMillionCacheTokens != 300_000 || p.MicrosPerMillionCacheWriteTokens != 3_750_000 || p.MicrosPerMillionReasoningTokens != 15_000_000 {
		t.Fatalf("wired price rates = %+v, want cache=300000 cache_write=3750000 reasoning=15000000", p)
	}

	for _, bad := range []struct {
		name   string
		mutate func(*Capabilities)
	}{
		{"negative cache rate", func(c *Capabilities) { c.MicrosPerMillionCacheTokens = -1 }},
		{"negative cache write rate", func(c *Capabilities) { c.MicrosPerMillionCacheWriteTokens = -1 }},
		{"negative reasoning rate", func(c *Capabilities) { c.MicrosPerMillionReasoningTokens = -1 }},
	} {
		t.Run(bad.name, func(t *testing.T) {
			def := cfg.Definitions["primary"]
			bad.mutate(&def.Capabilities)
			badCfg := Config{Definitions: map[string]Definition{"primary": def}}
			if err := badCfg.Validate(); err == nil {
				t.Fatalf("expected validation error for %s", bad.name)
			}
		})
	}
}

func TestRegistryInheritsProviderVaultAPIKeyRef(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"pong"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`))
	}))
	defer srv.Close()

	cleanup := secret.RegisterVaultResolver(func(name string) (string, error) {
		if name == "router9_vault_key" {
			return "sk-vault-inherited-token", nil
		}
		return "", secret.Errorf(secret.ErrorCodeScopeViolation, "not found")
	})
	defer cleanup()

	cfg := Config{
		Providers: map[string]ProviderPreset{
			"router9": {
				Protocol:        ProtocolOpenAIChatCompat,
				BaseURL:         srv.URL + "/v1",
				AuthScheme:      ProviderAuthBearer,
				APIKeyRef:       secrettest.Ref("vault://router9_vault_key"),
				SessionBehavior: ProviderSessionNone,
			},
		},
		Definitions: map[string]Definition{
			"primary": {
				Provider: "router9",
				Model:    "gpt-4.1",
				Capabilities: Capabilities{
					ContextTokens: 128000,
					Tokenizer:     "o200k_base",
					EgressZone:    EgressZoneLocal,
				},
			},
		},
	}

	reg, err := NewRegistry(t.Context(), &RegistryOptions{Models: cfg})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	adapter, err := reg.LLM(t.Context(), "gpt-4.1")
	if err != nil {
		t.Fatalf("reg.LLM: %v", err)
	}
	req := &llm.LLMRequest{
		Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "ping"}}}},
	}
	for _, genErr := range adapter.GenerateContent(t.Context(), req, false) {
		if genErr != nil {
			t.Fatalf("GenerateContent: %v", genErr)
		}
	}
	if !strings.EqualFold(gotAuth, "Bearer sk-vault-inherited-token") {
		t.Fatalf("Authorization = %q, want Bearer sk-vault-inherited-token", gotAuth)
	}
}

func TestPriceFromCapabilitiesUnmeteredAndLocal(t *testing.T) {
	if _, ok := PriceFromCapabilities("cloud_no_price", &Capabilities{ContextTokens: 128000, Tokenizer: "o200k_base", EgressZone: EgressZoneCloud}); ok {
		t.Fatal("expected unpriced cloud model without unmetered=true to return ok=false")
	}

	unmetered, ok := PriceFromCapabilities("opencode_go_flash", &Capabilities{ContextTokens: 128000, Tokenizer: "o200k_base", EgressZone: EgressZoneCloud, Unmetered: true})
	if !ok || unmetered == nil || unmetered.Source != "operator_unmetered" || unmetered.MicrosPerMillionInputTokens != 0 || unmetered.MicrosPerMillionOutputTokens != 0 {
		t.Fatalf("unmetered price = (%+v, %v), want source=operator_unmetered and $0 rates", unmetered, ok)
	}

	local, ok := PriceFromCapabilities("ollama_llama", &Capabilities{ContextTokens: 131072, Tokenizer: "heuristic", EgressZone: EgressZoneLocal})
	if !ok || local == nil || local.Source != "operator_local" || local.MicrosPerMillionInputTokens != 0 || local.MicrosPerMillionOutputTokens != 0 {
		t.Fatalf("local price = (%+v, %v), want source=operator_local and $0 rates", local, ok)
	}
}
