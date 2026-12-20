package diagnostics

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

const fingerprintPrefix = "aura-client-error-v1"

var (
	uuidPattern        = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	hexPointerPattern  = regexp.MustCompile(`(?i)\b0x[0-9a-f]+\b`)
	longHexPattern     = regexp.MustCompile(`(?i)\b[0-9a-f]{16,}\b`)
	queryStringPattern = regexp.MustCompile(`\?[^\s)"']+`)
	lineColPattern     = regexp.MustCompile(`:\d+(?::\d+)?`)
	lineWordPattern    = regexp.MustCompile(`(?i)\bline\s+\d+\b`)
	numericIDPattern   = regexp.MustCompile(`\b\d{2,}\b`)
	multiSpacePattern  = regexp.MustCompile(`\s+`)
)

func ComputeFingerprint(platform, kind, component, errorCode, title, stackTrace string) string {
	normComponent := normalizeFingerprintPart(component)
	normCode := strings.ToLower(strings.TrimSpace(errorCode))
	topFrame := extractTopStackFrame(stackTrace)
	if topFrame == "" {
		topFrame = title
	}
	normFrame := normalizeFingerprintPart(topFrame)

	h := sha256.New()
	_, _ = h.Write([]byte(fingerprintPrefix))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.ToLower(strings.TrimSpace(platform))))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.ToLower(strings.TrimSpace(kind))))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(normComponent))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(normCode))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(normFrame))
	return hex.EncodeToString(h.Sum(nil))
}

func extractTopStackFrame(stackTrace string) string {
	for line := range strings.SplitSeq(stackTrace, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func normalizeFingerprintPart(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	s = queryStringPattern.ReplaceAllString(s, "")
	s = uuidPattern.ReplaceAllString(s, "<uuid>")
	s = hexPointerPattern.ReplaceAllString(s, "<hex>")
	s = longHexPattern.ReplaceAllString(s, "<hex>")
	s = lineColPattern.ReplaceAllString(s, "")
	s = lineWordPattern.ReplaceAllString(s, "line <n>")
	s = numericIDPattern.ReplaceAllString(s, "<n>")
	s = multiSpacePattern.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}
