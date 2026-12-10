package selfimprove

import (
	"context"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

var allowlistedConfigPrefixes = []string{
	"context",
	"memory",
	"profile",
	"limitations",
	"proactive.check_interval",
	"proactive.brief_topics",
	"resilience",
	"knowledge.context_mode",
}

var hardDeniedConfigPrefixes = []string{
	"security",
	"capabilities",
	"tools",
	"access",
	"owner",
	"channels",
	"discord",
	"telegram",
	"email",
	"http",
	"app",
	"terminal",
	"webhook",
	"models",
	"model_routes",
	"storage",
	"server",
	"telemetry",
	"plugins",
	"mcp",
	"self_improvement",
	"usage",
	"bindings",
	"agents",
}

func ValidateConfigPatch(ctx context.Context, patchYAML []byte, validator ConfigValidatorPort) ([]string, error) {
	if strings.TrimSpace(string(patchYAML)) == "" {
		return nil, errf(ErrorCodeInvalidArgument, "config patch YAML must not be empty")
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(patchYAML, &doc); err != nil {
		return nil, wrapErr(ErrorCodeInvalidArgument, "parse config patch YAML", err)
	}
	root := &doc
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	if root == nil || root.Kind != yaml.MappingNode || len(root.Content) == 0 {
		return nil, errf(ErrorCodeInvalidArgument, "config patch YAML must be a non-empty mapping")
	}

	paths, err := collectYAMLPaths(root, "")
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, errf(ErrorCodeInvalidArgument, "config patch YAML contains no leaf keys")
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)

	for _, p := range paths {
		if matchesAnyConfigPrefix(p, hardDeniedConfigPrefixes) {
			return nil, errf(ErrorCodeProtectedCore, "config patch touches protected-core path %q", p)
		}
		if !matchesAnyConfigPrefix(p, allowlistedConfigPrefixes) {
			return nil, errf(ErrorCodeProtectedCore, "config patch touches non-allowlisted path %q", p)
		}
	}
	if validator != nil {
		if err := validator.ValidatePatchedYAML(ctx, patchYAML); err != nil {
			return nil, wrapErr(ErrorCodeProofFailed, "config patch validation failed", err)
		}
	}
	return paths, nil
}

func collectYAMLPaths(node *yaml.Node, prefix string) ([]string, error) {
	if node == nil {
		return nil, nil
	}
	switch node.Kind {
	case yaml.AliasNode:
		return nil, errf(ErrorCodeInvalidArgument, "YAML aliases are not allowed in config patches")
	case yaml.MappingNode:
		if len(node.Content) == 0 {
			if prefix == "" {
				return nil, nil
			}
			return []string{prefix}, nil
		}
		var out []string
		for i := 0; i+1 < len(node.Content); i += 2 {
			keyNode := node.Content[i]
			valNode := node.Content[i+1]
			if keyNode.Kind != yaml.ScalarNode {
				return nil, errf(ErrorCodeInvalidArgument, "config patch keys must be scalars")
			}
			key := strings.ToLower(strings.TrimSpace(keyNode.Value))
			if key == "" {
				return nil, errf(ErrorCodeInvalidArgument, "config patch key must not be empty")
			}
			if strings.ContainsRune(key, '.') {
				return nil, errf(ErrorCodeProtectedCore, "dotted key %q is not allowed in config patches", key)
			}
			next := key
			if prefix != "" {
				next = prefix + "." + key
			}
			sub, err := collectYAMLPaths(valNode, next)
			if err != nil {
				return nil, err
			}
			out = append(out, sub...)
		}
		return out, nil
	case yaml.SequenceNode:
		seqPrefix := prefix + ".*"
		if len(node.Content) == 0 {
			return []string{seqPrefix}, nil
		}
		var out []string
		for _, item := range node.Content {
			sub, err := collectYAMLPaths(item, seqPrefix)
			if err != nil {
				return nil, err
			}
			out = append(out, sub...)
		}
		return out, nil
	default:
		if prefix == "" {
			return nil, nil
		}
		return []string{prefix}, nil
	}
}

func matchesAnyConfigPrefix(path string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if path == prefix || strings.HasPrefix(path, prefix+".") {
			return true
		}
	}
	return false
}
