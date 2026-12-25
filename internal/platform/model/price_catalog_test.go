package model

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/usage"
)

func TestPriceCatalogCompletenessAndLookup(t *testing.T) {
	t.Parallel()

	cat, err := LoadCatalog()
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}
	asOf, err := time.Parse("2006-01-02", cat.AsOf)
	if err != nil {
		t.Fatalf("invalid catalog as_of %q: %v", cat.AsOf, err)
	}

	for _, provName := range []string{"openai", "anthropic", "gemini", "openrouter"} {
		prov, ok := cat.Providers[provName]
		if !ok {
			t.Fatalf("catalog missing provider %q", provName)
		}
		if len(prov.Recommended) == 0 {
			t.Fatalf("provider %q has no recommended models", provName)
		}
		for _, rec := range prov.Recommended {
			if _, exists := prov.Models[rec]; !exists {
				t.Errorf("provider %q recommended model %q missing from models map", provName, rec)
			}
		}
		if len(prov.Models) == 0 {
			t.Fatalf("provider %q has no models", provName)
		}
		for modelID, price := range prov.Models {
			if price.MicrosPerMillionInputTokens <= 0 || price.MicrosPerMillionOutputTokens <= 0 {
				t.Errorf("provider %q model %q has invalid rates: %+v", provName, modelID, price)
			}
		}
	}

	lookupCases := []struct {
		provider string
		modelID  string
		wantOK   bool
		wantIn   int64
	}{
		{"openai", "gpt-4o-mini", true, 150_000},
		{"openai", "gpt-4.1-2025-04-14", true, 2_000_000},
		{"anthropic", "claude-sonnet-4-5", true, 3_000_000},
		{"anthropic", "claude-sonnet-4-5-20250929", true, 3_000_000},
		{"gemini", "gemini-2.5-pro", true, 1_250_000},
		{"gemini", "models/gemini-2.5-flash-2025-05-20", true, 300_000},
		{"openrouter", "openai/gpt-4o-mini", true, 150_000},
		{"openrouter", "anthropic/claude-sonnet-4-5-20250929", true, 3_000_000},
		{"openai", "unlisted-mystery-model", false, 0},
		{"anthropic", "claude-unknown-99", false, 0},
		{"gemini", "gemini-unknown-99", false, 0},
	}
	for _, tc := range lookupCases {
		price, ok := LookupCatalogPrice(tc.provider, tc.modelID)
		if ok != tc.wantOK {
			t.Errorf("LookupCatalogPrice(%q, %q) ok=%v, want %v", tc.provider, tc.modelID, ok, tc.wantOK)
			continue
		}
		if tc.wantOK && price.MicrosPerMillionInputTokens != tc.wantIn {
			t.Errorf("LookupCatalogPrice(%q, %q) input=%d, want %d", tc.provider, tc.modelID, price.MicrosPerMillionInputTokens, tc.wantIn)
		}
	}

	if err := CheckCatalogFreshness(asOf.Add(89 * 24 * time.Hour)); err != nil {
		t.Fatalf("CheckCatalogFreshness(89d) unexpected error: %v", err)
	}
	if err := CheckCatalogFreshness(asOf.Add(91 * 24 * time.Hour)); err == nil {
		t.Fatal("CheckCatalogFreshness(91d) expected error, got nil")
	}
}

