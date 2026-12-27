package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	DetailNotRelative = "path must be relative to the workspace"
	DetailTraversal   = "path traversal is not allowed"
)

func ValidateRelative(path string) error {
	if path == "" || filepath.IsAbs(path) {
		return fault.New(ErrorCodeOutside, DetailNotRelative)
	}
	for _, part := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return fault.New(ErrorCodeOutside, DetailTraversal)
		}
	}
	if filepath.Clean(path) == ".." || strings.HasPrefix(filepath.Clean(path), ".."+string(filepath.Separator)) {
		return fault.New(ErrorCodeOutside, DetailTraversal)
	}
	return nil
}

func CanonicalizePath(rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) || !filepath.IsAbs(trimmed) {
		return "", fault.New(ErrorCodeInvalidArgument, "path must be an absolute path")
	}
	clean := filepath.Clean(trimmed)
	resolved, err := filepath.EvalSymlinks(clean)
	if err == nil {
		return filepath.Clean(resolved), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fault.Wrap(ErrorCodeInvalidArgument, "path could not be resolved", err)
	}
	cur := clean
	var missing []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", fault.Wrap(ErrorCodeInvalidArgument, "path ancestor could not be resolved", err)
		}
		missing = append(missing, filepath.Base(cur))
		cur = parent
		resolvedAnc, ancErr := filepath.EvalSymlinks(cur)
		if ancErr == nil {
			slices.Reverse(missing)
			parts := make([]string, 0, 1+len(missing))
			parts = append(parts, filepath.Clean(resolvedAnc))
			parts = append(parts, missing...)
			return filepath.Clean(filepath.Join(parts...)), nil
		}
		if !errors.Is(ancErr, os.ErrNotExist) {
			return "", fault.Wrap(ErrorCodeInvalidArgument, "path ancestor could not be resolved", ancErr)
		}
	}
}

func IsPathWithin(base, target string) bool {
	cleanBase := filepath.Clean(strings.TrimSpace(base))
	cleanTarget := filepath.Clean(strings.TrimSpace(target))
	if cleanBase == "" || cleanTarget == "" {
		return false
	}
	rel, err := filepath.Rel(cleanBase, cleanTarget)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	first, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
	return first != ".."
}

func PathsOverlap(a, b string) bool {
	cleanA := filepath.Clean(strings.TrimSpace(a))
	cleanB := filepath.Clean(strings.TrimSpace(b))
	if cleanA == "" || cleanB == "" {
		return false
	}
	return IsPathWithin(cleanA, cleanB) || IsPathWithin(cleanB, cleanA)
}
