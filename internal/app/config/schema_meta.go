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
	case "security.approval_mode":
		return FieldMeta{Tier: TierRestart, Reload: ReloadHot, Biometric: BiometricOnLower, MeshScope: MeshScopeGlobal, Group: "security"}, true
	case "security.sandbox_mode":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "security"}, true
	}

	switch {
	case strings.HasPrefix(p, "skills.roots"):
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "security"}, true
	case strings.HasPrefix(p, "tools.workspace"), strings.HasPrefix(p, "tools.exec"):
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "security"}, true
	case strings.HasPrefix(p, "workflows.definitions_dir"):
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "workflows"}, true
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
	case strings.HasPrefix(p, "channels.app."):
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "channels"}, true
	case strings.HasPrefix(p, "canvas.mcp_apps_enabled"):
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeGlobal, Group: "canvas"}, true
	case strings.HasPrefix(p, "smarthome.base_url"),
		strings.HasPrefix(p, "smarthome.allow_private_endpoint"),
		strings.HasPrefix(p, "smarthome.tls_ca_file"):
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "smarthome"}, true
	case isSensitiveModelBaseURL(p):
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricSensitive, MeshScope: MeshScopeGlobal, Group: "models"}, true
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

func isSensitiveAgentField(p string) bool {
	if !strings.HasPrefix(p, "agents.definitions.") {
		return false
	}
	parts := strings.Split(p, ".")
	if len(parts) < 3 {
		return false
	}
	tail := parts[len(parts)-1]
	if tail == "tools" || tail == "principal_tools" || tail == "public_tools" || tail == "audience" {
		return true
	}
	if len(parts) >= 4 && parts[len(parts)-2] == "a2a" && tail == "expose" {
		return true
	}
	return false
}

func sectionMeta(section string) FieldMeta {
	switch section {
	case "version", "master_key_ref", "bootstrap_listen", "config_mode", "safe_mode":
		return FieldMeta{Tier: TierBootstrap, Reload: ReloadBootstrap, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "bootstrap"}
	case "agents", "bindings", "staff", "children", "command_center":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "personas"}
	case "models", "model_routes", "usage":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "models"}
	case "owner", "memory", "profile", "context", "knowledge", "plan", "limitations", "skills":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "cognition"}
	case "broadcast", "scheduler", "proactive", "goals":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "broadcast"}
	case "reviewer", "self_improvement":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricOnLower, MeshScope: MeshScopeGlobal, Group: "security"}
	case "vision", "speech", "talk", "meetings", "resilience":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "media"}
	case "logging", "terminal":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeNodeLocal, Group: "operations"}
	case "channels":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "channels"}
	case "nodes":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "nodes"}
	case "ambient":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeGlobal, Group: "nodes"}
	case "canvas":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "canvas"}
	case "smarthome":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "smarthome"}
	case "purchases":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeGlobal, Group: "security"}
	case "tools", "workflows":
		return FieldMeta{Tier: TierHot, Reload: ReloadHot, Biometric: BiometricNever, MeshScope: MeshScopeGlobal, Group: "tools"}
	case "security":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeGlobal, Group: "security"}
	case "access":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeGlobal, Group: "security"}
	case "capabilities", "hooks", "delegation", "constitution":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeNodeLocal, Group: "security"}
	case "mcp", "mcp_server", "federation", "plugins", "registry":
		return FieldMeta{Tier: TierRestart, Reload: ReloadRestart, Biometric: BiometricAlways, MeshScope: MeshScopeGlobal, Group: "extensions"}
	case "interpreter", "browser", "lsp", "code_mode":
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
	}
	if len(s.Enum) > 0 {
		return "select"
	}
	switch s.Type {
	case "boolean":
		return "toggle"
	case "integer", "number":
		return "number"
	case "array":
		return "list"
	case "object":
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
	var walk func(s *jsonschema.Schema, path string) *jsonschema.Schema
	walk = func(s *jsonschema.Schema, path string) *jsonschema.Schema {
		if s == nil {
			return nil
		}
		if s.Not != nil && s.Type == "" && len(s.Properties) == 0 && s.Items == nil && s.AdditionalProperties == nil {
			return s
		}
		cp := *s
		if path != "" {
			meta := FieldMetaForPath(path)
			extra := make(map[string]any, len(s.Extra)+6)
			for k, v := range s.Extra {
				extra[k] = v
			}
			extra["x-aura-tier"] = meta.Tier
			extra["x-aura-reload"] = meta.Reload
			extra["x-aura-biometric"] = meta.Biometric
			extra["x-aura-mesh-scope"] = meta.MeshScope
			extra["x-aura-group"] = meta.Group
			extra["x-aura-widget"] = inferWidget(&cp)
			cp.Extra = extra
		}
		if len(s.Properties) > 0 {
			props := make(map[string]*jsonschema.Schema, len(s.Properties))
			for name, child := range s.Properties {
				next := name
				if path != "" {
					next = path + "." + name
				}
				props[name] = walk(child, next)
			}
			cp.Properties = props
		}
		if s.AdditionalProperties != nil {
			next := "*"
			if path != "" {
				next = path + ".*"
			}
			cp.AdditionalProperties = walk(s.AdditionalProperties, next)
		}
		if s.Items != nil {
			cp.Items = walk(s.Items, path)
		}
		return &cp
	}
	annotated := walk(root, "")
	*root = *annotated
}
