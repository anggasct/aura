package config

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/channels/telegram"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
)

func TestReferencesAreValidatedOnceAndJoined(t *testing.T) {
	const canaryEnv = "AURA_TEST_REFERENCES_CANARY"
	const canary = "canary-secret-for-reference-screening"
	t.Setenv(canaryEnv, canary)
	ref, err := secret.ParseRef("env://" + canaryEnv)
	if err != nil {
		t.Fatalf("ParseRef: %v", err)
	}
	cfg := Default()
	cfg.Telemetry.CredentialRef = ref
	cfg.Models.Definitions = map[string]model.Definition{"defined": {}}
	cfg.ModelRoutes = map[string]model.ModelRoute{"fast": {Candidates: []string{"undefined-definition"}}}
	cfg.Bindings = []auraagent.Binding{{Persona: "default", Channel: auraagent.BindingChannelDiscord, Account: "undefined-account", GuildID: "123"}}
	cfg.Owner = &principal.Owner{Name: "owner " + canary}
	doc, err := parseDocument([]byte("version: 1\n"))
	if err != nil {
		t.Fatalf("parseDocument: %v", err)
	}

	err = validateReferences(&cfg, doc)

	if err == nil {
		t.Fatal("validateReferences accepted three dangling references")
	}
	problems := strings.Split(err.Error(), "\n")
	if len(problems) != 3 {
		t.Fatalf("validateReferences reported %d problems, want 3: %v", len(problems), err)
	}
	for _, want := range []string{
		"model_routes.fast: config_invalid: references unknown model definition",
		"bindings[0].account: binding_invalid: \"undefined-account\" is not a configured channels.discord.accounts name",
		"owner.name: owner_secret_invalid: must not repeat a configured secret value",
	} {
		if !slices.Contains(problems, want) {
			t.Errorf("validateReferences = %v, want the problem %q", problems, want)
		}
	}
	if strings.Contains(err.Error(), canary) {
		t.Errorf("validateReferences leaks the secret value: %v", err)
	}
}

func TestReferenceHelpersGuardNilPointers(t *testing.T) {
	for _, tc := range []struct {
		name string
		path string
		run  func() error
	}{
		{"webhook nil", "webhook", func() error { return webhookListenProblem(nil, "") }},
		{"telegram discord tokens nil telegram", "channels.telegram", func() error { return telegramDiscordTokenProblems(nil, nil)[0] }},
		{"telegram discord tokens nil discord", "channels.discord", func() error { return telegramDiscordTokenProblems(&telegram.Config{}, nil)[0] }},
		{"telegram owner nil telegram", "channels.telegram", func() error { return telegramOwnerProblem(nil, nil) }},
		{"email owner nil email", "channels.email", func() error { return emailOwnerProblem(nil, nil) }},
		{"bindings nil channels", "channels", func() error { return bindingAccountProblems(nil, nil)[0] }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run()
			if err == nil {
				t.Fatalf("helper accepted a nil pointer, want a coded problem at %q", tc.path)
			}
			if !fault.HasCode(err, configkit.ErrorCodeInvalid) {
				t.Fatalf("helper error = %v, want code %q", err, configkit.ErrorCodeInvalid)
			}
			field, _ := errors.AsType[*configkit.FieldError](err)
			if field == nil || field.Path != tc.path {
				t.Fatalf("helper error = %v, want field path %q", err, tc.path)
			}
		})
	}
}

func TestLimitationEvalJudgeRouteReferenceValidation(t *testing.T) {
	t.Parallel()
	baseDoc, err := parseDocument([]byte("version: 1\n"))
	if err != nil {
		t.Fatalf("parseDocument(base): %v", err)
	}
	explicitDoc, err := parseDocument([]byte("version: 1\nlimitations:\n  eval:\n    judge_route: unknown-route\n"))
	if err != nil {
		t.Fatalf("parseDocument(explicit): %v", err)
	}

	cfgDefault := Default()
	cfgDefault.Models.Definitions = map[string]model.Definition{"primary": {}}
	if err := limitationEvalRouteProblem(&cfgDefault, baseDoc); err != nil {
		t.Fatalf("default unset auxiliary on single-model config failed: %v", err)
	}

	cfgUnknown := Default()
	cfgUnknown.Models.Definitions = map[string]model.Definition{"primary": {}}
	cfgUnknown.Limitations.Eval.JudgeRoute = "unknown-route"
	if err := limitationEvalRouteProblem(&cfgUnknown, explicitDoc); !fault.HasCode(err, configkit.ErrorCodeInvalid) {
		t.Fatalf("explicit unknown judge_route err = %v, want %s", err, configkit.ErrorCodeInvalid)
	}

	cfgUnknownEmptyModels := Default()
	cfgUnknownEmptyModels.Models.Definitions = nil
	cfgUnknownEmptyModels.Limitations.Eval.JudgeRoute = "unknown-route"
	if err := limitationEvalRouteProblem(&cfgUnknownEmptyModels, explicitDoc); !fault.HasCode(err, configkit.ErrorCodeInvalid) {
		t.Fatalf("explicit unknown judge_route with empty models.definitions err = %v, want %s", err, configkit.ErrorCodeInvalid)
	}

	cfgDef := Default()
	cfgDef.Models.Definitions = map[string]model.Definition{"primary": {}, "judge": {}}
	cfgDef.Limitations.Eval.JudgeRoute = "judge"
	if err := limitationEvalRouteProblem(&cfgDef, explicitDoc); err != nil {
		t.Fatalf("known model definition judge_route failed: %v", err)
	}

	cfgRoute := Default()
	cfgRoute.Models.Definitions = map[string]model.Definition{"primary": {}}
	cfgRoute.ModelRoutes = map[string]model.ModelRoute{"judge-pool": {Candidates: []string{"primary"}}}
	cfgRoute.Limitations.Eval.JudgeRoute = "judge-pool"
	if err := limitationEvalRouteProblem(&cfgRoute, explicitDoc); err != nil {
		t.Fatalf("known model_routes judge_route failed: %v", err)
	}
}

