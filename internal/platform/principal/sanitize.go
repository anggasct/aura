package principal

import (
	"cmp"
	"strings"
	"unicode"
)

const (
	MaxDisplayNameRunes        = 64
	MaxUsernameRunes           = 64
	MaxPairingFirstMessageRune = 1200
	MaxPairingPreviewRunes     = 300
)

func SanitizeDisplayName(raw string) string {
	return sanitizeSingleLine(raw, MaxDisplayNameRunes)
}

func SanitizeUsername(raw string) string {
	return sanitizeSingleLine(strings.TrimPrefix(strings.TrimSpace(raw), "@"), MaxUsernameRunes)
}

func SanitizeFirstMessage(raw string) string {
	return sanitizeSingleLine(raw, MaxPairingFirstMessageRune)
}

func TruncatePreview(raw string, limit int) string {
	cleaned := sanitizeSingleLine(raw, limit)
	return cleaned
}

func FormatTelegramDisplayName(firstName, lastName string) string {
	first := SanitizeDisplayName(firstName)
	last := SanitizeDisplayName(lastName)
	switch {
	case first != "" && last != "":
		return SanitizeDisplayName(first + " " + last)
	case first != "":
		return first
	default:
		return last
	}
}

func FormatDiscordDisplayName(globalName, nick, username string) string {
	return SanitizeDisplayName(cmp.Or(
		SanitizeDisplayName(globalName),
		SanitizeDisplayName(nick),
		SanitizeDisplayName(username),
	))
}

func sanitizeSingleLine(raw string, maxRunes int) string {
	if raw == "" || maxRunes <= 0 {
		return ""
	}
	valid := strings.ToValidUTF8(raw, "")
	var b strings.Builder
	b.Grow(min(len(valid), maxRunes*4))
	runes := 0
	pendingSpace := false
	for _, r := range valid {
		if isDisallowedTextRune(r) {
			if r == '\n' || r == '\r' || r == '\t' || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
				pendingSpace = runes > 0
			}
			continue
		}
		if unicode.IsSpace(r) {
			pendingSpace = runes > 0
			continue
		}
		if pendingSpace {
			if runes >= maxRunes {
				break
			}
			b.WriteByte(' ')
			runes++
			pendingSpace = false
		}
		if runes >= maxRunes {
			break
		}
		b.WriteRune(r)
		runes++
	}
	return strings.TrimSpace(b.String())
}

func isDisallowedTextRune(r rune) bool {
	if unicode.IsControl(r) {
		return true
	}
	if unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Cs, r) || unicode.Is(unicode.Co, r) {
		return true
	}
	if unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
		return true
	}
	return false
}
