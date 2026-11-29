package profile

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/textsearch"
)

const (
	dedupeScanLimit                  = 200
	nearDuplicateMinContainmentRunes = 16
	nearDuplicateOverlapThreshold    = 0.75
	nearDuplicateJaccardThreshold    = 0.70
)

func normalizeFactKey(key string) string {
	return strings.Join(extractKeyTokens(key), " ")
}

func normalizeFactValue(value string) string {
	return strings.Join(extractValueTokens(value), " ")
}

func extractKeyTokens(key string) []string {
	tokens := textsearch.Tokenize(strings.ToLower(key))
	out := make([]string, 0, len(tokens))
	for _, token := range tokens {
		cleaned := strings.FieldsFunc(token, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		})
		out = append(out, cleaned...)
	}
	return out
}

func extractValueTokens(value string) []string {
	runes := []rune(strings.ToLower(value))
	var tokens []string
	var buf strings.Builder

	flush := func() {
		if buf.Len() > 0 {
			tokens = append(tokens, buf.String())
			buf.Reset()
		}
	}

	for i, r := range runes {
		prevIsAlnum := i > 0 && (unicode.IsLetter(runes[i-1]) || unicode.IsDigit(runes[i-1]))
		prevIsSymbol := i > 0 && (runes[i-1] == '+' || runes[i-1] == '#')
		nextIsDigit := i+1 < len(runes) && unicode.IsDigit(runes[i+1])
		prevIsLetter := i > 0 && unicode.IsLetter(runes[i-1])
		nextIsLetter := i+1 < len(runes) && unicode.IsLetter(runes[i+1])
		prevIsDigit := i > 0 && unicode.IsDigit(runes[i-1])

		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			buf.WriteRune(r)
		case (r == '+' || r == '#') && (prevIsAlnum || prevIsSymbol):
			buf.WriteRune(r)
		case r == '-' && prevIsAlnum && nextIsDigit:
			buf.WriteRune(r)
		case r == '.' && prevIsDigit && nextIsDigit:
			buf.WriteRune(r)
		case r == '\'' && prevIsLetter && nextIsLetter:
			continue
		default:
			flush()
		}
	}
	flush()
	return tokens
}

func isFactStopword(token string) bool {
	switch token {
	case "a", "an", "the", "in", "on", "at", "to", "for", "of", "with", "by", "from", "as",
		"is", "are", "was", "were", "be", "been", "being", "and", "or", "but", "do", "does", "did",
		"that", "this", "it", "its", "such", "very", "also", "too", "into", "about",
		"you", "your",
		"yang", "dan", "di", "ke", "dari", "ini", "itu", "aku", "saya", "kita", "kami",
		"ya", "kan", "eh", "dong", "nih", "loh", "ada", "atau", "untuk", "pada", "juga",
		"dengan", "sudah", "belum", "lagi", "tadi", "bisa",
		"owner", "user", "prefers", "prefer", "preferred", "preference",
		"writes", "write", "writing", "messages", "message",
		"communicates", "communicate", "communicating", "communication",
		"speaks", "speak", "speaking",
		"uses", "use", "using",
		"style", "often", "usually", "typically", "generally", "mostly", "frequently":
		return true
	default:
		return false
	}
}

func isGenericKeyBoilerplate(token string) bool {
	switch token {
	case "status", "mode", "setting", "settings", "option", "options",
		"config", "state", "type", "flag", "value", "level":
		return true
	default:
		return false
	}
}

func isCategoryGenericToken(token string) bool {
	switch token {
	case "preference", "tool", "language", "timezone", "project", "habit":
		return true
	default:
		return false
	}
}

func isRegisterQualifierToken(token string) bool {
	switch token {
	case "casual", "informal", "slang", "colloquial", "santai", "gaul":
		return true
	default:
		return false
	}
}

func isNegationToken(token string) bool {
	switch token {
	case "not", "no", "never", "without", "avoid", "avoids", "avoiding",
		"dislike", "dislikes", "hate", "hates",
		"dont", "doesn", "doesnt", "cannot", "cant", "wont", "isnt", "arent",
		"tidak", "bukan", "jangan", "gak", "nggak", "engga", "enggak":
		return true
	default:
		return false
	}
}

