package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeAdaptiveConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

func TestLoad_AdaptiveRoutingValidation(t *testing.T) {
	t.Run("disabled adaptive routing skips route checks", func(t *testing.T) {
		path := writeAdaptiveConfig(t, `version: 1
models:
  adaptive:
    enabled: false
    fast_route: nonexistent
`)
		if _, err := Load(path); err != nil {
			t.Fatalf("disabled adaptive config rejected: %v", err)
		}
	})

	t.Run("enabled adaptive routing accepts valid fast and deep definitions", func(t *testing.T) {
		path := writeAdaptiveConfig(t, `version: 1
models:
  definitions:
    primary:
      protocol: openai_responses
      model: gpt-5
      base_url: https://api.openai.com/v1
      api_key_ref: env://OPENAI_API_KEY
      capabilities:
        streaming: true
        tools: true
        context_tokens: 128000
        tokenizer: cl100k
    fast_model:
      protocol: openai_responses
      model: gpt-5-mini
      base_url: https://api.openai.com/v1
      api_key_ref: env://OPENAI_API_KEY
      capabilities:
        streaming: true
        tools: true
        context_tokens: 32000
        tokenizer: cl100k
  adaptive:
    enabled: true
    fast_route: fast_model
    deep_route: primary
`)
		res, err := Load(path)
		if err != nil {
			t.Fatalf("valid adaptive config rejected: %v", err)
		}
		if res.Config.Models.Adaptive == nil || !res.Config.Models.Adaptive.Enabled || res.Config.Models.Adaptive.FastRoute != "fast_model" {
			t.Fatalf("adaptive = %+v", res.Config.Models.Adaptive)
		}
	})

	t.Run("enabled adaptive routing rejects unknown fast_route", func(t *testing.T) {
		path := writeAdaptiveConfig(t, `version: 1
models:
  adaptive:
    enabled: true
    fast_route: missing_route
`)
		_, err := Load(path)
		if err == nil || !strings.Contains(err.Error(), "models.adaptive.fast_route") {
			t.Fatalf("err = %v, want models.adaptive.fast_route error", err)
		}
	})

	t.Run("persona adaptive_routing validates enabled unknown route and allows disabled override", func(t *testing.T) {
		const validModels = `models:
  definitions:
    primary:
      protocol: openai_responses
      model: gpt-5
      base_url: https://api.openai.com/v1
      api_key_ref: env://OPENAI_API_KEY
      capabilities:
        streaming: true
        tools: true
        context_tokens: 128000
        tokenizer: cl100k
    fast_model:
      protocol: openai_responses
      model: gpt-5-mini
      base_url: https://api.openai.com/v1
      api_key_ref: env://OPENAI_API_KEY
      capabilities:
        streaming: true
        tools: true
        context_tokens: 32000
        tokenizer: cl100k
  adaptive:
    enabled: true
    fast_route: fast_model
    deep_route: primary
`
		badPersona := writeAdaptiveConfig(t, "version: 1\n"+validModels+`agents:
  definitions:
    - id: helper
      description: helper
      instructions: help
      adaptive_routing:
        enabled: true
        fast_route: missing_persona_route
`)
		if _, err := Load(badPersona); err == nil || !strings.Contains(err.Error(), "agents.definitions[0].adaptive_routing.fast_route") {
			t.Fatalf("bad persona err = %v, want agents.definitions[0].adaptive_routing.fast_route", err)
		}

		disabledPersona := writeAdaptiveConfig(t, "version: 1\n"+validModels+`agents:
  definitions:
    - id: helper
      description: helper
      instructions: help
      adaptive_routing:
        enabled: false
        fast_route: nonexistent_ignored
`)
		if _, err := Load(disabledPersona); err != nil {
			t.Fatalf("persona adaptive_routing enabled:false override rejected: %v", err)
		}
	})
}