func TestValidateRoutingAcceptsProviderFirstModelRoutes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		yaml    string
		wantErr bool
	}{
		{
			name: "slugged definitions with auxiliary and primary model_routes pass",
			yaml: `version: 1
models:
  providers:
    openai:
      protocol: openai_responses
      auth_scheme: bearer
      session_behavior: none
      base_url: https://api.openai.com/v1
  definitions:
    openai_gpt_4o:
      provider: openai
      model: gpt-4o
      api_key_ref: env://OPENAI_API_KEY
      capabilities:
        context_tokens: 128000
        tokenizer: o200k_base
    openai_gpt_4o_mini:
      provider: openai
      model: gpt-4o-mini
      api_key_ref: env://OPENAI_API_KEY
      capabilities:
        context_tokens: 128000
        tokenizer: o200k_base
  routing:
    agent: primary
    summarize: auxiliary
model_routes:
  primary:
    candidates:
      - openai_gpt_4o
  auxiliary:
    candidates:
      - openai_gpt_4o_mini
`,
			wantErr: false,
		},
		{
			name: "empty model_route candidates without matching definition fails",
			yaml: `version: 1
models:
  providers:
    openai:
      protocol: openai_responses
      auth_scheme: bearer
      session_behavior: none
      base_url: https://api.openai.com/v1
  definitions:
    openai_gpt_4o:
      provider: openai
      model: gpt-4o
      api_key_ref: env://OPENAI_API_KEY
      capabilities:
        context_tokens: 128000
        tokenizer: o200k_base
  routing:
    summarize: auxiliary
model_routes:
  auxiliary:
    candidates: []
`,
			wantErr: true,
		},
		{
			name: "missing auxiliary definition and route fails",
			yaml: `version: 1
models:
  providers:
    openai:
      protocol: openai_responses
      auth_scheme: bearer
      session_behavior: none
      base_url: https://api.openai.com/v1
  definitions:
    openai_gpt_4o:
      provider: openai
      model: gpt-4o
      api_key_ref: env://OPENAI_API_KEY
      capabilities:
        context_tokens: 128000
        tokenizer: o200k_base
  routing:
    summarize: auxiliary
model_routes:
  primary:
    candidates:
      - openai_gpt_4o
`,
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			eff, err := LoadEffective(&EffectiveOptions{
				BaseYAMLBytes: []byte(tc.yaml),
			})
			if tc.wantErr {
				if err == nil {
					t.Fatal("LoadEffective succeeded, want config_invalid error")
				}
				if !fault.HasCode(err, configkit.ErrorCodeInvalid) {
					t.Fatalf("LoadEffective err = %v, want %s", err, configkit.ErrorCodeInvalid)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadEffective failed: %v", err)
			}
			if eff.Config.Models.Routing["summarize"] != "auxiliary" {
				t.Fatalf("routing[summarize] = %q, want auxiliary", eff.Config.Models.Routing["summarize"])
			}
		})
	}
}

func TestLoadEffectiveSingleModelPatchWithoutAuxiliary(t *testing.T) {
	t.Setenv("AURA_TEST_SINGLE_MODEL_KEY", "test-single-model-key")

	base, err := LoadEffective(&EffectiveOptions{})
	if err != nil {
		t.Fatalf("LoadEffective(base): %v", err)
	}

	primaryDefs := map[string]any{
		"primary": map[string]any{
			"protocol":    model.ProtocolOpenAIChatCompat,
			"model":       "gpt-4o-mini",
			"base_url":    "http://127.0.0.1:11434/v1",
			"api_key_ref": "env://AURA_TEST_SINGLE_MODEL_KEY",
			"capabilities": map[string]any{
				"context_tokens": 128000,
				"tokenizer":      "o200k_base",
				"egress_zone":    model.EgressZoneLocal,
			},
		},
	}
	singleModelPatch := map[string]any{
		"models": map[string]any{
			"definitions": primaryDefs,
		},
	}
	plan, err := ValidateAndClassifyPatch(base, singleModelPatch, nil)
	if err != nil {
		t.Fatalf("ValidateAndClassifyPatch(single model): %v", err)
	}
	if !plan.Valid {
		t.Fatalf("single model patch rejected: %+v", plan.Errors)
	}

	explicitBrokenRouting := map[string]any{
		"models": map[string]any{
			"definitions": primaryDefs,
			"routing": map[string]any{
				"summarize": "auxiliary",
			},
		},
	}
	brokenPlan, err := ValidateAndClassifyPatch(base, explicitBrokenRouting, nil)
	if err != nil {
		t.Fatalf("ValidateAndClassifyPatch(explicit broken routing): %v", err)
	}
	if brokenPlan.Valid {
		t.Fatal("explicit dangling models.routing.summarize unexpectedly accepted")
	}
}
