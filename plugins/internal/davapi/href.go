package davapi

import (
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"regexp"
	"strings"

	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const (
	maxHrefBytes = 2048
	maxETagBytes = 256
)

var uidPattern = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,128}$`)

func ParseBaseURL(raw string) (*url.URL, error) {
	if googleapi.HasControlChars(raw, false) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxHrefBytes {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if hasDotSegment(parsed.EscapedPath()) || hasDotSegment(parsed.Path) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if parsed.Path == "" {
		parsed.Path = "/"
	}
	return parsed, nil
}

func effectiveHostPort(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" {
		if strings.EqualFold(u.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	return host + ":" + port
}

func hasDotSegment(raw string) bool {
	lower := strings.ToLower(raw)
	if strings.Contains(lower, "%2e") || strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") || strings.Contains(raw, "\\") {
		return true
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

func ResolveHref(baseURL *url.URL, rawHref string) (*url.URL, error) {
	return ResolveRelativeHref(baseURL, baseURL, rawHref)
}

func ResolveRelativeHref(baseURL, requestURL *url.URL, rawHref string) (*url.URL, error) {
	if baseURL == nil || googleapi.HasControlChars(rawHref, false) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if requestURL == nil {
		requestURL = baseURL
	}
	trimmed := strings.TrimSpace(rawHref)
	if trimmed == "" || len(trimmed) > maxHrefBytes {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	ref, err := url.Parse(trimmed)
	if err != nil || ref.User != nil || ref.RawQuery != "" || ref.ForceQuery || ref.Fragment != "" {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if ref.Scheme != "" && !strings.EqualFold(ref.Scheme, "https") {
		return nil, googleapi.Fail(googleapi.CodeEgressDenied)
	}
	if hasDotSegment(ref.EscapedPath()) || hasDotSegment(ref.Path) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	resolved := requestURL.ResolveReference(ref)
	if !strings.EqualFold(resolved.Scheme, "https") || resolved.User != nil || resolved.RawQuery != "" || resolved.ForceQuery || resolved.Fragment != "" {
		return nil, googleapi.Fail(googleapi.CodeEgressDenied)
	}
	if effectiveHostPort(resolved) != effectiveHostPort(baseURL) {
		return nil, googleapi.Fail(googleapi.CodeEgressDenied)
	}
	if hasDotSegment(resolved.EscapedPath()) || hasDotSegment(resolved.Path) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if !pathWithinPrefix(baseURL.Path, resolved.Path) {
		return nil, googleapi.Fail(googleapi.CodeEgressDenied)
	}
	return resolved, nil
}

func pathWithinPrefix(basePath, targetPath string) bool {
	if basePath == "" || basePath == "/" {
		return strings.HasPrefix(targetPath, "/")
	}
	prefix := basePath
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return targetPath == strings.TrimSuffix(prefix, "/") || strings.HasPrefix(targetPath, prefix)
}

func ValidateUID(uid string) error {
	if !uidPattern.MatchString(uid) || uid == "." || uid == ".." || strings.Contains(uid, "..") {
		return googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	return nil
}

func NewUID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", googleapi.Fail(googleapi.CodeRequestFailed)
	}
	return "aura-" + hex.EncodeToString(raw[:]), nil
}

func NormalizeIfMatch(etag string) (string, error) {
	for i := range len(etag) {
		if etag[i] < 0x20 || etag[i] > 0x7E {
			return "", googleapi.Fail(googleapi.CodeInvalidArguments)
		}
	}
	trimmed := strings.TrimSpace(etag)
	if trimmed == "" || len(trimmed) > maxETagBytes {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if strings.HasPrefix(trimmed, "W/") || strings.HasPrefix(trimmed, "w/") {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if strings.HasPrefix(trimmed, `"`) && strings.HasSuffix(trimmed, `"`) && len(trimmed) >= 2 {
		inner := trimmed[1 : len(trimmed)-1]
		if strings.ContainsRune(inner, '"') {
			return "", googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		return trimmed, nil
	}
	if strings.ContainsRune(trimmed, '"') {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	return `"` + trimmed + `"`, nil
}

func EqualETag(a, b string) bool {
	na, errA := NormalizeIfMatch(a)
	nb, errB := NormalizeIfMatch(b)
	if errA != nil || errB != nil {
		return strings.TrimSpace(a) != "" && strings.TrimSpace(a) == strings.TrimSpace(b)
	}
	return na == nb
}

func ChildResourceURL(collection *url.URL, uid, ext string) (string, error) {
	if collection == nil {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if err := ValidateUID(uid); err != nil {
		return "", err
	}
	clone := *collection
	escapedBase := strings.TrimSuffix(collection.EscapedPath(), "/")
	if !strings.HasSuffix(clone.Path, "/") {
		clone.Path += "/"
	}
	child := uid + ext
	clone.Path += child
	clone.RawPath = escapedBase + "/" + url.PathEscape(child)
	return clone.String(), nil
}
