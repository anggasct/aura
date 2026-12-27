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

	maxCanonicalizeSymlinkHops = 40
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
	return canonicalizePathHops(filepath.Clean(trimmed), 0)
}

func canonicalizePathHops(clean string, hops int) (string, error) {
	if hops > maxCanonicalizeSymlinkHops {
		return "", fault.New(ErrorCodeInvalidArgument, "path exceeded symlink resolution limit")
	}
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
		info, lstatErr := os.Lstat(cur)
		if lstatErr == nil && info.Mode()&os.ModeSymlink != 0 {
			target, linkErr := os.Readlink(cur)
			if linkErr != nil {
				return "", fault.Wrap(ErrorCodeInvalidArgument, "symlink target could not be read", linkErr)
			}
			if !filepath.IsAbs(target) {
				parentDir, pErr := filepath.EvalSymlinks(filepath.Dir(cur))
				if pErr != nil {
					return "", fault.Wrap(ErrorCodeInvalidArgument, "symlink parent could not be resolved", pErr)
				}
				target = filepath.Join(filepath.Clean(parentDir), target)
			}
			slices.Reverse(missing)
			parts := make([]string, 0, 1+len(missing))
			parts = append(parts, filepath.Clean(target))
			parts = append(parts, missing...)
			return canonicalizePathHops(filepath.Clean(filepath.Join(parts...)), hops+1)
		}
		if lstatErr == nil {
			resolvedAnc, ancErr := filepath.EvalSymlinks(cur)
			if ancErr != nil {
				return "", fault.Wrap(ErrorCodeInvalidArgument, "path ancestor could not be resolved", ancErr)
			}
			slices.Reverse(missing)
			parts := make([]string, 0, 1+len(missing))
			parts = append(parts, filepath.Clean(resolvedAnc))
			parts = append(parts, missing...)
			return filepath.Clean(filepath.Join(parts...)), nil
		}
		if !errors.Is(lstatErr, os.ErrNotExist) {
			return "", fault.Wrap(ErrorCodeInvalidArgument, "path ancestor could not be resolved", lstatErr)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", fault.Wrap(ErrorCodeInvalidArgument, "path ancestor could not be resolved", err)
		}
		missing = append(missing, filepath.Base(cur))
		cur = parent
	}
}

func IsPathWithin(base, target string) bool {
	trimmedBase := strings.TrimSpace(base)
	trimmedTarget := strings.TrimSpace(target)
	if trimmedBase == "" || trimmedTarget == "" {
		return false
	}
	cleanBase := filepath.Clean(trimmedBase)
	cleanTarget := filepath.Clean(trimmedTarget)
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
	trimmedA := strings.TrimSpace(a)
	trimmedB := strings.TrimSpace(b)
	if trimmedA == "" || trimmedB == "" {
		return false
	}
	cleanA := filepath.Clean(trimmedA)
	cleanB := filepath.Clean(trimmedB)
	return IsPathWithin(cleanA, cleanB) || IsPathWithin(cleanB, cleanA)
}
