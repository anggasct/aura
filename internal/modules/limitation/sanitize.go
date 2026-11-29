package limitation

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	MaxSummaryBytes    = 240
	MaxDetailBytes     = 1024
	MaxExcerptBytes    = 512
	MaxTriageNoteBytes = 512
	MaxSubjectKeyBytes = 128
	MaxGroupBytes      = 64
	MaxTaintBytes      = 120
)

var (
	groupPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	topicPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
)

func Fingerprint(category, capabilityGroup, signalKind, subjectKey string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(category))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(capabilityGroup))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(signalKind))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(subjectKey))
	return hex.EncodeToString(h.Sum(nil))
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

func containsForbiddenRune(text string, allowNewline bool) bool {
	for _, r := range text {
		if isBidiRune(r) {
			return true
		}
		if unicode.IsControl(r) {
			if allowNewline && (r == '\n' || r == '\t') {
				continue
			}
			return true
		}
	}
	return false
}

func stripUnsafeRunes(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		if isBidiRune(r) {
			continue
		}
		if unicode.IsControl(r) {
			if r == '\n' || r == '\r' || r == '\t' {
				b.WriteByte(' ')
			}
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func truncateUTF8(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return strings.TrimSpace(text[:cut])
}

func ValidateExplicitText(field, text string, maxBytes int, required, allowNewline bool, vault *secret.Vault) (string, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		if required {
			return "", errorf(ErrorCodeInvalidArgument, "%s is required", field)
		}
		return "", nil
	}
	if !utf8.ValidString(trimmed) || containsForbiddenRune(trimmed, allowNewline) {
		return "", errorf(ErrorCodeInvalidArgument, "%s contains invalid control or bidirectional characters", field)
	}
	var screen secret.Screen
	if vault != nil {
		screen = vault
	}
	if _, matched := secret.MatchSensitive(trimmed, screen); matched {
		return "", errorf(ErrorCodeSecretDetected, "%s contains sensitive credential material", field)
	}
	neutralized := turn.NeutralizeUntrustedMarkers(trimmed)
	if len(neutralized) > maxBytes {
		return "", errorf(ErrorCodeInvalidArgument, "%s exceeds %d bytes", field, maxBytes)
	}
	return neutralized, nil
}

func SanitizeObservedText(text string, maxBytes int, vault *secret.Vault) string {
	cleaned := stripUnsafeRunes(text)
	if cleaned == "" {
		return ""
	}
	redacted := secret.RedactSensitive(cleaned, vault)
	var screen secret.Screen
	if vault != nil {
		screen = vault
	}
	if _, matched := secret.MatchSensitive(redacted, screen); matched {
		return ""
	}
	neutralized := turn.NeutralizeUntrustedMarkers(redacted)
	return truncateUTF8(neutralized, maxBytes)
}

func sanitizeMetaString(text string, maxBytes int) string {
	cleaned := stripUnsafeRunes(text)
	return truncateUTF8(turn.NeutralizeUntrustedMarkers(cleaned), maxBytes)
}

func RankScore(status, severity string, occurrenceCount, distinctSessions int64, tainted bool, lastSeen, now time.Time) float64 {
	if tainted {
		return 0
	}
	var statusBoost float64
	switch status {
	case StatusWanted:
		statusBoost = 2.0
	case StatusOpen:
		statusBoost = 1.0
	default:
		return 0
	}
	var severityWeight float64
	switch severity {
	case SeverityCritical:
		severityWeight = 4.0
	case SeverityHigh:
		severityWeight = 2.5
	case SeverityMedium:
		severityWeight = 1.5
	default:
		severityWeight = 1.0
	}
	sessions := float64(max(distinctSessions, 0))
	occ := float64(max(occurrenceCount, 1))
	effectiveCount := sessions + math.Log1p(occ)
	ageDays := now.Sub(lastSeen).Hours() / 24.0
	if ageDays < 0 {
		ageDays = 0
	}
	decay := math.Pow(0.5, ageDays/30.0)
	score := statusBoost * severityWeight * (1.0 + math.Log1p(effectiveCount)) * decay
	return math.Round(score*10000) / 10000
}
