package selfimprove

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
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
	"personas",
}

func ValidateConfigPatch(ctx context.Context, patchJSON []byte, validator ConfigValidatorPort) ([]string, error) {
	if len(bytes.TrimSpace(patchJSON)) == 0 {
		return nil, errf(ErrorCodeInvalidArgument, "config patch JSON must not be empty")
	}

	dec := json.NewDecoder(bytes.NewReader(patchJSON))
	dec.UseNumber()

	tok, err := dec.Token()
	if err != nil {
		return nil, wrapErr(ErrorCodeInvalidArgument, "parse config patch JSON", err)
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return nil, errf(ErrorCodeInvalidArgument, "config patch JSON must be a non-empty object")
	}

	paths, err := collectJSONObjectPaths(dec, "")
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errf(ErrorCodeInvalidArgument, "config patch JSON must contain a single JSON object")
	}
	if len(paths) == 0 {
		return nil, errf(ErrorCodeInvalidArgument, "config patch JSON contains no leaf keys")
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
		if err := validator.ValidateMergePatch(ctx, patchJSON); err != nil {
			return nil, wrapErr(ErrorCodeProofFailed, "config patch validation failed", err)
		}
	}
	return paths, nil
}

func collectJSONObjectPaths(dec *json.Decoder, prefix string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	empty := true
	for dec.More() {
		empty = false
		keyTok, err := dec.Token()
		if err != nil {
			return nil, wrapErr(ErrorCodeInvalidArgument, "parse config patch JSON key", err)
		}
		rawKey, ok := keyTok.(string)
		if !ok {
			return nil, errf(ErrorCodeInvalidArgument, "config patch keys must be strings")
		}
		key := strings.ToLower(strings.TrimSpace(rawKey))
		if key == "" {
			return nil, errf(ErrorCodeInvalidArgument, "config patch key must not be empty")
		}
		if seen[key] {
			return nil, errf(ErrorCodeInvalidArgument, "duplicate key %q in config patch JSON", key)
		}
		seen[key] = true
		if strings.ContainsRune(key, '.') {
			return nil, errf(ErrorCodeProtectedCore, "dotted key %q is not allowed in config patches", key)
		}
		next := key
		if prefix != "" {
			next = prefix + "." + key
		}
		sub, err := collectJSONValuePaths(dec, next)
		if err != nil {
			return nil, err
		}
		out = append(out, sub...)
	}
	endTok, err := dec.Token()
	if err != nil {
		return nil, wrapErr(ErrorCodeInvalidArgument, "parse config patch JSON object end", err)
	}
	if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
		return nil, errf(ErrorCodeInvalidArgument, "expected closing brace in config patch JSON")
	}
	if empty {
		if prefix == "" {
			return nil, nil
		}
		return []string{prefix}, nil
	}
	return out, nil
}

func collectJSONValuePaths(dec *json.Decoder, prefix string) ([]string, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, wrapErr(ErrorCodeInvalidArgument, "parse config patch JSON value", err)
	}
	if delim, ok := tok.(json.Delim); ok {
		switch delim {
		case '{':
			return collectJSONObjectPaths(dec, prefix)
		case '[':
			return collectJSONArrayPaths(dec, prefix)
		default:
			return nil, errf(ErrorCodeInvalidArgument, "unexpected JSON delimiter %q in config patch", string(delim))
		}
	}
	if prefix == "" {
		return nil, nil
	}
	return []string{prefix}, nil
}

func collectJSONArrayPaths(dec *json.Decoder, prefix string) ([]string, error) {
	seqPrefix := prefix + ".*"
	var out []string
	empty := true
	for dec.More() {
		empty = false
		sub, err := collectJSONValuePaths(dec, seqPrefix)
		if err != nil {
			return nil, err
		}
		out = append(out, sub...)
	}
	endTok, err := dec.Token()
	if err != nil {
		return nil, wrapErr(ErrorCodeInvalidArgument, "parse config patch JSON array end", err)
	}
	if endDelim, ok := endTok.(json.Delim); !ok || endDelim != ']' {
		return nil, errf(ErrorCodeInvalidArgument, "expected closing bracket in config patch JSON")
	}
	if empty {
		return []string{seqPrefix}, nil
	}
	return out, nil
}

func matchesAnyConfigPrefix(path string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if path == prefix || strings.HasPrefix(path, prefix+".") {
			return true
		}
	}
	return false
}