func isConjunctionToken(token string) bool {
	switch token {
	case "and", "or", "dan", "atau":
		return true
	default:
		return false
	}
}

func hasNegationPolarity(tokens []string) bool {
	for _, token := range tokens {
		if isNegationToken(token) {
			return true
		}
	}
	return false
}

func hasConjunction(tokens []string) bool {
	for _, token := range tokens {
		if isConjunctionToken(token) {
			return true
		}
	}
	return false
}

func extractNumericTokens(tokens []string) map[string]struct{} {
	nums := make(map[string]struct{})
	for _, token := range tokens {
		if strings.ContainsFunc(token, unicode.IsDigit) {
			nums[token] = struct{}{}
		}
	}
	return nums
}

func significantTokensFromSlice(raw []string, dropKeyBoilerplate, fallbackRaw bool) map[string]struct{} {
	if len(raw) == 0 {
		return nil
	}
	filtered := make(map[string]struct{}, len(raw))
	for _, token := range textsearch.FilterStopwords(raw) {
		if isFactStopword(token) {
			continue
		}
		if dropKeyBoilerplate && isGenericKeyBoilerplate(token) {
			continue
		}
		filtered[token] = struct{}{}
	}
	if len(filtered) == 0 && fallbackRaw {
		for _, token := range raw {
			filtered[token] = struct{}{}
		}
	}
	return filtered
}

func tokenIntersectionCount(a, b map[string]struct{}) int {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	count := 0
	for token := range a {
		if _, ok := b[token]; ok {
			count++
		}
	}
	return count
}

func mergeTokenSets(a, b map[string]struct{}) map[string]struct{} {
	merged := make(map[string]struct{}, len(a)+len(b))
	for token := range a {
		merged[token] = struct{}{}
	}
	for token := range b {
		merged[token] = struct{}{}
	}
	return merged
}

func countNonQualifierDiff(from, against map[string]struct{}) int {
	count := 0
	for token := range from {
		if _, ok := against[token]; ok {
			continue
		}
		if isRegisterQualifierToken(token) {
			continue
		}
		count++
	}
	return count
}

func countKeyEntityDiff(from, against map[string]struct{}) int {
	count := 0
	for token := range from {
		if _, ok := against[token]; ok {
			continue
		}
		if isCategoryGenericToken(token) || isRegisterQualifierToken(token) {
			continue
		}
		count++
	}
	return count
}

func hasRegisterQualifier(tokens map[string]struct{}) bool {
	for token := range tokens {
		if isRegisterQualifierToken(token) {
			return true
		}
	}
	return false
}

