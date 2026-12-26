package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/platform/security"
)

func canonicalControlPlaneGroups() []string {
	return []string{
		"models",
		"personas",
		"channels",
		"self_improvement",
		"cognition",
		"media",
		"tools",
		"sandbox",
		"extensions",
		"broadcast",
		"security",
		"nodes",
		"smarthome",
		"canvas",
		"privacy",
		"network",
		"operations",
		"runtime",
		"bootstrap",
	}
}

func configStructTopLevelJSONKeys() []string {
	t := reflect.TypeFor[Config]()
	keys := make([]string, 0, t.NumField())
	for i := range t.NumField() {
		tag := t.Field(i).Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		if name != "" && name != "-" {
			keys = append(keys, name)
		}
	}
	slices.Sort(keys)
	return keys
}

func lookupSchemaNode(t *testing.T, root map[string]any, dotPath string) map[string]any {
	t.Helper()
	cur := root
	for _, seg := range strings.Split(dotPath, ".") {
		isArrayItem := strings.HasSuffix(seg, "[]")
		key := strings.TrimSuffix(seg, "[]")
		if key == "*" {
			next, ok := cur["additionalProperties"].(map[string]any)
			if !ok {
				t.Fatalf("schema path %q missing additionalProperties at %q", dotPath, seg)
			}
			cur = next
		} else {
			props, ok := cur["properties"].(map[string]any)
			if !ok {
				t.Fatalf("schema path %q has no properties object before %q", dotPath, seg)
			}
			next, ok := props[key].(map[string]any)
			if !ok {
				t.Fatalf("schema path %q missing property %q", dotPath, key)
			}
			cur = next
		}
		if isArrayItem {
			items, ok := cur["items"].(map[string]any)
			if !ok {
				t.Fatalf("schema path %q missing items object at %q", dotPath, seg)
			}
			cur = items
		}
	}
	return cur
}

func TestSchemaParityAllTopLevelSectionsExplicitlyGroupedAndDocumented(t *testing.T) {
	t.Parallel()

	raw := generatedSchema(t)
	goldenPath := filepath.Join(testdataDir, "golden", "config.schema.json")
	golden, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden schema: %v", err)
	}
	if !bytes.Equal(raw, golden) {
		t.Fatalf("testdata/golden/config.schema.json is stale; regenerate with -update")
	}

	var tree map[string]any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	props := schemaChild(t, tree, "properties")

	structKeys := configStructTopLevelJSONKeys()
	if len(props) != len(structKeys) {
		t.Fatalf("schema top-level section count = %d, struct count = %d", len(props), len(structKeys))
	}

	allowedGroups := canonicalControlPlaneGroups()
	bootstrapCount := 0
	mutableCount := 0
	for _, key := range structKeys {
		node := schemaChild(t, props, key)
		group, _ := node["x-aura-group"].(string)
		if group == "" || group == "advanced" {
			t.Errorf("top-level section %q fell into forbidden group %q", key, group)
		}
		if !slices.Contains(allowedGroups, group) {
			t.Errorf("top-level section %q has non-canonical x-aura-group %q", key, group)
		}
		label, _ := node["x-aura-label"].(string)
		if strings.TrimSpace(label) == "" {
			t.Errorf("top-level section %q missing x-aura-label", key)
		}
		help, _ := node["x-aura-help"].(string)
		desc, _ := node["description"].(string)
		if strings.TrimSpace(help) == "" || help != desc {
			t.Errorf("top-level section %q missing aligned description/x-aura-help (desc=%q help=%q)", key, desc, help)
		}
		order, _ := node["x-aura-order"].(float64)
		if order <= 0 {
			t.Errorf("top-level section %q missing positive x-aura-order", key)
		}
		tier, _ := node["x-aura-tier"].(float64)
		if int(tier) == TierBootstrap {
			bootstrapCount++
		} else {
			mutableCount++
		}
	}
	if bootstrapCount != 4 || mutableCount != len(structKeys)-4 {
		t.Fatalf("unexpected tier split: bootstrap=%d mutable=%d total=%d", bootstrapCount, mutableCount, len(structKeys))
	}

	expectedGroups := map[string]string{
		"archive":          "privacy",
		"desktop":          "sandbox",
		"image_generation": "media",
		"privacy":          "privacy",
		"telephony":        "media",
		"self_improvement": "self_improvement",
		"resilience":       "operations",
	}
	for sec, wantGroup := range expectedGroups {
		node := schemaChild(t, props, sec)
		if got, _ := node["x-aura-group"].(string); got != wantGroup {
			t.Errorf("section %q x-aura-group = %q, want %q", sec, got, wantGroup)
		}
	}
}

