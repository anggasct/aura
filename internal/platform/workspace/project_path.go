package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	SandboxPostureLinuxLandlock = "linux_landlock"
	SandboxPostureHostOSCore    = "host_os_core"
)

type ValidatedStationRoot struct {
	CanonicalPath    string `json:"canonical_path"`
	SuggestedAlias   string `json:"suggested_alias"`
	SuggestedName    string `json:"suggested_name"`
	SuggestedSlug    string `json:"suggested_slug"`
	IsGitRepo        bool   `json:"is_git_repo"`
	RootDigestSHA256 string `json:"root_digest_sha256"`
	SandboxPosture   string `json:"sandbox_posture"`
}

func SandboxPostureForHost() string {
	if runtime.GOOS == "linux" {
		return SandboxPostureLinuxLandlock
	}
	return SandboxPostureHostOSCore
}

func ContainsPath(outer, inner string) bool {
	relative, err := filepath.Rel(resolvedPath(outer), resolvedPath(inner))
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func resolvedPath(target string) string {
	absolute, err := filepath.Abs(target)
	if err != nil {
		return filepath.Clean(target)
	}
	existing, rest := absolute, ""
	for {
		resolved, err := filepath.EvalSymlinks(existing)
		if err == nil {
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(existing)
		if parent == existing || !os.IsNotExist(err) {
			return absolute
		}
		rest = filepath.Join(filepath.Base(existing), rest)
		existing = parent
	}
}

func ComputeStationRootDigest(canonicalPath string, info os.FileInfo) string {
	h := sha256.New()
	_, _ = h.Write([]byte("aura-station-root-v1\x00"))
	_, _ = h.Write([]byte(canonicalPath))
	if identity := stationRootIdentity(info); identity != "" {
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(identity))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func ValidateStationFolderPath(rawPath, storageDataRoot string, existingStationRoots []string) (ValidatedStationRoot, error) {
	if strings.ContainsRune(rawPath, 0) {
		return ValidatedStationRoot{}, fault.New(ErrorCodeProjectPathInvalid, "folder path must not contain NUL bytes")
	}
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return ValidatedStationRoot{}, fault.New(ErrorCodeProjectPathInvalid, "folder path must not be empty")
	}
	if len(trimmed) > MaxProjectRootPathLen {
		return ValidatedStationRoot{}, fault.New(ErrorCodeProjectPathInvalid, "folder path exceeds maximum length")
	}
	if hasDotDotSegment(trimmed) {
		return ValidatedStationRoot{}, fault.New(ErrorCodeProjectPathInvalid, "folder path must not contain traversal segments")
	}
	if isDeniedWindowsSystemPath(trimmed) {
		return ValidatedStationRoot{}, fault.New(ErrorCodeProjectPathDenied, "system directories cannot be attached as project folders")
	}
	if !filepath.IsAbs(trimmed) {
		return ValidatedStationRoot{}, fault.New(ErrorCodeProjectPathInvalid, "folder path must be an absolute path")
	}

	clean := filepath.Clean(trimmed)
	if err := checkDeniedStationPath(clean); err != nil {
		return ValidatedStationRoot{}, err
	}

	linfo, err := os.Lstat(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return ValidatedStationRoot{}, fault.New(ErrorCodeProjectRootUnavailable, "folder directory does not exist")
		}
		return ValidatedStationRoot{}, fault.New(ErrorCodeProjectRootUnavailable, "folder directory is not accessible")
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return ValidatedStationRoot{}, fault.New(ErrorCodeProjectPathSymlinkDenied, "symbolic link folder roots are not allowed")
	}
	if !linfo.IsDir() {
		return ValidatedStationRoot{}, fault.New(ErrorCodeProjectPathInvalid, "folder path must refer to a directory")
	}

	canonical, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return ValidatedStationRoot{}, fault.New(ErrorCodeProjectRootUnavailable, "folder directory could not be resolved")
	}
	canonical = filepath.Clean(canonical)
	if len(canonical) > MaxProjectRootPathLen {
		return ValidatedStationRoot{}, fault.New(ErrorCodeProjectPathInvalid, "canonical folder path exceeds maximum length")
	}
	cinfo, err := os.Stat(canonical)
	if err != nil {
		return ValidatedStationRoot{}, fault.New(ErrorCodeProjectRootUnavailable, "folder directory is not accessible")
	}
	if !cinfo.IsDir() {
		return ValidatedStationRoot{}, fault.New(ErrorCodeProjectPathInvalid, "folder path must refer to a directory")
	}

	if err := checkDeniedStationPath(canonical); err != nil {
		return ValidatedStationRoot{}, err
	}

	if dataRoot := strings.TrimSpace(storageDataRoot); dataRoot != "" {
		if ContainsPath(canonical, dataRoot) || ContainsPath(dataRoot, canonical) {
			return ValidatedStationRoot{}, fault.New(ErrorCodeProjectPathNested, "folder path must not overlap with storage.path")
		}
	}

	for _, existing := range existingStationRoots {
		existingTrimmed := strings.TrimSpace(existing)
		if existingTrimmed == "" {
			continue
		}
		if ContainsPath(canonical, existingTrimmed) || ContainsPath(existingTrimmed, canonical) {
			return ValidatedStationRoot{}, fault.New(ErrorCodeProjectFolderOverlapping, "folder path overlaps with an existing folder in this project")
		}
	}

	_, gitErr := os.Stat(filepath.Join(canonical, ".git"))
	base := strings.TrimSpace(filepath.Base(canonical))
	if base == "" || base == "." || base == string(filepath.Separator) {
		base = "project"
	}
	suggestedSlug := SlugifyProjectIdentifier(base, "project")
	suggestedAlias := SlugifyProjectIdentifier(base, "folder")

	return ValidatedStationRoot{
		CanonicalPath:    canonical,
		SuggestedAlias:   suggestedAlias,
		SuggestedName:    base,
		SuggestedSlug:    suggestedSlug,
		IsGitRepo:        gitErr == nil,
		RootDigestSHA256: ComputeStationRootDigest(canonical, cinfo),
		SandboxPosture:   SandboxPostureForHost(),
	}, nil
}

