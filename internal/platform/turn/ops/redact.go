package turnops

import (
	"net/netip"
	"regexp"
	"strings"

	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	redactedSecret = "[REDACTED]"
	redactedPath   = "[REDACTED_PATH]"
	redactedIP     = "[REDACTED_IP]"
)

var (
	pemPrivateKeyBlockPattern = regexp.MustCompile(`(?s)-{5}BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-{5}.*?-{5}END (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-{5}`)
	secretRefPattern          = regexp.MustCompile(`\b(?:env://[A-Za-z_][A-Za-z0-9_]*|file:///[^\s"'<>|)\]}]+)`)
	unixAbsPathPattern        = regexp.MustCompile(`/(?:home|Users|var|etc|tmp|opt|root|srv|private/var)/[^\s"'<>|,;)\]}]+`)
	windowsAbsPathPattern     = regexp.MustCompile(`\b[A-Za-z]:\\[^\s"'<>|,;)\]}]+`)
	ipv4LiteralPattern        = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	ipv6LiteralPattern        = regexp.MustCompile(`(?i)(?:^|[\s"'(\[:=])((?:[0-9a-f]{0,4}:){2,7}[0-9a-f]{0,4})(?:$|[\s"')\],;])`)
	privateIPv4Prefixes       = mustParsePrefixes("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8", "169.254.0.0/16")
	privateIPv6Prefixes       = mustParsePrefixes("::1/128", "fc00::/7", "fe80::/10")
	whitespaceCollapseExpr    = regexp.MustCompile(`[\r\n\t]+`)
)

func mustParsePrefixes(raw ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(raw))
	for _, s := range raw {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

func isPrivateOrLocalAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if addr.Is4() {
		for _, p := range privateIPv4Prefixes {
			if p.Contains(addr) {
				return true
			}
		}
		return false
	}
	for _, p := range privateIPv6Prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func RedactText(text string, vault *secret.Vault) string {
	if text == "" {
		return ""
	}
	out := pemPrivateKeyBlockPattern.ReplaceAllString(text, redactedSecret)
	out = secret.RedactSensitive(out, vault)
	out = secretRefPattern.ReplaceAllString(out, redactedSecret)
	out = unixAbsPathPattern.ReplaceAllString(out, redactedPath)
	out = windowsAbsPathPattern.ReplaceAllString(out, redactedPath)
	out = ipv4LiteralPattern.ReplaceAllStringFunc(out, func(match string) string {
		addr, err := netip.ParseAddr(match)
		if err != nil {
			return match
		}
		if isPrivateOrLocalAddr(addr) {
			return redactedIP
		}
		return match
	})
	out = ipv6LiteralPattern.ReplaceAllStringFunc(out, func(match string) string {
		sub := ipv6LiteralPattern.FindStringSubmatchIndex(match)
		if len(sub) < 4 {
			return match
		}
		candidate := match[sub[2]:sub[3]]
		addr, err := netip.ParseAddr(candidate)
		if err != nil || !isPrivateOrLocalAddr(addr) {
			return match
		}
		return match[:sub[2]] + redactedIP + match[sub[3]:]
	})
	return out
}

func RedactSummary(text string, vault *secret.Vault, maxRunes int) string {
	redacted := RedactText(text, vault)
	collapsed := strings.TrimSpace(whitespaceCollapseExpr.ReplaceAllString(redacted, " "))
	if maxRunes <= 0 {
		return collapsed
	}
	runes := []rune(collapsed)
	if len(runes) <= maxRunes {
		return collapsed
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}
