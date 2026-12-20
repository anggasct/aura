package config

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/secret"
)

func TestMobileCuratedPatchesValidateAgainstSchema(t *testing.T) {
	cleanup := secret.RegisterVaultResolver(func(name string) (string, error) {
		return "vault-resolved-" + name, nil
	})
	t.Cleanup(cleanup)

	eff, err := LoadEffective(&EffectiveOptions{})
	if err != nil {
		t.Fatalf("LoadEffective: %v", err)
	}

	cases := []struct {
		name          string
		patch         map[string]any
		wantBiometric bool
		wantRestart   bool
	}{
		{
			name: "models_and_budget",
			patch: map[string]any{
				"models": map[string]any{
					"definitions": map[string]any{
						"primary": map[string]any{
							"provider":    "anthropic",
							"model":       "claude-sonnet-4-5",
							"base_url":    "https://api.anthropic.com",
							"api_key_ref": "vault://anthropic_api_key",
							"capabilities": map[string]any{
								"context_tokens": 200000,
								"tokenizer":      "claude",
							},
						},
						"auxiliary": map[string]any{
							"provider":    "anthropic",
							"model":       "claude-sonnet-4-5",
							"base_url":    "https://api.anthropic.com",
							"api_key_ref": "vault://anthropic_api_key",
							"capabilities": map[string]any{
								"context_tokens": 200000,
								"tokenizer":      "claude",
							},
						},
					},
				},
				"model_routes": map[string]any{
					"default": map[string]any{
						"candidates": []any{"primary"},
					},
				},
				"limitations": map[string]any{
					"eval": map[string]any{
						"judge_route": "default",
					},
				},
				"usage": map[string]any{
					"daily_budget_micros":   int64(10_000_000),
					"monthly_budget_micros": int64(150_000_000),
				},
			},
			wantBiometric: true,
			wantRestart:   true,
		},
		{
			name: "models_and_usage_hot_reload_only",
			patch: map[string]any{
				"models": map[string]any{
					"definitions": map[string]any{
						"primary": map[string]any{
							"provider":    "anthropic",
							"model":       "claude-sonnet-4-5",
							"base_url":    "https://api.anthropic.com",
							"api_key_ref": "vault://anthropic_api_key",
							"capabilities": map[string]any{
								"context_tokens": 200000,
								"tokenizer":      "claude",
							},
						},
						"auxiliary": map[string]any{
							"provider":    "anthropic",
							"model":       "claude-sonnet-4-5",
							"base_url":    "https://api.anthropic.com",
							"api_key_ref": "vault://anthropic_api_key",
							"capabilities": map[string]any{
								"context_tokens": 200000,
								"tokenizer":      "claude",
							},
						},
					},
				},
				"model_routes": map[string]any{
					"default": map[string]any{
						"candidates": []any{"primary"},
					},
				},
				"usage": map[string]any{
					"daily_budget_micros":   int64(10_000_000),
					"monthly_budget_micros": int64(150_000_000),
				},
			},
			wantBiometric: true,
			wantRestart:   false,
		},
		{
			name: "ollama_local_model",
			patch: map[string]any{
				"models": map[string]any{
					"definitions": map[string]any{
						"primary": map[string]any{
							"protocol": "openai_chat_compat",
							"model":    "llama3.3",
							"base_url": "http://127.0.0.1:11434/v1",
							"capabilities": map[string]any{
								"egress_zone":    "local",
								"context_tokens": 32768,
								"tokenizer":      "heuristic",
							},
						},
						"auxiliary": map[string]any{
							"protocol": "openai_chat_compat",
							"model":    "llama3.3",
							"base_url": "http://127.0.0.1:11434/v1",
							"capabilities": map[string]any{
								"egress_zone":    "local",
								"context_tokens": 32768,
								"tokenizer":      "heuristic",
							},
						},
					},
				},
				"model_routes": map[string]any{
					"default": map[string]any{
						"candidates": []any{"primary"},
					},
				},
				"limitations": map[string]any{
					"eval": map[string]any{
						"judge_route": "default",
					},
				},
			},
			wantBiometric: true,
			wantRestart:   true,
		},
		{
			name: "personas_inline_soul_and_budget",
			patch: map[string]any{
				"agents": map[string]any{
					"definitions": []any{
						map[string]any{
							"id":           "main",
							"name":         "Aura",
							"model_route":  "default",
							"soul":         "You are Aura, calm and concise.",
							"soul_file":    "",
							"instructions": "",
							"limits": map[string]any{
								"budget_tokens": 48000,
							},
						},
					},
				},
			},
		},
		{
			name: "channels_telegram_and_app_persist",
			patch: map[string]any{
				"channels": map[string]any{
					"telegram": map[string]any{
						"enabled": true,
						"accounts": []any{
							map[string]any{
								"name":             "default",
								"persona":          "main",
								"bot_token_ref":    "vault://telegram_bot_token",
								"allowed_user_ids": []any{"123456789"},
							},
						},
					},
					"app": map[string]any{
						"enabled":         true,
						"public_base_url": "http://127.0.0.1:8285",
					},
				},
			},
			wantBiometric: true,
			wantRestart:   true,
		},
		{
			name: "security_and_reviewer",
			patch: map[string]any{
				"security": map[string]any{
					"approval_mode": "auto_safe",
					"sandbox_mode":  "enforce",
				},
				"reviewer": map[string]any{
					"enabled": true,
				},
				"access": map[string]any{
					"standing_grant_ttl": "24h",
				},
			},
			wantBiometric: true,
			wantRestart:   true,
		},
		{
			name: "broadcast_quiet_hours",
			patch: map[string]any{
				"broadcast": map[string]any{
					"timezone": "Asia/Jakarta",
					"quiet_hours": map[string]any{
						"enabled": true,
						"start":   "22:30",
						"end":     "06:30",
					},
					"max_digest_items": 20,
					"max_delivery_age": "24h",
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := ValidateAndClassifyPatch(eff, tc.patch, nil)
			if err != nil {
				t.Fatalf("ValidateAndClassifyPatch(%s): %v", tc.name, err)
			}
			if !plan.Valid {
				t.Fatalf("patch %s invalid: %+v", tc.name, plan.Errors)
			}
			if plan.BiometricRequired != tc.wantBiometric {
				t.Fatalf("patch %s biometric_required = %v, want %v (reasons=%v)", tc.name, plan.BiometricRequired, tc.wantBiometric, plan.BiometricReasons)
			}
			if plan.RestartRequired != tc.wantRestart {
				t.Fatalf("patch %s restart_required = %v, want %v", tc.name, plan.RestartRequired, tc.wantRestart)
			}
		})
	}
}
