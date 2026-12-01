package gittools

import (
	"regexp"

	"github.com/anggasct/aura/internal/platform/secret"
)

var urlUserinfoPattern = regexp.MustCompile(`(?i)\b(https?|ssh)://[^/\s@]+@`)

func redactURLUserinfo(text string) string {
	return urlUserinfoPattern.ReplaceAllString(text, "$1://[REDACTED]@")
}

func redactText(text string, vault *secret.Vault) string {
	scrubbed := redactURLUserinfo(text)
	return secret.RedactSensitive(scrubbed, vault)
}
