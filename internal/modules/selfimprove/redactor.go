package selfimprove

import (
	"net/netip"
	"regexp"
	"strings"

	"github.com/anggasct/aura/internal/platform/secret"
)

var (
	localUnixPathPattern    = regexp.MustCompile(`(?m)(?:^|[\s"'(\[=:])(/(?:home|Users|var|etc|root)/[^\s"'()\[\],;<>]+)`)
	localWindowsPathPattern = regexp.MustCompile(`(?i)[A-Z]:\\Users\\[^\s"'()\[\],;<>]+`)
	privateHostPattern      = regexp.MustCompile(`(?i)\b[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*\.(?:ts\.net|local|internal)\b`)
	ipv4Pattern             = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	ipv6Pattern             = regexp.MustCompile(`(?i)(^|[\s"'(\[=])(fe80:[0-9a-f:]+|f[cd][0-9a-f]{2}:[0-9a-f:]+|::1)\b`)
	emailPattern            = regexp.MustCompile(`(?i)\b[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}\b`)
	contextualIDPattern     = regexp.MustCompile(`(?i)\b((?:chat|channel|guild|user|account|principal|discord|telegram|message|thread|server)(?:_?id)?[_:\-/\s=]+)(\d{7,})\b`)
	standaloneSnowflake     = regexp.MustCompile(`\b\d{15,22}\b`)
)

func SanitizeUpstreamDraft(text string, secrets SecretPort) (string, error) {
	cleaned := text
	if secrets != nil {
		cleaned = secrets.RedactSensitive(cleaned)
	} else {
		cleaned = secret.RedactSensitive(cleaned, nil)
	}
	cleaned = localUnixPathPattern.ReplaceAllStringFunc(cleaned, func(match string) string {
		idx := strings.IndexByte(match, '/')
		if idx < 0 {
			return "<LOCAL_PATH>"
		}
		return match[:idx] + "<LOCAL_PATH>"
	})
	cleaned = localWindowsPathPattern.ReplaceAllString(cleaned, "<LOCAL_PATH>")
	cleaned = privateHostPattern.ReplaceAllString(cleaned, "<REDACTED_HOST>")
	cleaned = ipv4Pattern.ReplaceAllStringFunc(cleaned, func(candidate string) string {
		addr, err := netip.ParseAddr(candidate)
		if err != nil {
			return candidate
		}
		if isPrivateOrTailscaleAddr(addr) {
			return "<REDACTED_HOST>"
		}
		return candidate
	})
	cleaned = ipv6Pattern.ReplaceAllString(cleaned, "${1}<REDACTED_HOST>")
	cleaned = emailPattern.ReplaceAllString(cleaned, "<REDACTED_EMAIL>")
	cleaned = contextualIDPattern.ReplaceAllString(cleaned, "${1}<REDACTED_ID>")
	cleaned = standaloneSnowflake.ReplaceAllString(cleaned, "<REDACTED_ID>")

	if secrets != nil {
		if secrets.MatchSensitive(cleaned) {
			return "", errf(ErrorCodeRedactionFailed, "upstream draft still matches a sensitive pattern after redaction")
		}
	} else if _, matched := secret.MatchSensitive(cleaned, nil); matched {
		return "", errf(ErrorCodeRedactionFailed, "upstream draft still matches a sensitive pattern after redaction")
	}
	return cleaned, nil
}

func isPrivateOrTailscaleAddr(addr netip.Addr) bool {
	if addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
		return true
	}
	cgnat := netip.MustParsePrefix("100.64.0.0/10")
	return cgnat.Contains(addr)
}
