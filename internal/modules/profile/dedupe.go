package profile

import (
	"cmp"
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
	nearDuplicateJaccardThreshold    = 0.60
)

func normalizeFactKey(key string) string {
	return normalizeFactText(key)
}

func normalizeFactValue(value string) string {
	return normalizeFactText(value)
}

func normalizeFactText(text string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), " ")
}

func isFactStopword(token string) bool {
	switch token {
	case "a", "an", "the", "in", "on", "at", "to", "for", "of", "with", "by", "from", "as",
		"is", "are", "was", "were", "be", "been", "being", "and", "or", "but",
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

func significantFactTokens(text string, fallbackRaw bool) map[string]struct{} {
	raw := textsearch.Tokenize(strings.ToLower(text))
	if len(raw) == 0 {
		return nil
	}
	filtered := make(map[string]struct{}, len(raw))
	for _, token := range raw {
		if !isFactStopword(token) {
			filtered[token] = struct{}{}
		}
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

func isNearDuplicateFact(candKey, candValue, existKey, existValue string) bool {
	normValA := normalizeFactValue(candValue)
	normValB := normalizeFactValue(existValue)
	if normValA == "" || normValB == "" {
		return false
	}
	if normValA == normValB {
		return true
	}
	normKeyA := normalizeFactKey(candKey)
	normKeyB := normalizeFactKey(existKey)
	keyA := significantFactTokens(candKey, false)
	keyB := significantFactTokens(existKey, false)
	valA := significantFactTokens(candValue, true)
	valB := significantFactTokens(existValue, true)

	valInter := tokenIntersectionCount(valA, valB)
	keysRelated := (normKeyA != "" && normKeyA == normKeyB) ||
		tokenIntersectionCount(keyA, keyB) > 0 ||
		tokenIntersectionCount(keyA, valB) > 0 ||
		tokenIntersectionCount(keyB, valA) > 0

	shorter, longer := normValA, normValB
	if utf8.RuneCountInString(shorter) > utf8.RuneCountInString(longer) {
		shorter, longer = longer, shorter
	}
	if utf8.RuneCountInString(shorter) >= nearDuplicateMinContainmentRunes &&
		strings.Contains(longer, shorter) &&
		(keysRelated || valInter >= 2) {
		return true
	}

	if valInter == 0 || len(valA) == 0 || len(valB) == 0 {
		return false
	}
	valUnion := len(valA) + len(valB) - valInter
	valJaccard := float64(valInter) / float64(valUnion)
	if valJaccard == 1.0 {
		return true
	}
	valOverlap := float64(valInter) / float64(min(len(valA), len(valB)))
	if keysRelated && valOverlap >= nearDuplicateOverlapThreshold {
		return true
	}
	if valInter >= 2 && valJaccard >= nearDuplicateJaccardThreshold {
		return true
	}
	if valInter >= 2 {
		combA := mergeTokenSets(keyA, valA)
		combB := mergeTokenSets(keyB, valB)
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
		if isNearDuplicateFact(key, value, existing.Key, existing.Value) {
			return *existing, true
		}
	}
	return Fact{}, false
}
