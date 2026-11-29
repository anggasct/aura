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
	width := winEnd - winStart
	if width <= 0 {
		width = 1
	}

	if start > 0 && isMidToken(runes, start, totalRunes) {
		if lo, hi := wordBounds(runes, start); hi-lo <= width {
			ns, ne := lo, min(lo+width, totalRunes)
			if windowContainsAll(matches, start, end, ns, ne) {
				start, end = ns, ne
			} else if tokenHoldsMatch(matches, lo, hi) {
				// Word integrity outranks keeping every secondary hit: start at
				// the token boundary even when a later match falls outside.
				start, end = lo, ne
			}
		}
	}

	if end < totalRunes && isMidToken(runes, end, totalRunes) {
		if lo, hi := wordBounds(runes, end); hi-lo <= width {
			if start == 0 {
				if lo > 0 && windowContainsAll(matches, start, end, start, lo) {
					end = lo
				}
			} else if ns := max(hi-width, 0); !isMidToken(runes, ns, totalRunes) {
				if windowContainsAll(matches, start, end, ns, hi) {
					start, end = ns, hi
				}
			} else if fs := nextWordStart(runes, ns); fs < hi &&
				windowContainsAll(matches, start, end, fs, hi) {
				// Pulling start back to fit hi would land inside a token; advance
				// to the next whole word instead so the leading edge stays clean.
				start, end = fs, hi
			} else if lo > start && windowContainsAll(matches, start, end, start, lo) {
				// No clean start fits the trailing token end; keep start aligned
				// and cut before the trailing token rather than split a word.
				end = lo
			}
		}
	}

	start, end = trimSnippetEdges(runes, start, end)

	for range 4 {
		changed := false
		if start > 0 && start < end && isMidToken(runes, start, totalRunes) {
			if _, hi := wordBounds(runes, start); hi < end && windowContainsAll(matches, start, end, hi, end) {
				start = hi
				changed = true
			}
		}
		if end < totalRunes && start < end && isMidToken(runes, end, totalRunes) {
			if lo, _ := wordBounds(runes, end); lo > start && windowContainsAll(matches, start, end, start, lo) {
				end = lo
				changed = true
			}
		}
		if !changed {
			break
		}
		start, end = trimSnippetEdges(runes, start, end)
	}

	return start, end
}

func isMidToken(runes []rune, pos, total int) bool {
	return pos > 0 && pos < total && !unicode.IsSpace(runes[pos-1]) && !unicode.IsSpace(runes[pos])
}

func wordBounds(runes []rune, pos int) (lo, hi int) {
	lo = pos
	for lo > 0 && !unicode.IsSpace(runes[lo-1]) {
		lo--
	}
	hi = pos
	for hi < len(runes) && !unicode.IsSpace(runes[hi]) {
		hi++
	}
	return lo, hi
}

// tokenHoldsMatch reports whether any match lies within the token [lo, hi).
func tokenHoldsMatch(matches []snippetMatch, lo, hi int) bool {
	for _, m := range matches {
		if m.start >= lo && m.end <= hi {
			return true
		}
	}
	return false
}

func nextWordStart(runes []rune, pos int) int {
	for pos < len(runes) && !unicode.IsSpace(runes[pos]) {
		pos++
	}
	for pos < len(runes) && unicode.IsSpace(runes[pos]) {
		pos++
	}
	return pos
}

func trimSnippetEdges(runes []rune, start, end int) (trimStart, trimEnd int) {
	for start < end && unicode.IsSpace(runes[start]) {
		start++
	}
	for end > start && unicode.IsSpace(runes[end-1]) {
		end--
	}
	return start, end
}

// windowContainsAll reports whether every match inside the current window stays
// inside the proposed replacement window, so a boundary shift never drops a hit.
func windowContainsAll(matches []snippetMatch, curStart, curEnd, ns, ne int) bool {
	for _, m := range matches {
		if m.start < curStart || m.end > curEnd {
			continue
		}
		if m.start < ns || m.end > ne {
			return false
		}
	}
	return true
}