func schemaNodeHasHotReload(node map[string]any) bool {
	if node == nil {
		return false
	}
	if reload, _ := node["x-aura-reload"].(string); reload == ReloadHot {
		return true
	}
	if props, ok := node["properties"].(map[string]any); ok {
		for _, child := range props {
			if childMap, ok := child.(map[string]any); ok && schemaNodeHasHotReload(childMap) {
				return true
			}
		}
	}
	if addProps, ok := node["additionalProperties"].(map[string]any); ok {
		if schemaNodeHasHotReload(addProps) {
			return true
		}
	}
	if items, ok := node["items"].(map[string]any); ok {
		if schemaNodeHasHotReload(items) {
			return true
		}
	}
	return false
}

func TestSchemaParityEveryHotReloadSectionIsBackedByHook(t *testing.T) {
	t.Parallel()

	tree := schemaTree(t)
	props := schemaChild(t, tree, "properties")
	wired := WiredHotReloadSections()

	var schemaHot []string
	for name, rawNode := range props {
		node, ok := rawNode.(map[string]any)
		if !ok {
			continue
		}
		reload, _ := node["x-aura-reload"].(string)
		reloadTier, _ := node["x-aura-reload-tier"].(string)
		if reload != reloadTier {
			t.Errorf("section %q x-aura-reload (%q) != x-aura-reload-tier (%q)", name, reload, reloadTier)
		}
		if schemaNodeHasHotReload(node) {
			schemaHot = append(schemaHot, name)
			if !slices.Contains(wired, name) {
				t.Errorf("section %q claims x-aura-reload=%q without a wired Reloadable hook", name, ReloadHot)
			}
		}
	}
	slices.Sort(schemaHot)
	if !slices.Equal(schemaHot, wired) {
		t.Fatalf("hot-reloadable top-level sections = %v, want %v", schemaHot, wired)
	}

	for _, tc := range []struct {
		path       string
		wantReload string
	}{
		{path: "self_improvement.enabled", wantReload: ReloadHot},
		{path: "self_improvement.zones.skills", wantReload: ReloadHot},
		{path: "reviewer.enabled", wantReload: ReloadHot},
		{path: "proactive.enabled", wantReload: ReloadHot},
		{path: "privacy.egress_scrub", wantReload: ReloadHot},
		{path: "resilience.tool_retry.max_attempts", wantReload: ReloadHot},
		{path: "resilience.quarantine_alerts.enabled", wantReload: ReloadHot},
		{path: "resilience.dependency_circuit.failure_threshold", wantReload: ReloadRestart},
		{path: "security.approval_mode", wantReload: ReloadHot},
		{path: "security.sandbox_mode", wantReload: ReloadRestart},
		{path: "memory.enabled", wantReload: ReloadRestart},
		{path: "profile.enabled", wantReload: ReloadRestart},
		{path: "knowledge.context_mode", wantReload: ReloadRestart},
		{path: "channels.discord.enabled", wantReload: ReloadRestart},
		{path: "channels.app.keepalive_interval", wantReload: ReloadRestart},
		{path: "storage.path", wantReload: ReloadBootstrap},
	} {
		t.Run(tc.path, func(t *testing.T) {
			node := lookupSchemaNode(t, tree, tc.path)
			if got, _ := node["x-aura-reload"].(string); got != tc.wantReload {
				t.Fatalf("%s x-aura-reload = %q, want %q", tc.path, got, tc.wantReload)
			}
		})
	}
}

