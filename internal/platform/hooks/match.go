package hooks

import (
	"path"
	"path/filepath"
	"slices"
	"strings"
)

func normalizeRelPath(raw string) string {
	return normalizeRelPathInWorkspace(raw, "")
}

func normalizeRelPathInWorkspace(raw, workspaceRoot string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n\x00") {
		return ""
	}
	if workspaceRoot != "" && filepath.IsAbs(trimmed) {
		canonicalWS := canonicalizePath(workspaceRoot)
		target := canonicalizePath(trimmed)
		if rel, err := filepath.Rel(canonicalWS, target); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			trimmed = filepath.ToSlash(rel)
		}
	}
	slash := strings.ReplaceAll(trimmed, "\\", "/")
	cleaned := path.Clean(slash)
	cleaned = strings.TrimPrefix(cleaned, "./")
	cleaned = strings.TrimPrefix(cleaned, "/")
	if cleaned == "." || cleaned == "" {
		return ""
	}
	return cleaned
}

func normalizeGlob(raw string) string {
	slash := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	slash = strings.TrimPrefix(slash, "./")
	slash = strings.TrimPrefix(slash, "/")
	return slash
}

func canonicalizePath(raw string) string {
	cleaned := filepath.Clean(raw)
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return resolved
	}
	cur := cleaned
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return cleaned
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			slices.Reverse(tail)
			return filepath.Join(append([]string{resolved}, tail...)...)
		}
	}
}

func ExtractArgumentPaths(args map[string]any) []string {
	return ExtractArgumentPathsInWorkspace(args, "")
}

func ExtractArgumentPathsInWorkspace(args map[string]any, workspaceRoot string) []string {
	if len(args) == 0 {
		return nil
	}
	seen := make(map[string]struct{})
	add := func(raw string) {
		if p := normalizeRelPathInWorkspace(raw, workspaceRoot); p != "" {
			seen[p] = struct{}{}
		}
	}
	for _, key := range []string{"path", "file_path", "target_path", "destination", "file"} {
		if v, ok := args[key].(string); ok {
			add(v)
		}
	}
	if v, ok := args["source"].(string); ok && !strings.ContainsAny(v, "\r\n\x00") {
		add(v)
	}
	if paths, ok := args["paths"].([]any); ok {
		for _, item := range paths {
			if v, ok := item.(string); ok {
				add(v)
			}
		}
	}
	if paths, ok := args["paths"].([]string); ok {
		for _, v := range paths {
			add(v)
		}
	}
	if edits, ok := args["edits"].([]any); ok {
		for _, item := range edits {
			if m, ok := item.(map[string]any); ok {
				if v, ok := m["path"].(string); ok {
					add(v)
				}
			}
		}
	}
	if edits, ok := args["edits"].([]map[string]any); ok {
		for _, m := range edits {
			if v, ok := m["path"].(string); ok {
				add(v)
			}
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func MatchGlob(pattern, target string) bool {
	p := normalizeGlob(pattern)
	t := normalizeRelPath(target)
	if p == "" || t == "" {
		return false
	}
	pSegs := strings.Split(p, "/")
	tSegs := strings.Split(t, "/")
	return matchSegments(pSegs, tSegs)
}

func matchSegments(pSegs, tSegs []string) bool {
	rows := len(pSegs) + 1
	cols := len(tSegs) + 1
	dp := make([]bool, rows*cols)
	dp[0] = true
	for i := 1; i <= len(pSegs); i++ {
		if pSegs[i-1] == "**" {
			dp[i*cols] = dp[(i-1)*cols]
		}
	}
	for i := 1; i <= len(pSegs); i++ {
		pat := pSegs[i-1]
		for j := 1; j <= len(tSegs); j++ {
			if pat == "**" {
				dp[i*cols+j] = dp[(i-1)*cols+j] || dp[i*cols+(j-1)]
				continue
			}
			if dp[(i-1)*cols+(j-1)] {
				if ok, err := path.Match(pat, tSegs[j-1]); err == nil && ok {
					dp[i*cols+j] = true
				}
			}
		}
	}
	return dp[len(pSegs)*cols+len(tSegs)]
}

func matchAnyGlob(globs, targets []string) bool {
	if len(globs) == 0 {
		return true
	}
	for _, target := range targets {
		for _, glob := range globs {
			if MatchGlob(glob, target) {
				return true
			}
		}
	}
	return false
}

func matchToolPatterns(patterns []string, toolName string) bool {
	if len(patterns) == 0 {
		return true
	}
	for _, pat := range patterns {
		if ok, err := path.Match(pat, toolName); err == nil && ok {
			return true
		}
	}
	return false
}

func matchAnyTool(patterns, toolNames []string) bool {
	if len(patterns) == 0 {
		return true
	}
	for _, name := range toolNames {
		if matchToolPatterns(patterns, name) {
			return true
		}
	}
	return false
}

func matchScopedPatterns(patterns []string, value string) bool {
	if len(patterns) == 0 {
		return true
	}
	for _, pat := range patterns {
		if pat == value {
			return true
		}
		if strings.HasSuffix(pat, ":*") {
			prefix := strings.TrimSuffix(pat, "*")
			base := strings.TrimSuffix(pat, ":*")
			if value == base || strings.HasPrefix(value, prefix) {
				return true
			}
		} else if strings.HasSuffix(pat, "*") {
			prefix := strings.TrimSuffix(pat, "*")
			if strings.HasPrefix(value, prefix) {
				return true
			}
		}
	}
	return false
}

func ruleMatchesTool(rule *Rule, toolName string, paths []string, agentID, origin string, isMutating bool) bool {
	if rule == nil {
		return false
	}
	if rule.Match.MutatingOnly && !isMutating {
		return false
	}
	if !matchScopedPatterns(rule.Match.Agents, agentID) {
		return false
	}
	if !matchScopedPatterns(rule.Match.Origins, origin) {
		return false
	}
	if !matchToolPatterns(rule.Match.Tools, toolName) {
		return false
	}
	if len(rule.Match.PathGlobs) > 0 && !matchAnyGlob(rule.Match.PathGlobs, paths) {
		return false
	}
	return true
}

func ruleMatchesStop(rule *Rule, input *StopInput) bool {
	if rule == nil || input == nil {
		return false
	}
	if rule.EffectiveOnlyIfMutated() && !input.Mutated {
		return false
	}
	if !matchScopedPatterns(rule.Match.Agents, input.AgentID) {
		return false
	}
	if !matchScopedPatterns(rule.Match.Origins, input.Origin) {
		return false
	}
	if len(rule.Match.Tools) > 0 && !matchAnyTool(rule.Match.Tools, input.MutatedTools) {
		return false
	}
	if len(rule.Match.PathGlobs) > 0 && !matchAnyGlob(rule.Match.PathGlobs, input.ChangedPaths) {
		return false
	}
	return true
}
