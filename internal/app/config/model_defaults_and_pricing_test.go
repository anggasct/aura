package config

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestModelCapabilityDefaultsAcrossAllDecodePaths(t *testing.T) {
	cleanup := secret.RegisterVaultResolver(func(name string) (string, error) {
		return "vault-" + name, nil
	})
	t.Cleanup(cleanup)

	yamlOmitted := `version: 1
models:
  definitions:
    omitted:
      protocol: openai_chat_compat
      model: gpt-4.1
      base_url: https://api.openai.com
      api_key_ref: vault://openai_api_key
      capabilities:
        context_tokens: 128000
        tokenizer: o200k_base
    explicit_false:
      protocol: openai_chat_compat
      model: gpt-4o-mini
      base_url: https://api.openai.com/v1
      api_key_ref: vault://openai_api_key
      capabilities:
        streaming: false
        tools: false
        structured_output: false
        usage_reporting: false
        context_tokens: 128000
        tokenizer: o200k_base
`
	assertCaps := func(t *testing.T, cfg *Config) {
		t.Helper()
		omitted := cfg.Models.Definitions["omitted"]
		if !omitted.Capabilities.Streaming || !omitted.Capabilities.Tools || !omitted.Capabilities.StructuredOutput || !omitted.Capabilities.UsageReporting {
			t.Fatalf("omitted capabilities = %+v, want all four flags true", omitted.Capabilities)
		}
		if omitted.BaseURL != "https://api.openai.com/v1" {
			t.Fatalf("omitted BaseURL = %q, want https://api.openai.com/v1", omitted.BaseURL)
		}
		explicit := cfg.Models.Definitions["explicit_false"]
		if explicit.Capabilities.Streaming || explicit.Capabilities.Tools || explicit.Capabilities.StructuredOutput || explicit.Capabilities.UsageReporting {
			t.Fatalf("explicit_false capabilities = %+v, want all four flags false", explicit.Capabilities)
		}
	}

	t.Run("file load", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(yamlOmitted), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		res, err := Load(path)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		assertCaps(t, res.Config)
	})

	t.Run("stored settings overlay", func(t *testing.T) {
		eff, err := LoadEffective(&EffectiveOptions{
			OverlayMap: map[string]any{
				"models": map[string]any{
					"definitions": map[string]any{
						"omitted": map[string]any{
							"protocol":    "openai_chat_compat",
							"model":       "gpt-4.1",
							"base_url":    "https://api.openai.com",
							"api_key_ref": "vault://openai_api_key",
							"capabilities": map[string]any{
								"context_tokens": 128000,
								"tokenizer":      "o200k_base",
							},
						},
						"explicit_false": map[string]any{
							"protocol":    "openai_chat_compat",
							"model":       "gpt-4o-mini",
							"base_url":    "https://api.openai.com/v1",
							"api_key_ref": "vault://openai_api_key",
							"capabilities": map[string]any{
								"streaming":         false,
								"tools":             false,
								"structured_output": false,
								"usage_reporting":   false,
								"context_tokens":    128000,
								"tokenizer":         "o200k_base",
							},
						},
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("LoadEffective: %v", err)
		}
		assertCaps(t, eff.Config)
	})

	t.Run("patch validate", func(t *testing.T) {
		eff, err := LoadEffective(&EffectiveOptions{})
		if err != nil {
			t.Fatalf("LoadEffective: %v", err)
		}
		patch := map[string]any{
			"models": map[string]any{
				"definitions": map[string]any{
					"omitted": map[string]any{
						"protocol":    "openai_chat_compat",
						"model":       "gpt-4.1",
						"base_url":    "https://api.openai.com",
						"api_key_ref": "vault://openai_api_key",
						"capabilities": map[string]any{
							"context_tokens": 128000,
							"tokenizer":      "o200k_base",
						},
					},
					"explicit_false": map[string]any{
						"protocol":    "openai_chat_compat",
						"model":       "gpt-4o-mini",
						"base_url":    "https://api.openai.com/v1",
						"api_key_ref": "vault://openai_api_key",
						"capabilities": map[string]any{
							"streaming":         false,
							"tools":             false,
							"structured_output": false,
							"usage_reporting":   false,
							"context_tokens":    128000,
							"tokenizer":         "o200k_base",
						},
					},
				},
			},
		}
		plan, err := ValidateAndClassifyPatch(eff, patch, nil)
		if err != nil {
			t.Fatalf("ValidateAndClassifyPatch: %v", err)
		}
		if !plan.Valid {
			t.Fatalf("plan invalid: %+v", plan.Errors)
		}
		applied, err := LoadEffective(&EffectiveOptions{OverlayMap: patch})
		if err != nil {
			t.Fatalf("LoadEffective(patch): %v", err)
		}
		assertCaps(t, applied.Config)
	})

	t.Run("yaml import", func(t *testing.T) {
		ctx := t.Context()
		db := sqlitetest.OpenMigrated(t, configcontrol.Schema())
		store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}
		svc, err := NewControlService(&ControlServiceOptions{Store: store})
		if err != nil {
			t.Fatalf("NewControlService: %v", err)
		}
		dev, sign := newTestOwnerDeviceAndSigner(t, svc)
		proof := sign(configcontrol.ActionConfigImport, 0, map[string]any{
			"action": configcontrol.ActionConfigImport,
			"yaml":   yamlOmitted,
		})
		if _, err := svc.ImportYAML(ctx, dev, appchannel.ConfigImportRequest{
			BaseRevision: 0,
			YAML:         yamlOmitted,
			Reason:       "import test",
			UnlockProof:  proof,
		}); err != nil {
			t.Fatalf("ImportYAML: %v", err)
		}
		eff, _, err := svc.currentEffectiveLocked(ctx)
		if err != nil {
			t.Fatalf("currentEffectiveLocked: %v", err)
		}
		assertCaps(t, eff.Config)
	})
}

func TestConfigRefusesOldPriceFieldNamesWithNewNames(t *testing.T) {
	t.Parallel()

	cases := []struct {
		oldKey string
		newKey string
	}{
		{"micros_per_input_token", "micros_per_million_input_tokens"},
		{"micros_per_output_token", "micros_per_million_output_tokens"},
		{"micros_per_cache_token", "micros_per_million_cache_tokens"},
		{"micros_per_cache_write_token", "micros_per_million_cache_write_tokens"},
		{"micros_per_reasoning_token", "micros_per_million_reasoning_tokens"},
	}
	for _, tc := range cases {
		t.Run(tc.oldKey, func(t *testing.T) {
			t.Parallel()
			body := "version: 1\nmodels:\n  definitions:\n    primary:\n      protocol: openai_chat_compat\n      model: gpt-4o-mini\n      base_url: http://127.0.0.1:11434/v1\n      capabilities:\n        context_tokens: 128000\n        tokenizer: o200k_base\n        " + tc.oldKey + ": 10\n"
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}
			_, err := Load(path)
			if err == nil {
				t.Fatalf("expected Load to reject legacy key %q", tc.oldKey)
			}
			if !strings.Contains(err.Error(), tc.newKey) {
				t.Fatalf("error %q must name replacement %q", err.Error(), tc.newKey)
			}
		})
	}
}

func TestDiscoveryCatalogPricingAndUnknownPriceFlag(t *testing.T) {
	anthropicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"claude-sonnet-4-5-20250929"},{"id":"claude-custom-unlisted"}]}`))
	}))
	defer anthropicSrv.Close()

	geminiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-2.5-pro","supportedGenerationMethods":["generateContent"]},{"name":"models/gemini-unlisted","supportedGenerationMethods":["generateContent"]}]}`))
	}))
	defer geminiSrv.Close()

	openRouterSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"openai/gpt-4o-mini","pricing":{"prompt":"0.00000015","completion":"0.0000006"}}]}`))
	}))
	defer openRouterSrv.Close()

	svc, _, _ := newDiscoveryTestService(t, "version: 1\n")

	antRes, err := svc.DiscoverModels(t.Context(), nil, &appchannel.DiscoverModelsRequest{
		Provider:            "anthropic",
		Protocol:            model.ProtocolAnthropicMessages,
		BaseURL:             anthropicSrv.URL + "/v1",
		TransientCredential: "sk-ant-test",
	})
	if err != nil || !antRes.OK {
		t.Fatalf("anthropic discover: err=%v res=%+v", err, antRes)
	}
	byID := map[string]appchannel.DiscoveredModel{}
	for _, m := range antRes.Models {
		byID[m.ID] = m
	}
	dated := byID["claude-sonnet-4-5-20250929"]
	if !dated.PriceKnown || dated.Pricing == nil || dated.Pricing.MicrosPerMillionInputTokens != 3_000_000 {
		t.Fatalf("dated anthropic model = %+v, want price_known=true input=3000000", dated)
	}
	unlisted := byID["claude-custom-unlisted"]
	if unlisted.PriceKnown || unlisted.Pricing != nil {
		t.Fatalf("unlisted anthropic model = %+v, want price_known=false nil pricing", unlisted)
	}

	gemRes, err := svc.DiscoverModels(t.Context(), nil, &appchannel.DiscoverModelsRequest{
		Provider:            "gemini",
		Protocol:            model.ProtocolGeminiNative,
		BaseURL:             geminiSrv.URL + "/v1beta",
		TransientCredential: "gem-test",
	})
	if err != nil || !gemRes.OK {
		t.Fatalf("gemini discover: err=%v res=%+v", err, gemRes)
	}
	gemByID := map[string]appchannel.DiscoveredModel{}
	for _, m := range gemRes.Models {
		gemByID[m.ID] = m
	}
	if !gemByID["gemini-2.5-pro"].PriceKnown || gemByID["gemini-2.5-pro"].Pricing.MicrosPerMillionInputTokens != 1_250_000 {
		t.Fatalf("gemini-2.5-pro = %+v, want price_known=true input=1250000", gemByID["gemini-2.5-pro"])
	}
	if gemByID["gemini-unlisted"].PriceKnown {
		t.Fatalf("gemini-unlisted = %+v, want price_known=false", gemByID["gemini-unlisted"])
	}

	orRes, err := svc.DiscoverModels(t.Context(), nil, &appchannel.DiscoverModelsRequest{
		Provider:            "openrouter",
		Protocol:            model.ProtocolOpenAIChatCompat,
		BaseURL:             openRouterSrv.URL + "/v1",
		TransientCredential: "sk-or-test",
	})
	if err != nil || !orRes.OK || len(orRes.Models) != 1 {
		t.Fatalf("openrouter discover: err=%v res=%+v", err, orRes)
	}
	if !orRes.Models[0].PriceKnown || orRes.Models[0].Pricing.MicrosPerMillionInputTokens != 150_000 || orRes.Models[0].Pricing.MicrosPerMillionOutputTokens != 600_000 {
		t.Fatalf("openrouter model = %+v, want 150000/600000", orRes.Models[0])
	}
}