func TestSchemaParityAuditedEnumsBoundsUnitsAndWidgets(t *testing.T) {
	t.Parallel()

	tree := schemaTree(t)

	walkSchemas(tree, func(path string, node map[string]any) {
		if path == "$" {
			return
		}
		if group, _ := node["x-aura-group"].(string); group == "advanced" || group == "" {
			t.Errorf("node %s has invalid x-aura-group %q", path, group)
		}
		if label, _ := node["x-aura-label"].(string); strings.TrimSpace(label) == "" {
			t.Errorf("node %s missing x-aura-label", path)
		}
		if widget, _ := node["x-aura-widget"].(string); strings.TrimSpace(widget) == "" {
			t.Errorf("node %s missing x-aura-widget", path)
		}
		if secretRef, _ := node["x-aura-secret-ref"].(bool); secretRef {
			if widget, _ := node["x-aura-widget"].(string); widget != "secret_ref" {
				t.Errorf("secret ref node %s has x-aura-widget=%q, want secret_ref", path, widget)
			}
		}
	})

	auditedEnums := map[string][]string{
		"self_improvement.zones.skills":                 {selfimprove.LevelOff, selfimprove.LevelProposeOnly, selfimprove.LevelBuildAndApprove, selfimprove.LevelAutoIfProven},
		"self_improvement.zones.routines":               {selfimprove.LevelOff, selfimprove.LevelProposeOnly, selfimprove.LevelBuildAndApprove, selfimprove.LevelAutoIfProven},
		"self_improvement.zones.instructions":           {selfimprove.LevelOff, selfimprove.LevelProposeOnly, selfimprove.LevelBuildAndApprove, selfimprove.LevelAutoIfProven},
		"self_improvement.zones.curation":               {selfimprove.LevelOff, selfimprove.LevelProposeOnly, selfimprove.LevelBuildAndApprove, selfimprove.LevelAutoIfProven},
		"self_improvement.zones.configuration":          {selfimprove.LevelOff, selfimprove.LevelProposeOnly},
		"security.approval_mode":                        {string(security.ApprovalModeStrict), string(security.ApprovalModeAutoSafe), string(security.ApprovalModeBypass)},
		"security.sandbox_mode":                         {string(security.SandboxModeEnforce), string(security.SandboxModeNone)},
		"logging.level":                                 {"debug", "info", "warn", "error"},
		"logging.format":                                {"text", "json"},
		"privacy.classes[]":                             {"email", "phone", "card", "iban", "national_id"},
		"telemetry.exporter":                            {"none", "stdout", "otlp_grpc", "otlp_http"},
		"channels.telegram.accounts[].mode":             {"polling", "webhook"},
		"channels.slack.mode":                           {"socket", "http"},
		"models.definitions.*.capabilities.egress_zone": {"cloud", "local"},
		"agents.definitions[].audience":                 {"owner", "trusted", "public"},
		"agents.definitions[].tools_policy":             {"none", "listed", "all"},
		"agents.definitions[].memory_scope":             {"persona", "shared"},
		"agents.definitions[].privacy_mode":             {"hybrid", "scrub_cloud", "local_only"},
		"mesh.role":                                     {"primary", "standby", "mobile_edge", "witness"},
		"proactive.enabled_sources[]":                   {"approvals", "workflows", "schedule", "email", "web", "mcp", "goals", "personal", "nodes", "smart_home"},
		"speech.tts.reply_mode":                         {"off", "inbound_voice", "always"},
		"speech.tts.format":                             {"ogg_opus", "mp3", "wav"},
		"talk.realtime.adapter":                         {"cascade", "openai_realtime", "gemini_live", "generic_omni_ws"},
		"vision.detail":                                 {"auto", "low", "high"},
		"image_generation.default_quality":              {"draft", "standard", "high"},
		"meetings.default_jurisdiction_mode":            {"one_party", "all_party"},
		"desktop.default_target":                        {"virtual", "node"},
		"desktop.virtual.display_backend":               {"xvfb", "wayland_headless"},
		"mcp.servers[].transport":                       {"stdio", "streamable_http", "legacy_sse"},
		"knowledge.context_mode":                        {"auto", "on_demand"},
		"knowledge.embedding.api_style":                 {"openai", "gemini", "ollama"},
		"knowledge.rerank.api_style":                    {"cohere", "voyage", "tei"},
		"runtime.delivery_mode":                         {"queue", "steer", "interrupt"},
		"hooks.rules[].event":                           {"pre_tool_use", "post_tool_use", "stop"},
		"hooks.rules[].mode":                            {"builtin_guard", "script"},
		"hooks.rules[].failure_policy":                  {"fail_closed", "fail_open"},
		"archive.retired_public_keys[].status":          {"active", "retired", "revoked"},
		"delegation.signing_key_alg":                    {"ed25519", "ecdsa_p256", "ml_dsa_65"},
		"telephony.provider.kind":                       {"", "twilio", "telnyx", "sip_ws"},
		"purchases.issuer.provider":                     {"", "stripe_issuing", "privacy", "lithic"},
	}
	for path, want := range auditedEnums {
		t.Run("enum/"+path, func(t *testing.T) {
			node := lookupSchemaNode(t, tree, path)
			rawEnum, ok := node["enum"].([]any)
			if !ok {
				t.Fatalf("%s missing enum array", path)
			}
			got := make([]string, len(rawEnum))
			for i, v := range rawEnum {
				got[i], _ = v.(string)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("%s enum = %v, want %v", path, got, want)
			}
		})
	}

	for _, tc := range []struct {
		path       string
		wantMin    float64
		wantMax    float64
		wantUnit   string
		wantWidget string
	}{
		{path: "self_improvement.max_proposals_per_cycle", wantMin: 1, wantMax: 5, wantWidget: "number"},
		{path: "self_improvement.per_proposal_budget_micros", wantMin: 50000, wantMax: 5000000, wantUnit: "usd_micros", wantWidget: "usd_micros"},
		{path: "self_improvement.stale_skill_days", wantMin: 7, wantMax: 365, wantUnit: "days", wantWidget: "number"},
		{path: "self_improvement.stale_routine_days", wantMin: 7, wantMax: 365, wantUnit: "days", wantWidget: "number"},
		{path: "self_improvement.reject_cooldown_occurrences", wantMin: 1, wantMax: 1000, wantWidget: "number"},
		{path: "staff.max_fan_out", wantMin: 1, wantMax: 8, wantWidget: "number"},
		{path: "broadcast.agent_notices_per_hour", wantMin: 1, wantMax: 60, wantWidget: "number"},
		{path: "context.micro_compact.min_stride_pressure_ratio", wantMin: 0, wantMax: 0.99, wantWidget: "number"},
		{path: "server.port", wantMin: 1, wantMax: 65535, wantWidget: "number"},
	} {
		t.Run("bounds/"+tc.path, func(t *testing.T) {
			node := lookupSchemaNode(t, tree, tc.path)
			gotMin, okMin := node["minimum"].(float64)
			gotMax, okMax := node["maximum"].(float64)
			if !okMin || !okMax || gotMin != tc.wantMin || gotMax != tc.wantMax {
				t.Fatalf("%s bounds = (%v..%v), want (%v..%v)", tc.path, gotMin, gotMax, tc.wantMin, tc.wantMax)
			}
			if tc.wantUnit != "" {
				if gotUnit, _ := node["x-aura-unit"].(string); gotUnit != tc.wantUnit {
					t.Fatalf("%s x-aura-unit = %q, want %q", tc.path, gotUnit, tc.wantUnit)
				}
			}
			if gotWidget, _ := node["x-aura-widget"].(string); gotWidget != tc.wantWidget {
				t.Fatalf("%s x-aura-widget = %q, want %q", tc.path, gotWidget, tc.wantWidget)
			}
		})
	}

	for _, tc := range []struct {
		path       string
		wantWidget string
	}{
		{path: "self_improvement.zones.skills", wantWidget: "segmented"},
		{path: "self_improvement.zones.configuration", wantWidget: "segmented"},
		{path: "self_improvement.proposer_model_route", wantWidget: "model_route"},
		{path: "self_improvement.destination_alias", wantWidget: "broadcast_alias"},
		{path: "broadcast.destinations", wantWidget: "kv_map"},
		{path: "channels.discord.accounts", wantWidget: "object_list"},
		{path: "proactive.brief_topics", wantWidget: "string_list"},
	} {
		t.Run("widget/"+tc.path, func(t *testing.T) {
			node := lookupSchemaNode(t, tree, tc.path)
			if got, _ := node["x-aura-widget"].(string); got != tc.wantWidget {
				t.Fatalf("%s x-aura-widget = %q, want %q", tc.path, got, tc.wantWidget)
			}
		})
	}
}

