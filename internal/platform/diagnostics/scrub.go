package diagnostics

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	MaxTitleBytes           = 240
	MaxComponentBytes       = 128
	MaxErrorCodeBytes       = 64
	MaxRouteBytes           = 160
	MaxMessageBytes         = 1024
	MaxStackBytes           = 8192
	MaxVersionBytes         = 64
	MaxOperationIDBytes     = 128
	MaxRequestIDBytes       = 64
	MaxBreadcrumbsCount     = 20
	MaxBreadcrumbsJSONBytes = 4096
	MaxBreadcrumbTSBytes    = 48
	MaxBreadcrumbCatBytes   = 48
	MaxBreadcrumbMsgBytes   = 256

	redactedToken     = "[REDACTED]"
	redactedSensitive = "[REDACTED_SENSITIVE]"
)

var (
	authHeaderPattern   = regexp.MustCompile(`(?i)\b(authorization|cookie|set-cookie|x-api-key|x-goog-api-key|x-aura-csrf)\s*([:=])\s*(?:(?:bearer|bot|basic|token)\s+\S+|\S+)`)
	bearerBotPattern    = regexp.MustCompile(`(?i)\b(bearer|bot)\s+[A-Za-z0-9._~+/=-]{8,}`)
	jwtPattern          = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	genericSKPattern    = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}\b`)
	urlSecretQueryPat   = regexp.MustCompile(`(?i)([?&](?:token|access_token|api_key|key|secret|password|auth|sig|signature)=)[^&\s"'<>]+`)
	urlUserInfoPattern  = regexp.MustCompile(`(https?://)[^/\s@"':]+:[^/\s@"]+(@)`)
	emailPattern        = regexp.MustCompile(`\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b`)
	linuxHomePattern    = regexp.MustCompile(`(/home/)[^/\s"'<>:)\]]+(/)`)
	macHomePattern      = regexp.MustCompile(`(/Users/)[^/\s"'<>:)\]]+(/)`)
	winHomeBackPattern  = regexp.MustCompile(`(?i)([A-Z]:\\Users\\)[^\\\s"'<>:)\]]+(\\)`)
	winHomeFwdPattern   = regexp.MustCompile(`(?i)([A-Z]:/Users/)[^/\s"'<>:)\]]+(/)`)
	xmlUntrustedPattern = regexp.MustCompile(`(?i)<\s*/?\s*untrusted[^>]*>`)
)

type Breadcrumb struct {
	TS       string `json:"ts,omitempty"`
	Category string `json:"category,omitempty"`
	Message  string `json:"message"`
}

type Scrubber struct {
	vault *secret.Vault
}

func NewScrubber(vault *secret.Vault) *Scrubber {
	return &Scrubber{vault: vault}
}

func (s *Scrubber) ScrubText(text string, maxBytes int, preserveNewlines bool) string {
	var vault *secret.Vault
	if s != nil {
		vault = s.vault
	}
	cleaned := stripUnsafeRunes(strings.ToValidUTF8(text, ""), preserveNewlines)
	if cleaned == "" {
		return ""
	}

	scrubbed := secret.RedactSensitive(cleaned, vault)
	scrubbed = authHeaderPattern.ReplaceAllString(scrubbed, "$1$2 "+redactedToken)
	scrubbed = bearerBotPattern.ReplaceAllString(scrubbed, "$1 "+redactedToken)
	scrubbed = jwtPattern.ReplaceAllString(scrubbed, redactedToken)
	scrubbed = genericSKPattern.ReplaceAllString(scrubbed, redactedToken)
	scrubbed = urlSecretQueryPat.ReplaceAllString(scrubbed, "${1}"+redactedToken)
	scrubbed = urlUserInfoPattern.ReplaceAllString(scrubbed, "${1}"+redactedToken+"${2}")
	scrubbed = emailPattern.ReplaceAllString(scrubbed, "[email]")
	scrubbed = linuxHomePattern.ReplaceAllString(scrubbed, "${1}[user]${2}")
	scrubbed = macHomePattern.ReplaceAllString(scrubbed, "${1}[user]${2}")
	scrubbed = winHomeBackPattern.ReplaceAllString(scrubbed, "${1}[user]${2}")
	scrubbed = winHomeFwdPattern.ReplaceAllString(scrubbed, "${1}[user]${2}")
	scrubbed = xmlUntrustedPattern.ReplaceAllString(scrubbed, "(untrusted)")
	scrubbed = turn.NeutralizeUntrustedMarkers(scrubbed)

	var screen secret.Screen
	if vault != nil {
		screen = vault
	}
	if _, matched := secret.MatchSensitive(scrubbed, screen); matched {
		scrubbed = redactedSensitive
	}

	if maxBytes > 0 {
		scrubbed = truncateUTF8(scrubbed, maxBytes)
	}
	return scrubbed
}

func (s *Scrubber) ScrubRoute(route string) string {
	trimmed := strings.TrimSpace(route)
	if trimmed == "" {
		return ""
	}
	if idx := strings.IndexAny(trimmed, "?#"); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	return s.ScrubText(trimmed, MaxRouteBytes, false)
}

func (s *Scrubber) ScrubBreadcrumbs(in []Breadcrumb) ([]Breadcrumb, string, error) {
	if len(in) == 0 {
		return []Breadcrumb{}, "[]", nil
	}
	if len(in) > MaxBreadcrumbsCount {
		in = in[len(in)-MaxBreadcrumbsCount:]
	}
	out := make([]Breadcrumb, 0, len(in))
	for i := range in {
		msg := s.ScrubText(in[i].Message, MaxBreadcrumbMsgBytes, false)
		cat := s.ScrubText(in[i].Category, MaxBreadcrumbCatBytes, false)
		ts := s.ScrubText(in[i].TS, MaxBreadcrumbTSBytes, false)
		if msg == "" && cat == "" {
			continue
		}
		out = append(out, Breadcrumb{
			TS:       ts,
			Category: cat,
			Message:  msg,
		})
	}
	for len(out) > 0 {
		encoded, err := json.Marshal(out)
		if err != nil {
			return nil, "", wrapError(ErrorCodeInvalidArgument, "marshal breadcrumbs", err)
		}
		if len(encoded) <= MaxBreadcrumbsJSONBytes {
			return out, string(encoded), nil
		}
		out = out[1:]
	}
	return []Breadcrumb{}, "[]", nil
}

func isBidiRune(r rune) bool {
	switch {
	case r == 0x061C, r == 0x200E, r == 0x200F:
		return true
	case r >= 0x202A && r <= 0x202E:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	default:
		return false
	}
}

func stripUnsafeRunes(text string, preserveNewlines bool) string {
	var b strings.Builder
	b.Grow(len(text))
	lastCR := false
	for _, r := range text {
		if isBidiRune(r) {
			lastCR = false
			continue
		}
		if unicode.IsControl(r) {
			switch r {
			case '\r':
				if preserveNewlines {
					b.WriteByte('\n')
				} else {
					b.WriteByte(' ')
				}
				lastCR = true
			case '\n':
				if lastCR {
					lastCR = false
					continue
				}
				if preserveNewlines {
					b.WriteByte('\n')
				} else {
					b.WriteByte(' ')
				}
			case '\t':
				b.WriteByte(' ')
				lastCR = false
			default:
				lastCR = false
			}
			continue
		}
		lastCR = false
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func truncateUTF8(text string, maxBytes int) string {
	if maxBytes <= 0 || len(text) <= maxBytes {
		return text
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return strings.TrimSpace(text[:cut])
}
