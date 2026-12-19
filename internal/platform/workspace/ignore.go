package workspace

import (
	"path"
	"strings"
)

const (
	IgnoreMaxBytes      = 64 << 10
	IgnoreMaxRules      = 1024
	IgnoreMaxTotalRules = 4096
)

type ignoreRule struct {
	scopeDir     string
	pattern      string
	segments     []string
	negated      bool
	dirOnly      bool
	anchored     bool
	childrenOnly bool
}

type IgnoreStack struct {
	rules []ignoreRule
}

func NewIgnoreStack() *IgnoreStack {
	return &IgnoreStack{}
}

func (s *IgnoreStack) RuleCount() int {
	if s == nil {
		return 0
	}
	return len(s.rules)
}

func (s *IgnoreStack) Push(scopeDir string, data []byte) *IgnoreStack {
	if s == nil {
		s = NewIgnoreStack()
	}
	remaining := IgnoreMaxTotalRules - len(s.rules)
	if remaining <= 0 {
		return s
	}
	parsed := parseIgnoreRules(scopeDir, data)
	if len(parsed) == 0 {
		return s
	}
	if len(parsed) > remaining {
		parsed = parsed[:remaining]
	}
	next := make([]ignoreRule, 0, len(s.rules)+len(parsed))
	next = append(next, s.rules...)
	next = append(next, parsed...)
	return &IgnoreStack{rules: next}
}

func (s *IgnoreStack) IsIgnored(relPath string, isDir bool) bool {
	if s == nil || len(s.rules) == 0 {
		return false
	}
	clean := NormalizeIgnorePath(relPath)
	if clean == "" || clean == "." {
		return false
	}
	if idx := strings.IndexByte(clean, '/'); idx > 0 {
		parts := strings.Split(clean, "/")
		prefix := parts[0]
		for i := range len(parts) - 1 {
			if i > 0 {
				prefix += "/" + parts[i]
			}
			if s.matchPath(prefix, true) {
				return true
			}
		}
	}
	return s.matchPath(clean, isDir)
}

func (s *IgnoreStack) matchPath(clean string, isDir bool) bool {
	ignored := false
	for i := range s.rules {
		r := &s.rules[i]
		if r.dirOnly && !isDir {
			continue
		}
		target, ok := relativeToIgnoreScope(clean, r.scopeDir)
		if !ok {
			continue
		}
		if r.matches(target) {
			ignored = !r.negated
		}
	}
	return ignored
}

func NormalizeIgnorePath(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimPrefix(p, "/")
	p = strings.TrimSuffix(p, "/")
	return p
}

func relativeToIgnoreScope(cleanPath, scopeDir string) (string, bool) {
	if scopeDir == "" || scopeDir == "." {
		return cleanPath, true
	}
	prefix := scopeDir + "/"
	if !strings.HasPrefix(cleanPath, prefix) {
		return "", false
	}
	return strings.TrimPrefix(cleanPath, prefix), true
}

func parseIgnoreRules(scopeDir string, data []byte) []ignoreRule {
	if len(data) == 0 {
		return nil
	}
	scope := NormalizeIgnorePath(scopeDir)
	lines := strings.Split(string(data), "\n")
	rules := make([]ignoreRule, 0, min(len(lines), IgnoreMaxRules))
	for _, rawLine := range lines {
		if len(rules) >= IgnoreMaxRules {
			break
		}
		line := strings.TrimSuffix(rawLine, "\r")
		line = trimUnescapedTrailingSpaces(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		negated := false
		if strings.HasPrefix(line, "!") {
			negated = true
			line = line[1:]
		} else if strings.HasPrefix(line, `\#`) || strings.HasPrefix(line, `\!`) {
			line = line[1:]
		}
		line = strings.ReplaceAll(line, `\ `, " ")
		if line == "" {
			continue
		}
		dirOnly := false
		if strings.HasSuffix(line, "/") {
			dirOnly = true
			line = strings.TrimSuffix(line, "/")
		}
		if line == "" {
			continue
		}
		anchored := false
		if strings.HasPrefix(line, "/") {
			anchored = true
			line = strings.TrimPrefix(line, "/")
		} else if strings.Contains(line, "/") {
			anchored = true
		}
		if line == "" {
			continue
		}
		segs, ok := compileIgnoreGlobSegments(line)
		if !ok {
			continue
		}
		childrenOnly := false
		if len(segs) >= 2 && segs[len(segs)-1] == "**" {
			childrenOnly = true
			segs = segs[:len(segs)-1]
		}
		rules = append(rules, ignoreRule{
			scopeDir:     scope,
			pattern:      line,
			segments:     segs,
			negated:      negated,
			dirOnly:      dirOnly,
			anchored:     anchored,
			childrenOnly: childrenOnly,
		})
	}
	return rules
}

func trimUnescapedTrailingSpaces(line string) string {
	end := len(line)
	for end > 0 && line[end-1] == ' ' {
		if end >= 2 && line[end-2] == '\\' {
			break
		}
		end--
	}
	return line[:end]
}

func (r *ignoreRule) matches(target string) bool {
	if target == "" {
		return false
	}
	if !r.anchored {
		base := path.Base(target)
		ok, err := path.Match(r.pattern, base)
		return err == nil && ok
	}
	targetSegs := strings.Split(target, "/")
	if r.childrenOnly {
		for split := 1; split < len(targetSegs); split++ {
			if MatchIgnoreGlobSegments(r.segments, targetSegs[:split]) {
				return true
			}
		}
		return false
	}
	return MatchIgnoreGlobSegments(r.segments, targetSegs)
}

func compileIgnoreGlobSegments(pattern string) ([]string, bool) {
	rawSegs := strings.Split(strings.TrimPrefix(pattern, "./"), "/")
	patSegs := make([]string, 0, len(rawSegs))
	for _, seg := range rawSegs {
		if seg == "**" {
			if len(patSegs) > 0 && patSegs[len(patSegs)-1] == "**" {
				continue
			}
			patSegs = append(patSegs, seg)
			continue
		}
		if _, err := path.Match(seg, "a"); err != nil {
			return nil, false
		}
		patSegs = append(patSegs, seg)
	}
	return patSegs, true
}

func MatchIgnoreGlobSegments(pat, tgt []string) bool {
	n, m := len(pat), len(tgt)
	prev := make([]bool, m+1)
	curr := make([]bool, m+1)
	prev[0] = true
	for i := 1; i <= n; i++ {
		clear(curr)
		if pat[i-1] == "**" {
			curr[0] = prev[0]
			for j := 1; j <= m; j++ {
				curr[j] = prev[j] || curr[j-1]
			}
		} else {
			for j := 1; j <= m; j++ {
				if prev[j-1] {
					ok, err := path.Match(pat[i-1], tgt[j-1])
					if err == nil && ok {
						curr[j] = true
					}
				}
			}
		}
		prev, curr = curr, prev
	}
	return prev[m]
}