func isNearDuplicateFact(candKey, candValue, existKey, existValue string) bool {
	rawKeyA := extractKeyTokens(candKey)
	rawKeyB := extractKeyTokens(existKey)
	rawValA := extractValueTokens(candValue)
	rawValB := extractValueTokens(existValue)
	if len(rawValA) == 0 || len(rawValB) == 0 {
		return false
	}

	if (hasNegationPolarity(rawKeyA) || hasNegationPolarity(rawValA)) !=
		(hasNegationPolarity(rawKeyB) || hasNegationPolarity(rawValB)) {
		return false
	}
	if !maps.Equal(extractNumericTokens(rawValA), extractNumericTokens(rawValB)) {
		return false
	}

	normKeyA := strings.Join(rawKeyA, " ")
	normKeyB := strings.Join(rawKeyB, " ")
	normValA := strings.Join(rawValA, " ")
	normValB := strings.Join(rawValB, " ")

	keyA := significantTokensFromSlice(rawKeyA, true, false)
	keyB := significantTokensFromSlice(rawKeyB, true, false)
	valA := significantTokensFromSlice(rawValA, false, true)
	valB := significantTokensFromSlice(rawValB, false, true)
	combA := mergeTokenSets(keyA, valA)
	combB := mergeTokenSets(keyB, valB)

	valInter := tokenIntersectionCount(valA, valB)
	disjointKeyEntities := countKeyEntityDiff(keyA, combB) > 0 && countKeyEntityDiff(keyB, combA) > 0
	keysRelated := !disjointKeyEntities && ((normKeyA != "" && normKeyA == normKeyB) ||
		tokenIntersectionCount(keyA, keyB) > 0 ||
		tokenIntersectionCount(keyA, valB) > 0 ||
		tokenIntersectionCount(keyB, valA) > 0)

	if normValA == normValB {
		return keysRelated || (!disjointKeyEntities && len(valA) >= 2)
	}

	if valInter == 0 || len(valA) == 0 || len(valB) == 0 {
		return false
	}

	bothDisjointEntities := countNonQualifierDiff(valA, combB) > 0 && countNonQualifierDiff(valB, combA) > 0
	if bothDisjointEntities {
		return false
	}

	conjA := hasConjunction(rawValA)
	conjB := hasConjunction(rawValB)
	if min(len(valA), len(valB)) == 1 && len(valA) != len(valB) {
		if conjA != conjB {
			return false
		}
		longerRaw, longerVal := rawValA, valA
		if len(valB) > len(valA) {
			longerRaw, longerVal = rawValB, valB
		}
		if len(longerRaw) == len(longerVal) && !hasRegisterQualifier(longerVal) {
			return false
		}
	}

	shorter, longer := normValA, normValB
	if utf8.RuneCountInString(shorter) > utf8.RuneCountInString(longer) {
		shorter, longer = longer, shorter
	}
	if utf8.RuneCountInString(shorter) >= nearDuplicateMinContainmentRunes &&
		strings.Contains(longer, shorter) &&
		conjA == conjB &&
		(keysRelated || (!disjointKeyEntities && valInter >= 2)) {
		return true
	}

	valUnion := len(valA) + len(valB) - valInter
	valJaccard := float64(valInter) / float64(valUnion)
	if valJaccard == 1.0 {
		return keysRelated || (!disjointKeyEntities && len(valA) >= 2)
	}
	valOverlap := float64(valInter) / float64(min(len(valA), len(valB)))
	if keysRelated && valOverlap >= nearDuplicateOverlapThreshold {
		return true
	}
	if !disjointKeyEntities && valInter >= 2 && valJaccard >= nearDuplicateJaccardThreshold {
		return true
	}
	if !disjointKeyEntities && valInter >= 2 {
		combInter := tokenIntersectionCount(combA, combB)
		if combInter >= 2 && len(combA) > 0 && len(combB) > 0 {
			combOverlap := float64(combInter) / float64(min(len(combA), len(combB)))
			if combOverlap >= nearDuplicateOverlapThreshold {
				return true
			}
		}
	}
	return false
}

func factPriorityRank(fact *Fact) int {
	if fact == nil {
		return 3
	}
	switch fact.Status {
	case StatusActive:
		if fact.OwnerVerified {
			return 0
		}
		return 1
	case StatusCandidate:
		return 2
	default:
		return 3
	}
}

func compareFactPriority(a, b *Fact) int {
	if a == nil && b == nil {
		return 0
	}
	if a == nil {
		return 1
	}
	if b == nil {
		return -1
	}
	if c := cmp.Compare(factPriorityRank(a), factPriorityRank(b)); c != 0 {
		return c
	}
	if c := cmp.Compare(b.Confidence, a.Confidence); c != 0 {
		return c
	}
	return cmp.Compare(a.ID, b.ID)
}

func collectPrioritizedFacts(actives, candidates []Fact) []*Fact {
	combined := make([]*Fact, 0, len(actives)+len(candidates))
	for i := range actives {
		combined = append(combined, &actives[i])
	}
	for i := range candidates {
		combined = append(combined, &candidates[i])
	}
	slices.SortFunc(combined, compareFactPriority)
	return combined
}

func selectNearDuplicateFact(actives, candidates []Fact, key, value string, now time.Time) (Fact, bool) {
	prioritized := collectPrioritizedFacts(actives, candidates)
	for _, existing := range prioritized {
		if existing.ExpiresAt != nil && !existing.ExpiresAt.After(now) {
			continue
		}
		if existing.Status == StatusCandidate && existing.Origin == OriginAgent {
			continue
		}
		if isNearDuplicateFact(key, value, existing.Key, existing.Value) {
			return *existing, true
		}
	}
	return Fact{}, false
}
