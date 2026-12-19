package configcontrol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/secret"
)

type SecretScopeLookup func(name string) (scope string, found bool)

func IsNodeLocalPath(dotPath string) bool {
	p := strings.TrimPrefix(strings.TrimSpace(dotPath), ".")
	if p == "" {
		return false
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
	switch {
	case strings.HasPrefix(p, "skills.roots"),
		strings.HasPrefix(p, "tools.workspace"),
		strings.HasPrefix(p, "tools.exec"),
		strings.HasPrefix(p, "workflows.definitions_dir"),
		strings.HasPrefix(p, "channels.http"),
		strings.HasPrefix(p, "channels.app.enabled"),
		strings.HasPrefix(p, "channels.app.listen_address"),
		strings.HasPrefix(p, "channels.app.public_base_url"),
		strings.HasPrefix(p, "channels.app.tls_cert_file"),
		strings.HasPrefix(p, "channels.app.tls_key_file"),
		strings.HasPrefix(p, "channels.app.max_devices"),
		strings.HasPrefix(p, "channels.app.device_idle_expiry"),
		strings.HasPrefix(p, "smarthome.base_url"),
		strings.HasPrefix(p, "smarthome.allow_private_endpoint"),
		strings.HasPrefix(p, "smarthome.tls_ca_file"):
		return true
	}

	section := p
	if head, _, found := strings.Cut(p, "."); found {
		section = head
	}
	switch section {
	case "logging", "terminal", "capabilities", "hooks", "delegation",
		"interpreter", "browser", "lsp", "code_mode",
		"server", "webhook", "health", "telemetry", "sync",
		"runtime", "replay", "storage":
		return true
	default:
		return false
	}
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
