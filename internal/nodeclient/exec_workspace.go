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
	if lower == ".git/config" || strings.HasSuffix(lower, "/.git/config") {
		return true
	}
	parts := strings.Split(lower, "/")
	for i, seg := range parts {
		if seg == ".git" && i+1 < len(parts) && parts[i+1] == "config" {
			return true
		}
		if isDeniedSecretBasename(seg) {
			return true
		}
	}
	return false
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
