package configcontrol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/secret"
)

type SecretScopeLookup func(name string) (scope string, found bool)

func matchesPathPrefix(p, prefix string) bool {
	return p == prefix || strings.HasPrefix(p, prefix+".")
}

func IsNodeLocalPath(dotPath string) bool {
	p := strings.TrimPrefix(strings.TrimSpace(dotPath), ".")
	if p == "" {
		return true
	}
	parts := strings.Split(p, ".")
	cleanParts := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		if idx := strings.IndexByte(part, '['); idx >= 0 {
			part = part[:idx]
		}
		cleanParts = append(cleanParts, part)
	}
	p = strings.Join(cleanParts, ".")

	switch p {
	case "version", "storage.path", "master_key_ref", "bootstrap_listen", "config_mode", "safe_mode", "security.sandbox_mode":
		return true
	}
	nodeLocalPrefixes := []string{
		"skills.roots",
		"project_folder.root_path",
		"tools.exec",
		"workflows.definitions_dir",
		"channels.http",
		"channels.app.enabled",
		"channels.app.listen_address",
		"channels.app.public_base_url",
		"channels.app.phone_address",
		"channels.app.tls_cert_file",
		"channels.app.tls_key_file",
		"channels.app.max_devices",
		"channels.app.device_idle_expiry",
		"channels.app.relay",
		"smarthome.base_url",
		"smarthome.allow_private_endpoint",
		"smarthome.tls_ca_file",
		"telephony.public_webhook_base_url",
	}
	for _, pref := range nodeLocalPrefixes {
		if matchesPathPrefix(p, pref) {
			return true
		}
	}

	section := p
	if head, _, found := strings.Cut(p, "."); found {
		section = head
	}
	switch section {
	case "agents", "bindings", "staff", "children",
		"models", "model_routes", "usage",
		"owner", "memory", "profile", "context", "knowledge", "plan", "limitations", "skills",
		"broadcast", "scheduler", "proactive", "goals",
		"reviewer", "self_improvement",
		"vision", "speech", "talk", "telephony", "resilience",
		"channels", "nodes", "smarthome", "tools", "workflows",
		"security", "access",
		"mcp", "mcp_server", "federation", "plugins", "registry":
		return false
	default:
		return true
	}
}

// StripDeprecatedConfigFields removes settings that no longer exist and returns
// those the owner should hear about.
func StripDeprecatedConfigFields(root map[string]any) []RetiredSetting {
	if root == nil {
		return nil
	}
	retired := stripRetiredSettings(root)
	channels, ok := root["channels"].(map[string]any)
	if !ok {
		return retired
	}
	appCfg, ok := channels["app"].(map[string]any)
	if !ok {
		return retired
	}
	if relay, ok := appCfg["relay"].(map[string]any); ok {
		delete(relay, "allowed_public_relay")
	}
	if push, ok := appCfg["push"].(map[string]any); ok {
		delete(push, "unifiedpush")
	}
	return retired
}

func ValidateGlobalPatchMap(patch map[string]any, secretScopeLookup SecretScopeLookup) error {
	if len(patch) == 0 {
		return nil
	}
	var violations []string
	seen := map[string]bool{}
	add := func(msg string) {
		if !seen[msg] {
			seen[msg] = true
			violations = append(violations, msg)
		}
	}

	var walk func(v any, prefix string)
	walk = func(v any, prefix string) {
		if prefix == "channels.app.relay.allowed_public_relay" ||
			prefix == "channels.app.push.unifiedpush" ||
			strings.HasPrefix(prefix, "channels.app.push.unifiedpush.") {
			return
		}
		switch node := v.(type) {
		case map[string]any:
			if len(node) == 0 && prefix != "" && IsNodeLocalPath(prefix) {
				add(prefix + ": node_local field is forbidden inside a global mesh_scope revision")
				return
			}
			for k, child := range node {
				next := k
				if prefix != "" {
					next = prefix + "." + k
				}
				walk(child, next)
			}
		case []any:
			if prefix != "" && IsNodeLocalPath(prefix) {
				add(prefix + ": node_local field is forbidden inside a global mesh_scope revision")
			}
			for _, item := range node {
				walk(item, prefix)
			}
		case string:
			if prefix != "" && IsNodeLocalPath(prefix) {
				add(prefix + ": node_local field is forbidden inside a global mesh_scope revision")
			}
			trimmed := strings.TrimSpace(node)
			if strings.HasPrefix(trimmed, "env://") || strings.HasPrefix(trimmed, "file://") {
				add(prefix + ": host-local secret reference (env:// or file://) is forbidden inside a global mesh_scope revision")
				return
			}
			if strings.HasPrefix(trimmed, "vault://") && secretScopeLookup != nil {
				if parsed, err := secret.ParseRef(trimmed); err == nil {
					if vaultName, ok := parsed.VaultName(); ok {
						if sc, found := secretScopeLookup(vaultName); found && sc == MeshScopeNodeLocal {
							add(fmt.Sprintf("%s: vault secret %q has node_local scope and cannot be referenced in a global revision", prefix, vaultName))
						}
					}
				}
			}
		default:
			if prefix != "" && IsNodeLocalPath(prefix) {
				add(prefix + ": node_local field is forbidden inside a global mesh_scope revision")
			}
		}
	}
	walk(patch, "")

	if len(violations) > 0 {
		slices.Sort(violations)
		return errorf(ErrorCodeMeshScopeViolation, "%s", strings.Join(violations, "; "))
	}
	if err := validateGlobalAgentToolsPolicy(patch); err != nil {
		return err
	}
	return nil
}

func validateGlobalAgentToolsPolicy(patch map[string]any) error {
	agentsMap, ok := patch["agents"].(map[string]any)
	if !ok {
		return nil
	}
	defs, ok := agentsMap["definitions"].([]any)
	if !ok {
		return nil
	}
	for i, rawDef := range defs {
		defMap, ok := rawDef.(map[string]any)
		if !ok {
			continue
		}
		id, _ := defMap["id"].(string)
		if auraagent.IsBuiltinID(id) || auraagent.IsRetiredBuiltinID(id) {
			continue
		}
		policy, _ := defMap["tools_policy"].(string)
		rawTools, _ := defMap["tools"].([]any)
		if strings.TrimSpace(policy) == "" && len(rawTools) == 0 {
			return errorf(ErrorCodePersonaToolsPolicyRequired, "agents.definitions[%d].tools_policy is required when tools is empty", i)
		}
	}
	return nil
}

func ValidateGlobalPatchJSON(patchJSON string, secretScopeLookup SecretScopeLookup) error {
	trimmed := strings.TrimSpace(patchJSON)
	if trimmed == "" || trimmed == "{}" {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(trimmed)))
	dec.UseNumber()
	var patch map[string]any
	if err := dec.Decode(&patch); err != nil {
		return wrapError(ErrorCodeInvalidArgument, "decode global patch_json", err)
	}
	return ValidateGlobalPatchMap(patch, secretScopeLookup)
}
