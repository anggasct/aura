package config

import (
	"slices"
	"testing"
)

func TestWebSignInConfigValidationAndBiometricOnLowerDirection(t *testing.T) {
	t.Parallel()

	eff, err := LoadEffective(&EffectiveOptions{
		BaseYAMLBytes: []byte("version: 1\n"),
	})
	if err != nil {
		t.Fatalf("LoadEffective: %v", err)
	}

	tightenPlan, err := ValidateAndClassifyPatch(eff, map[string]any{
		"channels": map[string]any{
			"app": map[string]any{
				"web": map[string]any{
					"stay_days": 7,
					"max_days":  30,
				},
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("ValidateAndClassifyPatch(tighten): %v", err)
	}
	if !tightenPlan.Valid || tightenPlan.BiometricRequired {
		t.Fatalf("lowering stay_days/max_days should be valid without biometric unlock: %+v", tightenPlan)
	}
	if tightenPlan.RestartRequired {
		t.Fatalf("web stay_days/max_days should be hot-reloaded without restart: %+v", tightenPlan)
	}

	loosenStayPlan, err := ValidateAndClassifyPatch(eff, map[string]any{
		"channels": map[string]any{
			"app": map[string]any{
				"web": map[string]any{
					"stay_days": 60,
				},
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("ValidateAndClassifyPatch(loosen stay_days): %v", err)
	}
	if !loosenStayPlan.Valid || !loosenStayPlan.BiometricRequired {
		t.Fatalf("increasing stay_days must require biometric unlock: %+v", loosenStayPlan)
	}
	if !slices.Contains(loosenStayPlan.BiometricReasons, "guardrail_lowering:channels.app.web.stay_days") {
		t.Fatalf("missing guardrail_lowering:channels.app.web.stay_days in reasons: %v", loosenStayPlan.BiometricReasons)
	}

	loosenMaxPlan, err := ValidateAndClassifyPatch(eff, map[string]any{
		"channels": map[string]any{
			"app": map[string]any{
				"web": map[string]any{
					"max_days": 365,
				},
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("ValidateAndClassifyPatch(loosen max_days): %v", err)
	}
	if !loosenMaxPlan.Valid || !loosenMaxPlan.BiometricRequired {
		t.Fatalf("increasing max_days must require biometric unlock: %+v", loosenMaxPlan)
	}
	if !slices.Contains(loosenMaxPlan.BiometricReasons, "guardrail_lowering:channels.app.web.max_days") {
		t.Fatalf("missing guardrail_lowering:channels.app.web.max_days in reasons: %v", loosenMaxPlan.BiometricReasons)
	}

	proxyPlan, err := ValidateAndClassifyPatch(eff, map[string]any{
		"channels": map[string]any{
			"app": map[string]any{
				"trusted_proxies":  []any{"127.0.0.1/32", "10.0.0.0/8"},
				"client_ip_header": "X-Forwarded-For",
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("ValidateAndClassifyPatch(proxies): %v", err)
	}
	if !proxyPlan.Valid || !proxyPlan.BiometricRequired {
		t.Fatalf("trusted_proxies / client_ip_header must require biometric unlock: %+v", proxyPlan)
	}
	if proxyPlan.RestartRequired {
		t.Fatalf("trusted_proxies / client_ip_header are ReloadHot: %+v", proxyPlan)
	}

	invalidCases := []struct {
		name  string
		patch map[string]any
	}{
		{
			name: "stay_days_gt_max_days",
			patch: map[string]any{
				"channels": map[string]any{"app": map[string]any{"web": map[string]any{"stay_days": 60, "max_days": 30}}},
			},
		},
		{
			name: "stay_days_above_90",
			patch: map[string]any{
				"channels": map[string]any{"app": map[string]any{"web": map[string]any{"stay_days": 91}}},
			},
		},
		{
			name: "max_days_above_365",
			patch: map[string]any{
				"channels": map[string]any{"app": map[string]any{"web": map[string]any{"max_days": 366}}},
			},
		},
		{
			name: "invalid_trusted_proxy_cidr",
			patch: map[string]any{
				"channels": map[string]any{"app": map[string]any{"trusted_proxies": []any{"not-an-ip"}}},
			},
		},
		{
			name: "invalid_client_ip_header",
			patch: map[string]any{
				"channels": map[string]any{"app": map[string]any{"client_ip_header": "X-Custom-Spoof"}},
			},
		},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			plan, pErr := ValidateAndClassifyPatch(eff, tc.patch, nil)
			if pErr != nil {
				t.Fatalf("ValidateAndClassifyPatch(%s): %v", tc.name, pErr)
			}
			if plan.Valid {
				t.Fatalf("expected invalid patch for %s, got valid: %+v", tc.name, plan)
			}
		})
	}
}
