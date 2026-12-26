package textsearch

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	SafeSearchMinRunes = 2
	SafeSearchMaxRunes = 200
)

type SafeFTSQuery struct {
	Raw       string
	MatchExpr string
	Terms     []string
}

func BuildSafeFTS5Query(raw string) (SafeFTSQuery, bool) {
	trimmed := strings.TrimSpace(raw)
	runes := utf8.RuneCountInString(trimmed)
	if runes < SafeSearchMinRunes || runes > SafeSearchMaxRunes {
		return SafeFTSQuery{}, false
	}

	type segment struct {
		phrase bool
		tokens []string
	}

	var segments []segment
	var allTerms []string

	quoted := strings.Count(trimmed, `"`) >= 2 && strings.Count(trimmed, `"`)%2 == 0
	if quoted {
		var buf strings.Builder
		inQuote := false
		flush := func(isPhrase bool) {
			toks := extractSafeTokens(buf.String())
			buf.Reset()
			if len(toks) == 0 {
				return
			}
			segments = append(segments, segment{phrase: isPhrase, tokens: toks})
			allTerms = append(allTerms, toks...)
		}
		for _, r := range trimmed {
			if r == '"' {
				flush(inQuote)
				inQuote = !inQuote
				continue
			}
			buf.WriteRune(r)
		}
		flush(false)
	} else {
		toks := extractSafeTokens(trimmed)
		if len(toks) > 0 {
			segments = append(segments, segment{phrase: false, tokens: toks})
			allTerms = append(allTerms, toks...)
		}
	}

	if len(segments) == 0 || len(allTerms) == 0 {
		return SafeFTSQuery{}, false
	}

	var parts []string
	for segIdx, seg := range segments {
		isLastSeg := segIdx == len(segments)-1
		if seg.phrase {
			joined := strings.Join(seg.tokens, " ")
			parts = append(parts, `"`+joined+`"`)
			continue
		}
		for tokIdx, tok := range seg.tokens {
			isLastTok := isLastSeg && tokIdx == len(seg.tokens)-1
			if isLastTok && utf8.RuneCountInString(tok) >= 2 {
				parts = append(parts, `"`+tok+`"*`)
			} else {
				parts = append(parts, `"`+tok+`"`)
			}
		}
	}

	if len(parts) == 0 {
		return SafeFTSQuery{}, false
	}
	return SafeFTSQuery{
		Raw:       trimmed,
		MatchExpr: strings.Join(parts, " "),
		Terms:     allTerms,
	}, true
}

func extractSafeTokens(text string) []string {
	var out []string
	var buf strings.Builder
	flush := func() {
		if buf.Len() == 0 {
			return
		}
		tok := buf.String()
		buf.Reset()
		out = append(out, tok)
	}
	for _, r := range text {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			buf.WriteRune(unicode.ToLower(r))
		default:
			flush()
		}
	}
	flush()
	return out
}
