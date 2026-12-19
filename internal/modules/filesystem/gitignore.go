package filesystem

import (
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	gitignoreMaxBytes      = workspace.IgnoreMaxBytes
	gitignoreMaxRules      = workspace.IgnoreMaxRules
	gitignoreMaxTotalRules = workspace.IgnoreMaxTotalRules
)

type gitignoreStack struct {
	inner *workspace.IgnoreStack
}

func newGitignoreStack() *gitignoreStack {
	return &gitignoreStack{inner: workspace.NewIgnoreStack()}
}

func (s *gitignoreStack) push(scopeDir string, data []byte) *gitignoreStack {
	var inner *workspace.IgnoreStack
	if s != nil {
		inner = s.inner
	}
	return &gitignoreStack{inner: inner.Push(scopeDir, data)}
}

func (s *gitignoreStack) isIgnored(relPath string, isDir bool) bool {
	if s == nil || s.inner == nil {
		return false
	}
	return s.inner.IsIgnored(relPath, isDir)
}

func normalizeSlashPath(p string) string {
	return workspace.NormalizeIgnorePath(p)
}

func matchGlobSegments(pat, tgt []string) bool {
	return workspace.MatchIgnoreGlobSegments(pat, tgt)
}
