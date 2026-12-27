package config

import (
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

const (
	TierHot       = 1
	TierRestart   = 2
	TierBootstrap = 3

	ReloadHot       = "hot"
	ReloadRestart   = "restart"
	ReloadBootstrap = "bootstrap"

	BiometricNever     = "never"
	BiometricOnLower   = "on_lower"
	BiometricSensitive = "sensitive"
	BiometricAlways    = "always"

	MeshScopeGlobal    = "global"
	MeshScopeNodeLocal = "node_local"
)

type FieldMeta struct {
	Tier      int
	Reload    string
	Biometric string
	MeshScope string
	Group     string
}

func FieldMetaForPath(dotPath string) FieldMeta {
	p := normalizeMetaPath(dotPath)
	if m, ok := exactFieldMeta(p); ok {
		return m
	}
	section := p
	if head, _, found := strings.Cut(p, "."); found {
		section = head
	}
	return sectionMeta(section)
}

func normalizeMetaPath(dotPath string) string {
	p := strings.TrimPrefix(strings.TrimSpace(dotPath), ".")
	if p == "" {
		return ""
	}
	parts := strings.Split(p, ".")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		if idx := strings.IndexByte(part, '['); idx >= 0 {
			part = part[:idx]
		}
		out = append(out, part)
	}
	return strings.Join(out, ".")
}

func exactFieldMeta(p string) (FieldMeta, bool) {
	switch p {
	case "version", "storage.path", "master_key_ref", "bootstrap_listen", "config_mode", "safe_mode":
		return FieldMeta{Tier: TierBootstrap, Reload: ReloadBootstrap, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "bootstrap"}, true
	case "storage.backup_at", "storage.backup_every", "storage.backup_retention":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeNodeLocal, Group: "operations"}, true
	case "security.approval_mode":
		return FieldMeta{Tier: TierRestart, Reload: ReloadHot, Biometric: BiometricOnLower, MeshScope: MeshScopeGlobal, Group: "security"}, true
	case "security.sandbox_mode":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "security"}, true
	case "diagnostics.sentry_dsn_ref":
		return FieldMeta{Tier: TierRestart, Reload: ReloadHot, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "operations"}, true
	case "owner.identities":
		return FieldMeta{Tier: TierHot, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeGlobal, Group: "cognition"}, true
	case "owner.timezone":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "cognition"}, true
	case "scheduler.default_timezone",
		"scheduler.day_reminder_time",
		"scheduler.max_cost_per_run_micros",
		"scheduler.max_parked_runs_per_owner",
		"scheduler.test_timeout":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "broadcast"}, true
	}

	switch {
	case strings.HasPrefix(p, "owner.identities."):
		return FieldMeta{Tier: TierHot, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeGlobal, Group: "cognition"}, true
	case strings.HasPrefix(p, "skills.roots"):
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "security"}, true
	case strings.HasPrefix(p, "tools.exec"):
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "security"}, true
	case strings.HasPrefix(p, "workflows.definitions_dir"):
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "tools"}, true
	case strings.HasPrefix(p, "channels.http"):
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "channels"}, true
	case strings.HasPrefix(p, "channels.slack"):
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "channels"}, true
	case strings.HasPrefix(p, "channels.app.enabled"),
		strings.HasPrefix(p, "channels.app.listen_address"),
		strings.HasPrefix(p, "channels.app.public_base_url"),
		strings.HasPrefix(p, "channels.app.tls_cert_file"),
		strings.HasPrefix(p, "channels.app.tls_key_file"),
		strings.HasPrefix(p, "channels.app.max_devices"),
		strings.HasPrefix(p, "channels.app.device_idle_expiry"):
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "channels"}, true
	case p == "channels.app.phone_address",
		p == "channels.app.relay.enabled",
		p == "channels.app.relay.url":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "channels"}, true
	case p == "channels.app.relay",
		strings.HasPrefix(p, "channels.app.relay."):
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeNodeLocal, Group: "channels"}, true
	case p == "channels.app.trusted_proxies",
		p == "channels.app.client_ip_header":
		return FieldMeta{Tier: TierRestart, Reload: ReloadHot, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "channels"}, true
	case p == "channels.app.web",
		p == "channels.app.web.stay_days",
		p == "channels.app.web.max_days":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricOnLower, MeshScope: MeshScopeGlobal, Group: "channels"}, true
	case p == "channels.app.push.gateway_allowed":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "channels"}, true
	case strings.HasPrefix(p, "channels.app."):
		return FieldMeta{Tier: TierHot, Reload: ReloadRestart, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "channels"}, true
	case strings.HasPrefix(p, "resilience.dependency_circuit"):
		return FieldMeta{Tier: TierHot, Reload: ReloadRestart, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "operations"}, true
	case p == "self_improvement.enabled",
		p == "self_improvement.max_proposals_per_cycle",
		p == "self_improvement.per_proposal_budget_micros",
		p == "self_improvement.benchmark_gate_enabled",
		p == "self_improvement.zones",
		strings.HasPrefix(p, "self_improvement.zones."):
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricOnLower, MeshScope: MeshScopeGlobal, Group: "self_improvement"}, true
	case strings.HasPrefix(p, "self_improvement."):
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "self_improvement"}, true
	case p == "privacy.mode",
		p == "privacy.egress_scrub",
		p == "privacy.local_ner_enabled",
		p == "privacy.classes":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricOnLower, MeshScope: MeshScopeGlobal, Group: "privacy"}, true
	case strings.HasPrefix(p, "privacy."):
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "privacy"}, true
	case strings.HasPrefix(p, "canvas.mcp_apps_enabled"):
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeGlobal, Group: "canvas"}, true
	case p == "smarthome.enabled",
		strings.HasPrefix(p, "smarthome.base_url"),
		strings.HasPrefix(p, "smarthome.token_ref"),
		strings.HasPrefix(p, "smarthome.allow_private_endpoint"),
		strings.HasPrefix(p, "smarthome.tls_ca_file"):
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "smarthome"}, true
	case isSensitiveModelBaseURL(p):
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricSensitive, MeshScope: MeshScopeGlobal, Group: "models"}, true
	case isOnLowerAgentField(p):
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricOnLower, MeshScope: MeshScopeGlobal, Group: "personas"}, true
	case isSensitiveAgentField(p):
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricSensitive, MeshScope: MeshScopeGlobal, Group: "personas"}, true
	}
	return FieldMeta{}, false
}

