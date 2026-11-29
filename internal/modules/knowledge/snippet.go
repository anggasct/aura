package knowledge

import (
	"cmp"
	"slices"
	"strings"
	"unicode"

	"github.com/anggasct/aura/internal/platform/textsearch"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	SearchDetailSnippet       = "snippet"
	SearchDetailFull          = "full"
	DefaultSearchSnippetRunes = 300
)

type snippetMatch struct {
	start  int
	end    int
	termID int
}

type windowEvent struct {
	pos    int
	delta  int
	termID int
}

func ExtractSnippet(text, query string, maxRunes int) (string, bool) {
	if maxRunes <= 0 {
		maxRunes = DefaultSearchSnippetRunes
	}
	cleaned := cleanText(text)
	runes := []rune(cleaned)
	totalRunes := len(runes)
	if totalRunes <= maxRunes {
		return turn.NeutralizeUntrustedMarkers(cleaned), false
	}

	terms := snippetQueryTerms(query)
	matches := findSnippetMatches(runes, terms)
	start, end := selectSnippetWindow(totalRunes, maxRunes, len(terms), matches)
	start, end = snapSnippetBoundaries(runes, start, end, matches)

	var out strings.Builder
	out.Grow(end - start + 6)
	if start > 0 {
		out.WriteString("...")
	}
	out.WriteString(string(runes[start:end]))
	if end < totalRunes {
		out.WriteString("...")
	}
	return turn.NeutralizeUntrustedMarkers(out.String()), true
}

func snippetQueryTerms(query string) [][]rune {
	tokens := textsearch.FilterStopwords(textsearch.Tokenize(query))
	if len(tokens) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(tokens))
	terms := make([][]rune, 0, len(tokens))
	for _, tok := range tokens {
		lower := toLowerRunes(tok)
		key := string(lower)
		if key == "" {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		terms = append(terms, lower)
	}
	return terms
}

func toLowerRunes(s string) []rune {
	src := []rune(s)
	out := make([]rune, len(src))
	for i, r := range src {
		out[i] = unicode.ToLower(r)
	}
	return out
}

func findSnippetMatches(runes []rune, terms [][]rune) []snippetMatch {
	if len(terms) == 0 || len(runes) == 0 {
		return nil
	}
	lower := make([]rune, len(runes))
	for i, r := range runes {
		lower[i] = unicode.ToLower(r)
	}
	var matches []snippetMatch
	for termID, term := range terms {
		termLen := len(term)
		if termLen == 0 || termLen > len(lower) {
			continue
		}
		limit := len(lower) - termLen
		for pos := 0; pos <= limit; {
			if slices.Equal(lower[pos:pos+termLen], term) {
				matches = append(matches, snippetMatch{start: pos, end: pos + termLen, termID: termID})
				pos += termLen
				continue
			}
			pos++
		}
	}
	return matches
}

func selectSnippetWindow(totalRunes, maxRunes, termCount int, matches []snippetMatch) (start, end int) {
	if len(matches) == 0 {
		return 0, maxRunes
	}
	events := make([]windowEvent, 0, len(matches)*2)
	for _, m := range matches {
		wLo := m.end - maxRunes
		if m.end-m.start > maxRunes {
			wLo = m.start
		}
		events = append(events,
			windowEvent{pos: wLo, delta: 1, termID: m.termID},
			windowEvent{pos: m.start + 1, delta: -1, termID: m.termID},
		)
	}
	slices.SortFunc(events, func(a, b windowEvent) int {
		return cmp.Or(cmp.Compare(a.pos, b.pos), cmp.Compare(a.termID, b.termID))
	})

	counts := make([]int, termCount)
	distinct := 0
	total := 0
	bestDistinct := 0
	bestTotal := 0
	bestWLo := 0
	bestWHi := 0

	for i := 0; i < len(events); {
		pos := events[i].pos
		for i < len(events) && events[i].pos == pos {
			e := events[i]
			if e.delta > 0 {
				if counts[e.termID] == 0 {
					distinct++
				}
				counts[e.termID]++
				total++
			} else {
				counts[e.termID]--
				if counts[e.termID] == 0 {
					distinct--
				}
				total--
			}
			i++
		}
		if distinct == 0 || i >= len(events) {
			continue
		}
		if distinct > bestDistinct || (distinct == bestDistinct && total > bestTotal) {
			bestDistinct = distinct
			bestTotal = total
			bestWLo = pos
			bestWHi = events[i].pos - 1
		}
	}

	if bestDistinct == 0 {
		return 0, maxRunes
	}
	start = (bestWLo + bestWHi) / 2
	maxStart := totalRunes - maxRunes
	start = min(max(start, 0), maxStart)
	return start, start + maxRunes
}

func snapSnippetBoundaries(runes []rune, winStart, winEnd int, matches []snippetMatch) (start, end int) {
	start, end = winStart, winEnd
	totalRunes := len(runes)
	hasMatch := false
	matchStart, matchEnd := end, start
	for _, m := range matches {
		if m.start >= start && m.end <= end {
			hasMatch = true
			matchStart = min(matchStart, m.start)
			matchEnd = max(matchEnd, m.end)
		}
	}

	if start > 0 {
		s := start
		if !unicode.IsSpace(runes[s-1]) && !unicode.IsSpace(runes[s]) {
			for s < end && !unicode.IsSpace(runes[s]) {
				s++
			}
		}
		for s < end && unicode.IsSpace(runes[s]) {
			s++
		}
		if s < end && (!hasMatch || s <= matchStart) {
			start = s
		}
	}

	if end < totalRunes {
		e := end
		if !unicode.IsSpace(runes[e-1]) && !unicode.IsSpace(runes[e]) {
			for e > start && !unicode.IsSpace(runes[e-1]) {
				e--
			}
		}
		for e > start && unicode.IsSpace(runes[e-1]) {
			e--
		}
		if e > start && (!hasMatch || e >= matchEnd) {
			end = e
		}
	}

	return start, end
}