func TestRegistryReloadReplacesDefinitionPricesPreservingFilePrices(t *testing.T) {
	t.Parallel()

	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:            "file_only",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  500_000,
		MicrosPerMillionOutputTokens: 1_000_000,
		EffectiveFrom:                time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		MaxReservationRate:           100,
		Source:                       "file",
	}); err != nil {
		t.Fatalf("Put(file): %v", err)
	}

	initialCfg := Config{
		Definitions: map[string]Definition{
			"openai_gpt_4o_mini": {
				Protocol: ProtocolOpenAIChatCompat,
				Model:    "gpt-4o-mini",
				BaseURL:  "http://127.0.0.1:18080/v1",
				Capabilities: Capabilities{
					ContextTokens: 128000,
					Tokenizer:     "o200k_base",
					Unmetered:     true,
				},
			},
		},
	}

	reg, err := NewRegistry(t.Context(), &RegistryOptions{Models: initialCfg, Prices: prices})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	p1, err := prices.At("openai_gpt_4o_mini", "USD", time.Now())
	if err != nil || p1 == nil || !p1.IsZeroRate() {
		t.Fatalf("initial price = (%+v, %v), want zero-rate unmetered", p1, err)
	}

	updatedCfg := Config{
		Definitions: map[string]Definition{
			"openai_gpt_4o_mini": {
				Protocol: ProtocolOpenAIChatCompat,
				Model:    "gpt-4o-mini",
				BaseURL:  "http://127.0.0.1:18080/v1",
				Capabilities: Capabilities{
					ContextTokens:                128000,
					Tokenizer:                    "o200k_base",
					MicrosPerMillionInputTokens:  150_000,
					MicrosPerMillionOutputTokens: 600_000,
				},
			},
		},
	}
	if err := reg.Reload(t.Context(), &RegistryOptions{Models: updatedCfg, Prices: prices}); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	p2, err := prices.At("openai_gpt_4o_mini", "USD", time.Now())
	if err != nil || p2 == nil || p2.MicrosPerMillionInputTokens != 150_000 || p2.MicrosPerMillionOutputTokens != 600_000 {
		t.Fatalf("reloaded price = (%+v, %v), want 150000/600000", p2, err)
	}
	fileP, err := prices.At("file_only", "USD", time.Now())
	if err != nil || fileP == nil || fileP.Source != "file" {
		t.Fatalf("file price lost on reload: (%+v, %v)", fileP, err)
	}
}

func TestRegistryLookupOrderAndDefaultTargetSkipsImageOnly(t *testing.T) {
	t.Parallel()

	imageOnlyCfg := Config{
		Definitions: map[string]Definition{
			"img_gen": {
				Protocol: ProtocolOpenAIImages,
				Model:    "gpt-image-1",
				BaseURL:  "http://127.0.0.1:18080/v1",
			},
		},
		Routing: defaultRouting(),
	}
	if defID, target, ok := ResolveDefaultTarget(imageOnlyCfg, nil); ok {
		t.Fatalf("ResolveDefaultTarget(image-only) = (%q, %q, true), want false", defID, target)
	}

	slugCfg := Config{
		Definitions: map[string]Definition{
			"img_gen": {
				Protocol: ProtocolOpenAIImages,
				Model:    "gpt-image-1",
				BaseURL:  "http://127.0.0.1:18080/v1",
			},
			"anthropic_claude_sonnet_4_5": {
				Protocol: ProtocolAnthropicMessages,
				Model:    "claude-sonnet-4-5",
				BaseURL:  "http://127.0.0.1:18080/v1",
				Capabilities: Capabilities{
					ContextTokens: 200000,
					Tokenizer:     "cl100k_base",
				},
			},
		},
		Routing: defaultRouting(),
	}
	routes := map[string]ModelRoute{
		"default": {Candidates: []string{"anthropic_claude_sonnet_4_5"}},
	}

	defID, target, ok := ResolveDefaultTarget(slugCfg, routes)
	if !ok || defID != "anthropic_claude_sonnet_4_5" || target != "default" {
		t.Fatalf("ResolveDefaultTarget = (%q, %q, %v), want (anthropic_claude_sonnet_4_5, default, true)", defID, target, ok)
	}

	routeFn, err := RouteModelName(slugCfg, routes, "")
	if err != nil {
		t.Fatalf("RouteModelName: %v", err)
	}
	if got, err := routeFn(""); err != nil || got != "default" {
		t.Fatalf("routeFn('') = (%q, %v), want default", got, err)
	}
	if got, err := routeFn("primary"); err != nil || got != "default" {
		t.Fatalf("routeFn('primary') = (%q, %v), want default", got, err)
	}

	router, err := BuildRouterWithRoutes(nil, slugCfg, routes, nil)
	if err != nil {
		t.Fatalf("BuildRouterWithRoutes: %v", err)
	}
	if got, err := router.For("primary"); err != nil || got == nil {
		t.Fatalf("router.For('primary') = (%v, %v), want non-nil adapter", got, err)
	}

	reg, err := NewRegistry(t.Context(), &RegistryOptions{Models: slugCfg, Routes: routes})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	for _, key := range []string{"default", "anthropic_claude_sonnet_4_5", "claude-sonnet-4-5"} {
		llmAdapter, llmErr := reg.LLM(t.Context(), key)
		if llmErr != nil || llmAdapter == nil {
			t.Fatalf("reg.LLM(%q) = (%v, %v), want adapter", key, llmAdapter, llmErr)
		}
	}
}