func isSensitiveModelBaseURL(p string) bool {
	if !strings.HasSuffix(p, ".base_url") {
		return false
	}
	return strings.HasPrefix(p, "models.providers.") || strings.HasPrefix(p, "models.definitions.")
}

func isOnLowerAgentField(p string) bool {
	if !strings.HasPrefix(p, "agents.definitions.") {
		return false
	}
	parts := strings.Split(p, ".")
	if len(parts) < 3 {
		return false
	}
	tail := parts[len(parts)-1]
	switch tail {
	case "tools", "tools_policy", "plugins", "delegates_to", "devices":
		return true
	default:
		return false
	}
}

func isSensitiveAgentField(p string) bool {
	if !strings.HasPrefix(p, "agents.definitions.") {
		return false
	}
	parts := strings.Split(p, ".")
	if len(parts) < 3 {
		return false
	}
	tail := parts[len(parts)-1]
	if tail == "principal_tools" || tail == "public_tools" || tail == "audience" {
		return true
	}
	if len(parts) >= 4 && parts[len(parts)-2] == "a2a" && tail == "expose" {
		return true
	}
	if len(parts) >= 4 && parts[len(parts)-2] == "bot" && (tail == "spend_per_day_micros" || tail == "auto_go_live_synced") {
		return true
	}
	return false
}

func WiredHotReloadSections() []string {
	return []string{
		"agents",
		"broadcast",
		"channels",
		"diagnostics",
		"logging",
		"meetings",
		"model_routes",
		"models",
		"owner",
		"privacy",
		"proactive",
		"resilience",
		"reviewer",
		"scheduler",
		"security",
		"self_improvement",
		"smarthome",
		"storage",
		"usage",
	}
}

func sectionMeta(section string) FieldMeta {
	switch section {
	case "version", "master_key_ref", "bootstrap_listen", "config_mode", "safe_mode":
		return FieldMeta{Tier: TierBootstrap, Reload: ReloadBootstrap, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "bootstrap"}
	case "agents":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "personas"}
	case "bindings", "staff", "children", "command_center":
		return FieldMeta{Tier: TierHot, Reload: ReloadRestart, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "personas"}
	case "models", "model_routes", "usage":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "models"}
	case "owner", "memory", "profile", "context", "knowledge", "plan", "limitations", "skills":
		return FieldMeta{Tier: TierHot, Reload: ReloadRestart, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "cognition"}
	case "broadcast", "proactive":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "broadcast"}
	case "scheduler", "goals":
		return FieldMeta{Tier: TierHot, Reload: ReloadRestart, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "broadcast"}
	case "self_improvement":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricOnLower, MeshScope: MeshScopeGlobal, Group: "self_improvement"}
	case "reviewer":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricOnLower, MeshScope: MeshScopeGlobal, Group: "security"}
	case "vision", "speech", "talk":
		return FieldMeta{Tier: TierHot, Reload: ReloadRestart, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "media"}
	case "meetings":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricAlways, MeshScope: MeshScopeGlobal, Group: "media"}
	case "image_generation":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeGlobal, Group: "media"}
	case "telephony":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "media"}
	case "logging", "diagnostics":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeNodeLocal, Group: "operations"}
	case "resilience":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "operations"}
	case "terminal":
		return FieldMeta{Tier: TierHot, Reload: ReloadRestart, Biometric: BiometricNever, MeshScope: MeshScopeNodeLocal, Group: "operations"}
	case "channels":
		return FieldMeta{Tier: TierHot, Reload: ReloadRestart, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "channels"}
	case "nodes":
		return FieldMeta{Tier: TierHot, Reload: ReloadRestart, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "nodes"}
	case "ambient":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeGlobal, Group: "nodes"}
	case "canvas":
		return FieldMeta{Tier: TierHot, Reload: ReloadRestart, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "canvas"}
	case "smarthome":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "smarthome"}
	case "privacy":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricOnLower, MeshScope: MeshScopeGlobal, Group: "privacy"}
	case "archive":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "privacy"}
	case "purchases":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeGlobal, Group: "security"}
	case "tools", "workflows":
		return FieldMeta{Tier: TierHot, Reload: ReloadRestart, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "tools"}
	case "security":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeGlobal, Group: "security"}
	case "access":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeGlobal, Group: "security"}
	case "capabilities", "hooks", "delegation", "constitution":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "security"}
	case "mcp", "mcp_server", "federation", "plugins", "registry":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeGlobal, Group: "extensions"}
	case "interpreter", "browser", "desktop", "lsp", "code_mode":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "sandbox"}
	case "server", "webhook", "health", "telemetry", "sync", "mesh":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "network"}
	case "runtime", "replay", "storage":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "runtime"}
	default:
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "advanced"}
	}
}