func TestSelfImprovementAndPrivacyBiometricOnLowerGuardrails(t *testing.T) {
	t.Parallel()

	baseDefault, err := LoadEffective(&EffectiveOptions{})
	if err != nil {
		t.Fatalf("LoadEffective default: %v", err)
	}
	baseEnabled, err := LoadEffective(&EffectiveOptions{
		OverlayMap: map[string]any{
			"self_improvement": map[string]any{
				"enabled":                    true,
				"benchmark_gate_enabled":     true,
				"max_proposals_per_cycle":    3,
				"per_proposal_budget_micros": int64(500000),
				"zones": map[string]any{
					"skills": selfimprove.LevelBuildAndApprove,
				},
			},
			"privacy": map[string]any{
				"egress_scrub":      true,
				"local_ner_enabled": false,
			},
		},
	})
	if err != nil {
		t.Fatalf("LoadEffective enabled: %v", err)
	}

	cases := []struct {
		name          string
		base          *EffectiveConfig
		patch         map[string]any
		wantValid     bool
		wantBiometric bool
		wantRestart   bool
		wantReason    string
	}{
		{
			name:          "enable_self_improvement_requires_biometric",
			base:          baseDefault,
			patch:         map[string]any{"self_improvement": map[string]any{"enabled": true}},
			wantValid:     true,
			wantBiometric: true,
			wantRestart:   false,
			wantReason:    "guardrail_lowering:self_improvement.enabled",
		},
		{
			name:          "disable_self_improvement_stays_low_friction",
			base:          baseEnabled,
			patch:         map[string]any{"self_improvement": map[string]any{"enabled": false}},
			wantValid:     true,
			wantBiometric: false,
			wantRestart:   false,
		},
		{
			name:          "widen_zone_skills_requires_biometric",
			base:          baseEnabled,
			patch:         map[string]any{"self_improvement": map[string]any{"zones": map[string]any{"skills": selfimprove.LevelAutoIfProven}}},
			wantValid:     true,
			wantBiometric: true,
			wantRestart:   false,
			wantReason:    "guardrail_lowering:self_improvement.zones.skills",
		},
		{
			name:          "tighten_zone_skills_stays_low_friction",
			base:          baseEnabled,
			patch:         map[string]any{"self_improvement": map[string]any{"zones": map[string]any{"skills": selfimprove.LevelProposeOnly}}},
			wantValid:     true,
			wantBiometric: false,
			wantRestart:   false,
		},
		{
			name:      "configuration_zone_auto_if_proven_fails_closed",
			base:      baseEnabled,
			patch:     map[string]any{"self_improvement": map[string]any{"zones": map[string]any{"configuration": selfimprove.LevelAutoIfProven}}},
			wantValid: false,
		},
		{
			name:          "disable_benchmark_gate_requires_biometric",
			base:          baseEnabled,
			patch:         map[string]any{"self_improvement": map[string]any{"benchmark_gate_enabled": false}},
			wantValid:     true,
			wantBiometric: true,
			wantRestart:   false,
			wantReason:    "guardrail_lowering:self_improvement.benchmark_gate_enabled",
		},
		{
			name:          "increase_max_proposals_requires_biometric",
			base:          baseEnabled,
			patch:         map[string]any{"self_improvement": map[string]any{"max_proposals_per_cycle": 5}},
			wantValid:     true,
			wantBiometric: true,
			wantRestart:   false,
			wantReason:    "guardrail_lowering:self_improvement.max_proposals_per_cycle",
		},
		{
			name:          "decrease_max_proposals_stays_low_friction",
			base:          baseEnabled,
			patch:         map[string]any{"self_improvement": map[string]any{"max_proposals_per_cycle": 1}},
			wantValid:     true,
			wantBiometric: false,
			wantRestart:   false,
		},
		{
			name:          "increase_per_proposal_budget_requires_biometric",
			base:          baseEnabled,
			patch:         map[string]any{"self_improvement": map[string]any{"per_proposal_budget_micros": int64(1000000)}},
			wantValid:     true,
			wantBiometric: true,
			wantRestart:   false,
			wantReason:    "guardrail_lowering:self_improvement.per_proposal_budget_micros",
		},
		{
			name:          "decrease_per_proposal_budget_stays_low_friction",
			base:          baseEnabled,
			patch:         map[string]any{"self_improvement": map[string]any{"per_proposal_budget_micros": int64(200000)}},
			wantValid:     true,
			wantBiometric: false,
			wantRestart:   false,
		},
		{
			name:          "adjust_cycle_interval_stays_low_friction_hot",
			base:          baseEnabled,
			patch:         map[string]any{"self_improvement": map[string]any{"cycle_interval": "12h"}},
			wantValid:     true,
			wantBiometric: false,
			wantRestart:   false,
		},
		{
			name:          "enable_privacy_egress_scrub_stays_low_friction_hot",
			base:          baseDefault,
			patch:         map[string]any{"privacy": map[string]any{"egress_scrub": true}},
			wantValid:     true,
			wantBiometric: false,
			wantRestart:   false,
		},
		{
			name:          "disable_privacy_egress_scrub_requires_biometric",
			base:          baseEnabled,
			patch:         map[string]any{"privacy": map[string]any{"egress_scrub": false}},
			wantValid:     true,
			wantBiometric: true,
			wantRestart:   false,
			wantReason:    "guardrail_lowering:privacy.egress_scrub",
		},
		{
			name:          "remove_privacy_pii_class_requires_biometric",
			base:          baseEnabled,
			patch:         map[string]any{"privacy": map[string]any{"classes": []any{"email"}}},
			wantValid:     true,
			wantBiometric: true,
			wantRestart:   false,
			wantReason:    "guardrail_lowering:privacy.classes",
		},
		{
			name:          "resilience_tool_retry_is_hot",
			base:          baseDefault,
			patch:         map[string]any{"resilience": map[string]any{"tool_retry": map[string]any{"max_attempts": 4}}},
			wantValid:     true,
			wantBiometric: false,
			wantRestart:   false,
		},
		{
			name:          "resilience_dependency_circuit_is_honestly_restart",
			base:          baseDefault,
			patch:         map[string]any{"resilience": map[string]any{"dependency_circuit": map[string]any{"failure_threshold": 8}}},
			wantValid:     true,
			wantBiometric: false,
			wantRestart:   true,
		},
		{
			name: "channels_app_relay_enable_is_hot_and_biometric_always",
			base: baseDefault,
			patch: map[string]any{
				"channels": map[string]any{
					"app": map[string]any{
						"relay": map[string]any{
							"enabled": true,
							"url":     "wss://relay.example.com",
						},
					},
				},
			},
			wantValid:     true,
			wantBiometric: true,
			wantRestart:   false,
		},
		{
			name: "channels_app_relay_backoff_is_hot_and_low_friction",
			base: baseDefault,
			patch: map[string]any{
				"channels": map[string]any{
					"app": map[string]any{
						"relay": map[string]any{
							"max_concurrent_clients": 4,
						},
					},
				},
			},
			wantValid:     true,
			wantBiometric: false,
			wantRestart:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := ValidateAndClassifyPatch(tc.base, tc.patch, nil)
			if err != nil {
				t.Fatalf("ValidateAndClassifyPatch: %v", err)
			}
			if plan.Valid != tc.wantValid {
				t.Fatalf("Valid = %v, want %v (errors=%+v)", plan.Valid, tc.wantValid, plan.Errors)
			}
			if !tc.wantValid {
				return
			}
			if plan.BiometricRequired != tc.wantBiometric {
				t.Fatalf("BiometricRequired = %v, want %v (reasons=%v)", plan.BiometricRequired, tc.wantBiometric, plan.BiometricReasons)
			}
			if plan.RestartRequired != tc.wantRestart {
				t.Fatalf("RestartRequired = %v, want %v (restart_fields=%v)", plan.RestartRequired, tc.wantRestart, plan.RestartFields)
			}
			if tc.wantReason != "" && !slices.Contains(plan.BiometricReasons, tc.wantReason) {
				t.Fatalf("BiometricReasons = %v, want %q", plan.BiometricReasons, tc.wantReason)
			}
		})
	}
}
