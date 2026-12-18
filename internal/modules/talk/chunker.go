package talk

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/speech"
)

var (
	rawURLPattern       = regexp.MustCompile(`https?://\S+`)
	markdownLinkPattern = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^)]+)\)`)
	markdownBulletPat   = regexp.MustCompile(`(?m)^\s*([-*+]\s+|\d+\.\s+|>\s+)`)
	markdownStrikePat   = regexp.MustCompile(`~~([^~]+)~~`)
)

type SentenceChunker struct {
	maxRunes    int
	inCodeFence bool
	backtickRun int
	buf         strings.Builder
}

func NewSentenceChunker(maxRunes int) *SentenceChunker {
	if maxRunes <= 0 {
		maxRunes = DefaultChunkRunes
	}
	return &SentenceChunker{maxRunes: maxRunes}
}

func (c *SentenceChunker) Reset() {
	if c == nil {
		return
	}
	c.inCodeFence = false
	c.backtickRun = 0
	c.buf.Reset()
}

func (c *SentenceChunker) Push(delta string) []string {
	if c == nil || delta == "" {
		return nil
	}
	var out []string
	for _, r := range delta {
		if r == '`' {
			c.backtickRun++
			if c.backtickRun == 3 {
				c.backtickRun = 0
				if !c.inCodeFence {
					out = append(out, c.flushBuffer()...)
					c.inCodeFence = true
				} else {
					c.inCodeFence = false
				}
			}
			continue
		}
		if c.backtickRun > 0 {
			if !c.inCodeFence {
				for range c.backtickRun {
					c.buf.WriteByte('`')
				}
			}
			c.backtickRun = 0
		}
		if c.inCodeFence {
			continue
		}
		c.buf.WriteRune(r)
		if r == '\n' {
			out = append(out, c.flushBuffer()...)
			continue
		}
		out = append(out, c.drainReady(false)...)
	}
	return out
}

func (c *SentenceChunker) Flush() []string {
	if c == nil {
		return nil
	}
	if c.backtickRun > 0 && !c.inCodeFence {
		for range c.backtickRun {
			c.buf.WriteByte('`')
		}
	}
	c.backtickRun = 0
	return c.flushBuffer()
}

func (c *SentenceChunker) flushBuffer() []string {
	if c.buf.Len() == 0 {
		return nil
	}
	raw := c.buf.String()
	c.buf.Reset()
	var out []string
	for _, piece := range splitLongText(raw, c.maxRunes) {
		if cleaned := NormalizeSpokenText(piece); cleaned != "" {
			out = append(out, cleaned)
		}
	}
	return out
}

func (c *SentenceChunker) drainReady(force bool) []string {
	var out []string
	for {
		text := c.buf.String()
		if text == "" {
			break
		}
		cut := findSentenceCut(text)
		if cut > 0 {
			head := text[:cut]
			tail := strings.TrimLeftFunc(text[cut:], unicode.IsSpace)
			c.buf.Reset()
			c.buf.WriteString(tail)
			for _, piece := range splitLongText(head, c.maxRunes) {
				if cleaned := NormalizeSpokenText(piece); cleaned != "" {
					out = append(out, cleaned)
				}
			}
			continue
		}
		if utf8.RuneCountInString(text) >= c.maxRunes {
			clauseCut := findClauseCut(text, c.maxRunes)
			if clauseCut > 0 && clauseCut < len(text) {
				head := text[:clauseCut]
				tail := strings.TrimLeftFunc(text[clauseCut:], unicode.IsSpace)
				c.buf.Reset()
				c.buf.WriteString(tail)
				if cleaned := NormalizeSpokenText(head); cleaned != "" {
					out = append(out, cleaned)
				}
				continue
			}
		}
		if force {
			out = append(out, c.flushBuffer()...)
		}
		break
	}
	return out
}

func findSentenceCut(s string) int {
	runes := []rune(s)
	n := len(runes)
	byteOffset := 0
	for i := range n {
		r := runes[i]
		rLen := utf8.RuneLen(r)
		nextOffset := byteOffset + rLen
		if r == '.' || r == '!' || r == '?' {
			if r == '.' && i > 0 && unicode.IsDigit(runes[i-1]) && i+1 < n && unicode.IsDigit(runes[i+1]) {
				byteOffset = nextOffset
				continue
			}
			j := i + 1
			cutByte := nextOffset
			for j < n && (runes[j] == '"' || runes[j] == '\'' || runes[j] == ')' || runes[j] == ']' || runes[j] == '.' || runes[j] == '!' || runes[j] == '?') {
				cutByte += utf8.RuneLen(runes[j])
				j++
			}
			if j < n && unicode.IsSpace(runes[j]) {
				return cutByte
			}
		}
		byteOffset = nextOffset
	}
	return 0
}

func findClauseCut(s string, maxRunes int) int {
	if utf8.RuneCountInString(s) <= maxRunes {
		return len(s)
	}
	minClausePos := maxRunes / 3
	lastClause := 0
	lastSpace := 0
	runeIdx := 0
	byteOffset := 0
	for i, r := range s {
		rLen := utf8.RuneLen(r)
		if runeIdx > maxRunes {
			break
		}
		if runeIdx >= minClausePos && (r == ',' || r == ';' || r == ':') {
			nextIdx := i + rLen
			if nextIdx < len(s) && unicode.IsSpace(rune(s[nextIdx])) {
				lastClause = nextIdx
			}
		}
		if unicode.IsSpace(r) && runeIdx > 0 {
			lastSpace = i
		}
		byteOffset = i + rLen
		runeIdx++
	}
	if lastClause > 0 {
		return lastClause
	}
	if lastSpace > 0 {
		return lastSpace
	}
	return byteOffset
}

func splitLongText(text string, maxRunes int) []string {
	remaining := strings.TrimSpace(text)
	if remaining == "" {
		return nil
	}
	var pieces []string
	for utf8.RuneCountInString(remaining) > maxRunes {
		cut := findClauseCut(remaining, maxRunes)
		if cut <= 0 || cut >= len(remaining) {
			break
		}
		head := strings.TrimSpace(remaining[:cut])
		if head != "" {
			pieces = append(pieces, head)
		}
		remaining = strings.TrimSpace(remaining[cut:])
	}
	if remaining != "" {
		pieces = append(pieces, remaining)
	}
	return pieces
}

func NormalizeSpokenText(raw string) string {
	s := markdownLinkPattern.ReplaceAllString(raw, "$1")
	s = rawURLPattern.ReplaceAllString(s, " ")
	s = markdownBulletPat.ReplaceAllString(s, "")
	s = markdownStrikePat.ReplaceAllString(s, "$1")
	s = strings.ReplaceAll(s, "|", " ")
	s = speech.NormalizeForSpeech(s)
	hasAlphaNum := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			hasAlphaNum = true
			break
		}
	}
	if !hasAlphaNum {
		return ""
	}
	return s
}