func inferWidget(s *jsonschema.Schema) string {
	if s == nil {
		return "text"
	}
	if s.Extra != nil {
		if secretRef, ok := s.Extra["x-aura-secret-ref"].(bool); ok && secretRef {
			return "secret_ref"
		}
		if unit, ok := s.Extra["x-aura-unit"].(string); ok && unit == "usd_micros" {
			return "usd_micros"
		}
	}
	if len(s.Enum) > 0 {
		if len(s.Enum) <= 4 {
			return "segmented"
		}
		return "select"
	}
	switch s.Type {
	case "boolean":
		return "toggle"
	case "integer", "number":
		return "number"
	case "array":
		if s.Items != nil && s.Items.Type == "object" {
			return "object_list"
		}
		return "string_list"
	case "object":
		if len(s.Properties) == 0 && s.AdditionalProperties != nil && s.AdditionalProperties.Not == nil {
			return "kv_map"
		}
		return "section"
	case "string":
		switch s.Pattern {
		case durationPattern:
			return "duration"
		case byteSizePattern:
			return "byte_size"
		case refPattern:
			return "secret_ref"
		default:
			return "text"
		}
	default:
		return "text"
	}
}

func annotateSchema(root *jsonschema.Schema) {
	if root == nil {
		return
	}
	var walk func(s *jsonschema.Schema, metaPath, enrichPath string) *jsonschema.Schema
	walk = func(s *jsonschema.Schema, metaPath, enrichPath string) *jsonschema.Schema {
		if s == nil {
			return nil
		}
		if s.Not != nil && s.Type == "" && len(s.Properties) == 0 && s.Items == nil && s.AdditionalProperties == nil {
			return s
		}
		cp := *s
		if len(s.Properties) > 0 {
			props := make(map[string]*jsonschema.Schema, len(s.Properties))
			for name, child := range s.Properties {
				nextMeta := name
				nextEnrich := name
				if metaPath != "" {
					nextMeta = metaPath + "." + name
				}
				if enrichPath != "" {
					nextEnrich = enrichPath + "." + name
				}
				props[name] = walk(child, nextMeta, nextEnrich)
			}
			cp.Properties = props
		}
		if s.AdditionalProperties != nil {
			nextMeta := "*"
			nextEnrich := "*"
			if metaPath != "" {
				nextMeta = metaPath + ".*"
			}
			if enrichPath != "" {
				nextEnrich = enrichPath + ".*"
			}
			cp.AdditionalProperties = walk(s.AdditionalProperties, nextMeta, nextEnrich)
		}
		if s.Items != nil {
			cp.Items = walk(s.Items, metaPath, enrichPath+"[]")
		}
		if metaPath != "" {
			meta := FieldMetaForPath(metaPath)
			extra := make(map[string]any, len(s.Extra)+12)
			for k, v := range s.Extra {
				extra[k] = v
			}
			extra["x-aura-tier"] = meta.Tier
			extra["x-aura-reload"] = meta.Reload
			extra["x-aura-reload-tier"] = meta.Reload
			extra["x-aura-biometric"] = meta.Biometric
			extra["x-aura-mesh-scope"] = meta.MeshScope
			extra["x-aura-group"] = meta.Group
			cp.Extra = extra
			enrichSchemaNode(&cp, enrichPath)
			if _, hasWidget := cp.Extra["x-aura-widget"]; !hasWidget {
				cp.Extra["x-aura-widget"] = inferWidget(&cp)
			}
		}
		return &cp
	}
	annotated := walk(root, "", "")
	*root = *annotated
}