func hasDotDotSegment(raw string) bool {
	for _, seg := range strings.FieldsFunc(raw, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return true
		}
	}
	return false
}

func checkDeniedStationPath(candidate string) error {
	if isDeniedWindowsSystemPath(candidate) {
		return fault.New(ErrorCodeProjectPathDenied, "system directories cannot be attached as project folders")
	}
	posix := normalizePosixPath(candidate)
	if isDeniedPosixSystemPath(posix) {
		return fault.New(ErrorCodeProjectPathDenied, "system directories cannot be attached as project folders")
	}
	if isExactHomeDir(candidate) {
		return fault.New(ErrorCodeProjectPathDenied, "home directory root cannot be attached as a project folder")
	}
	if containsSecretDirectory(posix) {
		return fault.New(ErrorCodeProjectPathDenied, "secret and credential directories cannot be attached as project folders")
	}
	return nil
}

func normalizePosixPath(p string) string {
	slashed := strings.ReplaceAll(p, "\\", "/")
	return path.Clean(slashed)
}

var exactDeniedPosixRoots = map[string]struct{}{
	"/":            {},
	"/var":         {},
	"/private":     {},
	"/private/var": {},
}

var treeDeniedPosixRoots = []string{
	"/etc",
	"/proc",
	"/sys",
	"/dev",
	"/boot",
	"/root",
	"/bin",
	"/sbin",
	"/usr",
	"/lib",
	"/lib32",
	"/lib64",
	"/libx32",
	"/run",
	"/var/run",
	"/system",
	"/library",
	"/private/etc",
}

func isDeniedPosixSystemPath(posix string) bool {
	lower := strings.ToLower(posix)
	if _, ok := exactDeniedPosixRoots[lower]; ok {
		return true
	}
	for _, root := range treeDeniedPosixRoots {
		if lower == root || strings.HasPrefix(lower, root+"/") {
			return true
		}
	}
	return false
}

func isDeniedWindowsSystemPath(raw string) bool {
	if len(raw) < 2 || raw[1] != ':' {
		return false
	}
	drive := raw[0]
	if (drive < 'A' || drive > 'Z') && (drive < 'a' || drive > 'z') {
		return false
	}
	rest := strings.ReplaceAll(raw[2:], "\\", "/")
	cleaned := path.Clean("/" + rest)
	lower := strings.ToLower(cleaned)
	if lower == "/" {
		return true
	}
	for _, prefix := range []string{"/windows", "/program files", "/program files (x86)"} {
		if lower == prefix || strings.HasPrefix(lower, prefix+"/") {
			return true
		}
	}
	return false
}

func isExactHomeDir(candidate string) bool {
	cleanedCandidate := filepath.Clean(candidate)
	homes := make([]string, 0, 2)
	if h, err := os.UserHomeDir(); err == nil && strings.TrimSpace(h) != "" {
		homes = append(homes, h)
	}
	if h := strings.TrimSpace(os.Getenv("HOME")); h != "" {
		homes = append(homes, h)
	}
	for _, home := range homes {
		cleanHome := filepath.Clean(home)
		if strings.EqualFold(cleanedCandidate, cleanHome) {
			return true
		}
		if resolvedHome, err := filepath.EvalSymlinks(cleanHome); err == nil {
			if strings.EqualFold(cleanedCandidate, filepath.Clean(resolvedHome)) {
				return true
			}
		}
	}
	return false
}

var deniedSecretSegments = map[string]struct{}{
	".ssh":            {},
	".gnupg":          {},
	".aws":            {},
	".kube":           {},
	".docker":         {},
	".azure":          {},
	".aura":           {},
	".password-store": {},
	"keychains":       {},
}

func containsSecretDirectory(posix string) bool {
	segments := strings.Split(posix, "/")
	for i, seg := range segments {
		if seg == "" {
			continue
		}
		lower := strings.ToLower(seg)
		if _, denied := deniedSecretSegments[lower]; denied {
			return true
		}
		if lower == ".config" && i+1 < len(segments) {
			next := strings.ToLower(segments[i+1])
			if next == "gcloud" || next == "aura" {
				return true
			}
		}
	}
	return false
}

func SlugifyProjectIdentifier(raw, fallback string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
			continue
		}
		if r == '_' || r == '-' || unicode.IsSpace(r) || r == '.' {
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	slug := strings.Trim(b.String(), "-_")
	if len(slug) > MaxProjectSlugLen {
		slug = strings.TrimRight(slug[:MaxProjectSlugLen], "-_")
	}
	if slug == "" {
		return fallback
	}
	if !isValidProjectIdentifier(slug) {
		return fallback
	}
	return slug
}

func isValidProjectIdentifier(value string) bool {
	if value == "" || len(value) > MaxProjectSlugLen {
		return false
	}
	first := value[0]
	if (first < 'a' || first > 'z') && (first < '0' || first > '9') {
		return false
	}
	for i := range len(value) {
		c := value[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isDigit && c != '-' && c != '_' {
			return false
		}
	}
	return true
}
