package turnstore

import (
	"context"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	MaxSessionTitleRunes      = 80
	fallbackSessionTitleRunes = 52
)

func SanitizeSessionTitle(raw string) string {
	firstLine := raw
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			firstLine = trimmed
			break
		}
	}
	cleaned := strings.TrimSpace(firstLine)
	for {
		prev := cleaned
		cleaned = strings.TrimLeft(cleaned, "#*-•> \t")
		cleaned = strings.TrimSpace(cleaned)
		if len(cleaned) >= 2 {
			first := cleaned[0]
			last := cleaned[len(cleaned)-1]
			if (first == '"' && last == '"') || (first == '\'' && last == '\'') || (first == '`' && last == '`') {
				cleaned = strings.TrimSpace(cleaned[1 : len(cleaned)-1])
			}
		}
		if cleaned == prev {
			break
		}
	}
	cleaned = collapseTitleSpaces(cleaned)
	cleaned = strings.TrimRight(cleaned, ".!?;: ")
	if utf8.RuneCountInString(cleaned) > MaxSessionTitleRunes {
		cleaned = truncateTitleRunes(cleaned, MaxSessionTitleRunes, false)
	}
	return strings.TrimSpace(cleaned)
}

func FallbackSessionTitle(userText string) string {
	cleaned := SanitizeSessionTitle(userText)
	if cleaned == "" {
		return ""
	}
	if utf8.RuneCountInString(cleaned) <= fallbackSessionTitleRunes {
		return cleaned
	}
	return truncateTitleRunes(cleaned, fallbackSessionTitleRunes, true)
}

func collapseTitleSpaces(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := false
	for _, r := range s {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			continue
		}
		if unicode.IsSpace(r) {
			if !lastSpace && b.Len() > 0 {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		b.WriteRune(r)
		lastSpace = false
	}
	return strings.TrimSpace(b.String())
}

func truncateTitleRunes(s string, maxRunes int, ellipsis bool) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	limit := maxRunes
	if ellipsis && limit > 1 {
		limit--
	}
	cut := runes[:limit]
	if idx := strings.LastIndexByte(string(cut), ' '); idx > len(string(cut))/2 {
		trimmed := strings.TrimSpace(string(cut)[:idx])
		if ellipsis {
			return trimmed + "…"
		}
		return trimmed
	}
	trimmed := strings.TrimSpace(string(cut))
	if ellipsis {
		return trimmed + "…"
	}
	return trimmed
}

func (s *TurnStore) SetSessionTitle(ctx context.Context, sessionID, title string, manual bool) (updated bool, saved string, err error) {
	if s == nil || s.db == nil {
		return false, "", errNilArgument("db")
	}
	id := strings.TrimSpace(sessionID)
	if id == "" || turn.IsReservedSessionID(id) {
		return false, "", fault.New(ErrorCodeInvalidArgument, "invalid session id for title update")
	}
	sanitized := SanitizeSessionTitle(title)
	if sanitized == "" {
		return false, "", fault.New(ErrorCodeInvalidArgument, "session title must not be empty")
	}
	q := sqlite.Conn(ctx, s.db)
	var query string
	if manual {
		query = `UPDATE session SET title = ?, title_locked = 1 WHERE id = ?`
	} else {
		query = `UPDATE session SET title = ? WHERE id = ? AND title = '' AND title_locked = 0`
	}
	res, err := q.ExecContext(ctx, query, sanitized, id)
	if err != nil {
		return false, "", classify(fmt.Errorf("set session title %s: %w", id, err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, "", classify(fmt.Errorf("set session title rows %s: %w", id, err))
	}
	if n == 0 && manual {
		if _, gErr := NewSessionService(s.db).Get(ctx, id); gErr != nil {
			return false, "", gErr
		}
	}
	return n > 0, sanitized, nil
}
