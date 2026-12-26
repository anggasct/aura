package config

import (
	"fmt"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
)

type SecretScopeLookup func(name string) (scope string, found bool)

func ValidateMeshScopePartition(
	meshScope string,
	patch map[string]any,
	diff []FieldDiff,
	secretScopeLookup SecretScopeLookup,
) []ValidationFieldError {
	if meshScope != MeshScopeGlobal {
		return nil
	}

	var errs []ValidationFieldError
	seen := map[string]bool{}
	addErr := func(path, msg string) {
		key := path + "|" + msg
		if seen[key] {
			return
		}
		seen[key] = true
		errs = append(errs, ValidationFieldError{
			Path:    path,
			Message: msg,
			Code:    string(configcontrol.ErrorCodeMeshScopeViolation),
		})
	}

	touchedPaths := collectPatchLeafPaths(patch, "")
	for _, dotPath := range touchedPaths {
		if dotPath == "channels.app.relay.allowed_public_relay" {
			continue
		}
		if FieldMetaForPath(dotPath).MeshScope == MeshScopeNodeLocal {
			addErr(dotPath, "node_local field is forbidden inside a global mesh_scope revision")
		}
	}
	for _, d := range diff {
		if FieldMetaForPath(d.Path).MeshScope == MeshScopeNodeLocal {
			addErr(d.Path, "node_local field is forbidden inside a global mesh_scope revision")
		}
	}

	walkPatchValues(patch, "", func(dotPath, val string) {
		trimmed := strings.TrimSpace(val)
		if strings.HasPrefix(trimmed, "env://") || strings.HasPrefix(trimmed, "file://") {
			addErr(dotPath, "host-local secret reference (env:// or file://) is forbidden inside a global mesh_scope revision")
			return
		}
		if strings.HasPrefix(trimmed, "vault://") && secretScopeLookup != nil {
			if parsed, err := secret.ParseRef(trimmed); err == nil {
				if vaultName, ok := parsed.VaultName(); ok {
					if sc, found := secretScopeLookup(vaultName); found && sc == MeshScopeNodeLocal {
						addErr(dotPath, fmt.Sprintf("vault secret %q has node_local scope and cannot be referenced in a global revision", vaultName))
					}
				}
			}
		}
	})

	slices.SortFunc(errs, func(a, b ValidationFieldError) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return strings.Compare(a.Message, b.Message)
	})
	return errs
}

func ValidateGlobalPatchJSON(patchJSON string, secretScopeLookup SecretScopeLookup) error {
	trimmed := strings.TrimSpace(patchJSON)
	if trimmed == "" || trimmed == "{}" {
		return nil
	}
	patchMap, err := unmarshalJSONMapPreserveInts([]byte(trimmed))
	if err != nil {
		return fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "decode global patch_json", err)
	}
	if err := configcontrol.ValidateGlobalPatchMap(patchMap, configcontrol.SecretScopeLookup(secretScopeLookup)); err != nil {
		return err
	}
	errs := ValidateMeshScopePartition(MeshScopeGlobal, patchMap, nil, secretScopeLookup)
	if len(errs) > 0 {
		msgs := make([]string, 0, len(errs))
		for _, e := range errs {
			msgs = append(msgs, e.Path+": "+e.Message)
		}
		return fault.New(configcontrol.ErrorCodeMeshScopeViolation, strings.Join(msgs, "; "))
	}
	return nil
}

func PatchContainsNodeLocalRefs(patch map[string]any, secretScopeLookup SecretScopeLookup) bool {
	found := false
	walkPatchValues(patch, "", func(_, val string) {
		if found {
			return
		}
		trimmed := strings.TrimSpace(val)
		if strings.HasPrefix(trimmed, "env://") || strings.HasPrefix(trimmed, "file://") {
			found = true
			return
		}
		if strings.HasPrefix(trimmed, "vault://") && secretScopeLookup != nil {
			if parsed, err := secret.ParseRef(trimmed); err == nil {
				if vaultName, ok := parsed.VaultName(); ok {
					if sc, exists := secretScopeLookup(vaultName); exists && sc == MeshScopeNodeLocal {
						found = true
					}
				}
			}
		}
	})
	return found
}

func walkPatchValues(v any, prefix string, fn func(dotPath, strVal string)) {
	switch node := v.(type) {
	case map[string]any:
		for k, child := range node {
			next := k
			if prefix != "" {
				next = prefix + "." + k
			}
			walkPatchValues(child, next, fn)
		}
	case []any:
		for _, item := range node {
			walkPatchValues(item, prefix, fn)
		}
	case string:
		if prefix != "" {
			fn(prefix, node)
		}
	}
}
