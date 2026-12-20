package nodeclient

import (
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/secret"
)

func isDeniedSecretPath(relPath string) bool {
	cleaned := strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/")
	cleaned = strings.TrimPrefix(cleaned, "./")
	cleaned = path.Clean(cleaned)
	if cleaned == "." || cleaned == "" {
		return false
	}
	lower := strings.ToLower(cleaned)
	if lower == ".git/config" || strings.HasSuffix(lower, "/.git/config") ||
		lower == ".git/hooks" || strings.HasPrefix(lower, ".git/hooks/") ||
		strings.Contains(lower, "/.git/hooks/") || strings.HasSuffix(lower, "/.git/hooks") {
		return true
	}
	parts := strings.Split(lower, "/")
	for i, seg := range parts {
		if seg == ".git" && i+1 < len(parts) && (parts[i+1] == "config" || parts[i+1] == "hooks") {
			return true
		}
		if isDeniedSecretBasename(seg) {
			return true
		}
	}
	return false
}

func isDeniedWritePath(relPath string) bool {
	if isDeniedSecretPath(relPath) {
		return true
	}
	cleaned := strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/")
	cleaned = strings.TrimPrefix(cleaned, "./")
	cleaned = path.Clean(cleaned)
	lower := strings.ToLower(cleaned)
	return lower == ".git" || strings.HasPrefix(lower, ".git/") || strings.Contains(lower, "/.git/")
}

func sanitizedHostEnv() []string {
	keys := []string{"PATH", "HOME", "LANG", "LC_ALL", "TMPDIR"}
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if v, ok := os.LookupEnv(k); ok && v != "" {
			out = append(out, k+"="+v)
		}
	}
	return out
}

func validateGitRefArg(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", newErr(ErrorCodeInvalidArgument, "git argument must not be empty")
	}
	if strings.HasPrefix(trimmed, "-") {
		return "", newErr(ErrorCodePermissionDenied, "git argument must not start with '-'")
	}
	for _, r := range trimmed {
		if r == 0 || r < 0x20 || r == 0x7f || r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			return "", newErr(ErrorCodePermissionDenied, "git argument contains disallowed characters")
		}
	}
	return trimmed, nil
}

func isDeniedSecretBasename(base string) bool {
	lower := strings.ToLower(strings.TrimSpace(base))
	if lower == "" {
		return false
	}
	switch {
	case lower == ".env" || strings.HasPrefix(lower, ".env.") || strings.HasPrefix(lower, ".env"):
		return true
	case strings.HasSuffix(lower, ".key") || strings.HasSuffix(lower, ".pem"):
		return true
	case strings.HasPrefix(lower, "id_rsa") || strings.HasPrefix(lower, "id_ed25519"):
		return true
	case strings.HasPrefix(lower, "aura.db"):
		return true
	}
	return false
}

func cleanWorkspaceRelPath(raw string, allowRoot bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.ContainsRune(trimmed, 0) {
		return "", newErr(ErrorCodePermissionDenied, "path contains null byte")
	}
	if trimmed == "" || trimmed == "." {
		if allowRoot {
			return ".", nil
		}
		return "", newErr(ErrorCodeInvalidArgument, "path is required")
	}
	normalized := strings.ReplaceAll(trimmed, "\\", "/")
	if strings.HasPrefix(normalized, "/") || filepath.IsAbs(trimmed) {
		return "", newErr(ErrorCodePermissionDenied, "absolute paths are not allowed outside workspace root")
	}
	if len(normalized) >= 2 && normalized[1] == ':' {
		return "", newErr(ErrorCodePermissionDenied, "drive-qualified paths are not allowed")
	}
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return "", newErr(ErrorCodePermissionDenied, "path traversal outside workspace root is denied")
		}
	}
	cleaned := path.Clean(normalized)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", newErr(ErrorCodePermissionDenied, "path traversal outside workspace root is denied")
	}
	if cleaned == "." && !allowRoot {
		return "", newErr(ErrorCodeInvalidArgument, "path must reference a file inside workspace")
	}
	if isDeniedSecretPath(cleaned) {
		return "", errorf(ErrorCodePermissionDenied, "access to secret path %q is denied", cleaned)
	}
	return cleaned, nil
}

func openWorkspaceRoot(ws *WorkspaceConfig) (*os.Root, error) {
	if ws == nil || strings.TrimSpace(ws.Path) == "" {
		return nil, newErr(ErrorCodePermissionDenied, "workspace root path is not configured")
	}
	root, err := os.OpenRoot(filepath.Clean(ws.Path))
	if err != nil {
		return nil, wrapErr(ErrorCodePermissionDenied, "open workspace root", err)
	}
	return root, nil
}

func verifyResolvedWorkspacePath(ws *WorkspaceConfig, root *os.Root, rel string, forWrite bool) error {
	if forWrite && isDeniedWritePath(rel) {
		return errorf(ErrorCodePermissionDenied, "write access to %q is denied", rel)
	}
	if ws == nil || root == nil || rel == "." {
		return nil
	}
	parts := strings.Split(rel, "/")
	cur := ""
	for i, seg := range parts {
		if i == 0 {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		info, err := root.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) && forWrite {
				continue
			}
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errorf(ErrorCodePermissionDenied, "symlink component %q is denied inside workspace", cur)
		}
	}
	canonicalWS, err := filepath.EvalSymlinks(filepath.Clean(ws.Path))
	if err != nil {
		canonicalWS = filepath.Clean(ws.Path)
	}
	joined := filepath.Join(canonicalWS, filepath.FromSlash(rel))
	if resolved, evalErr := filepath.EvalSymlinks(joined); evalErr == nil {
		relResolved, relErr := filepath.Rel(canonicalWS, resolved)
		if relErr != nil || relResolved == ".." || strings.HasPrefix(relResolved, ".."+string(filepath.Separator)) {
			return newErr(ErrorCodePermissionDenied, "resolved path escapes workspace root")
		}
		relSlash := filepath.ToSlash(relResolved)
		if isDeniedSecretPath(relSlash) || (forWrite && isDeniedWritePath(relSlash)) {
			return errorf(ErrorCodePermissionDenied, "resolved target %q is denied", relSlash)
		}
	}
	return nil
}

func screenOutput(raw string) string {
	return secret.RedactSensitive(raw, nil)
}

func boundAndScreenOutput(raw string) (text string, truncated bool) {
	screened := screenOutput(raw)
	if len(screened) <= MaxTotalOutputBytes {
		return screened, false
	}
	cut := MaxTotalOutputBytes
	for cut > 0 && !utf8.ValidString(screened[:cut]) {
		cut--
	}
	return screened[:cut], true
}

func emitChunkedStream(emit func(ExecStreamFrame), cmdID, intentID, channel, text string, seq *int) {
	if emit == nil || text == "" {
		return
	}
	screened := screenOutput(text)
	for screened != "" {
		n := len(screened)
		if n > MaxStreamChunkBytes {
			n = MaxStreamChunkBytes
			for n > 0 && !utf8.ValidString(screened[:n]) {
				n--
			}
			if n == 0 {
				n = len(screened)
			}
		}
		*seq++
		emit(ExecStreamFrame{
			CommandID: cmdID,
			IntentID:  intentID,
			Seq:       *seq,
			Channel:   channel,
			Chunk:     screened[:n],
		})
		screened = screened[n:]
	}
}
