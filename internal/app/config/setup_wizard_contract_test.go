package config

import (
	"context"
	"strings"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestSetupWizardPatchesValidateAgainstSchema(t *testing.T) {
	cleanup := secret.RegisterVaultResolver(func(name string) (string, error) {
		return "vault-resolved-" + name, nil
	})
	t.Cleanup(cleanup)

	eff, err := LoadEffective(&EffectiveOptions{})
	if err != nil {
		t.Fatalf("LoadEffective: %v", err)
	}

	makePatch := func(providerID, protocol, baseURL, sessionBehavior, modelID, secretName, agentRole string, includeAuthFields bool) map[string]any {
		providerEntry := map[string]any{
			"protocol":    protocol,
			"base_url":    baseURL,
			"api_key_ref": "vault://" + secretName,
		}
		if includeAuthFields {
			providerEntry["auth_scheme"] = "bearer"
			providerEntry["session_behavior"] = sessionBehavior
		}
		return map[string]any{
			"models": map[string]any{
				"providers": map[string]any{
					providerID: providerEntry,
				},
				"definitions": map[string]any{
					"wizard_primary": map[string]any{
						"provider":    providerID,
						"model":       modelID,
						"api_key_ref": "vault://" + secretName,
						"capabilities": map[string]any{
							"context_tokens": 128000,
							"tokenizer":      "heuristic",
						},
					},
				},
				"routing": map[string]any{
					"agent":       agentRole,
					"summarize":   "auxiliary",
					"title":       "auxiliary",
					"curation":    "auxiliary",
					"compression": "auxiliary",
					"profiling":   "auxiliary",
				},
			},
			"model_routes": map[string]any{
				"default":   map[string]any{"candidates": []any{"wizard_primary"}},
				"primary":   map[string]any{"candidates": []any{"wizard_primary"}},
				"auxiliary": map[string]any{"candidates": []any{"wizard_primary"}},
			},
			"agents": map[string]any{
				"definitions": []any{
					map[string]any{
						"id":     "aura",
						"name":   "Aura",
						"soul":   "You are Aura.",
						"limits": map[string]any{"budget_tokens": 16000},
					},
				},
			},
			"security": map[string]any{
				"approval_mode": "auto_safe",
			},
		}
	}

	cases := []struct {
		name    string
		patch   map[string]any
		wantErr string
	}{
		{
			name:  "anthropic_wizard_patch",
			patch: makePatch("anthropic", "anthropic_messages", "https://api.anthropic.com", "none", "claude-sonnet-4-5", "anthropic_api_key", "primary", true),
		},
		{
			name:  "opencode_go_wizard_patch",
			patch: makePatch("opencode-go", "openai_responses", "https://opencode.ai/zen/go", "opencode-session", "claude-sonnet-4-5", "opencode_api_key", "primary", true),
		},
		{
			name:  "custom_provider_wizard_patch",
			patch: makePatch("custom", "openai_chat_compat", "https://gateway.example.com/v1", "none", "my-model", "custom_provider_api_key", "primary", true),
		},
		{
			name:  "omitted_auth_and_session_behavior_default_safely",
			patch: makePatch("openai", "openai_responses", "https://api.openai.com/v1", "", "gpt-4.1", "openai_api_key", "primary", false),
		},
		{
			name:    "invalid_agent_role_default_rejected",
			patch:   makePatch("anthropic", "anthropic_messages", "https://api.anthropic.com", "none", "claude-sonnet-4-5", "anthropic_api_key", "default", true),
			wantErr: "role is not supported",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := ValidateAndClassifyPatch(eff, tc.patch, nil)
			if err != nil {
				t.Fatalf("ValidateAndClassifyPatch(%s): %v", tc.name, err)
			}
			if tc.wantErr != "" {
				if plan.Valid {
					t.Fatalf("expected patch %s to fail containing %q, but it was valid", tc.name, tc.wantErr)
				}
				found := false
				for _, e := range plan.Errors {
					if strings.Contains(e.Message, tc.wantErr) {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("patch %s errors = %+v, want message containing %q", tc.name, plan.Errors, tc.wantErr)
				}
				return
			}
			if !plan.Valid {
				t.Fatalf("patch %s invalid: %+v", tc.name, plan.Errors)
			}
		})
	}
}

func TestControlServiceSetupWizardApplyWithCapabilities(t *testing.T) {
	cleanup := secret.RegisterVaultResolver(func(name string) (string, error) {
		return "vault-resolved-" + name, nil
	})
	t.Cleanup(cleanup)

	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, configcontrol.Schema())
	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	restarted := false
	svc, err := NewControlService(&ControlServiceOptions{
		Store: store,
		RestartFunc: func(_ context.Context) error {
			restarted = true
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}

	patch := map[string]any{
		"models": map[string]any{
			"providers": map[string]any{
				"opencode-go": map[string]any{
					"protocol":         "openai_responses",
					"base_url":         "https://opencode.ai/zen/go",
					"auth_scheme":      "bearer",
					"session_behavior": "opencode-session",
					"api_key_ref":      "vault://opencode_api_key",
				},
			},
			"definitions": map[string]any{
				"wizard_primary": map[string]any{
					"provider":    "opencode-go",
					"model":       "deepseek-v4.1-flash",
					"api_key_ref": "vault://opencode_api_key",
					"capabilities": map[string]any{
						"context_tokens": 128000,
						"tokenizer":      "cl100k_base",
						"unmetered":      true,
					},
				},
			},
			"routing": map[string]any{
				"agent":       "primary",
				"summarize":   "auxiliary",
				"title":       "auxiliary",
				"curation":    "auxiliary",
				"compression": "auxiliary",
				"profiling":   "auxiliary",
			},
		},
		"model_routes": map[string]any{
			"default":   map[string]any{"candidates": []any{"wizard_primary"}},
			"primary":   map[string]any{"candidates": []any{"wizard_primary"}},
			"auxiliary": map[string]any{"candidates": []any{"wizard_primary"}},
		},
		"agents": map[string]any{
			"definitions": []any{
				map[string]any{
					"id":     "main",
					"name":   "Aura",
					"soul":   "You are Aura.",
					"limits": map[string]any{"budget_tokens": 16000},
				},
			},
		},
		"security": map[string]any{
			"approval_mode": "auto_safe",
		},
		"capabilities": map[string]any{
			"enabled": []any{"provider-search", "public-web"},
		},
		"channels": map[string]any{
			"app": map[string]any{
				"enabled":         true,
				"public_base_url": "http://localhost:8285",
			},
		},
	}

	rawPlan, err := svc.Validate(ctx, appchannel.ConfigValidateRequest{
		BaseRevision: 0,
		Patch:        patch,
	})
	if err != nil {
		t.Fatalf("Validate setup patch: %v", err)
	}
	plan, ok := rawPlan.(*PatchPlan)
	if !ok || !plan.Valid {
		t.Fatalf("expected valid setup plan, got %+v", rawPlan)
	}
	if !plan.RestartRequired {
		t.Fatal("expected RestartRequired = true for setup patch with capabilities.enabled")
	}

	dev, sign := newTestOwnerDeviceAndSigner(t, svc)
	proof := sign(configcontrol.ActionConfigApply, 0, patch)
	res, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision:      0,
		Patch:             patch,
		Reason:            "initial setup wizard",
		UnlockProof:       proof,
		RestartAfterApply: plan.RestartRequired,
	})
	if err != nil {
		t.Fatalf("Apply setup patch: %v", err)
	}
	if !res.Restarting || !restarted {
		t.Fatalf("expected setup apply to trigger restart, res=%+v restarted=%v", res, restarted)
	}
}
