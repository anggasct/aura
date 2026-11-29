package memory

import (
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/textsearch"
)

const (
	minSubstringDuplicateRunes = 32
	minJaccardTokens           = 6
	jaccardNumerator           = 3
	jaccardDenominator         = 4
)

type coveredSummaryRange struct {
	sessionID string
	from      uint64
	to        uint64
}

type dedupeEntry struct {
	normalized string
	tokens     map[string]struct{}
}

type preparedCandidate struct {
	doc        *RecallDocument
	normalized string
	tokens     map[string]struct{}
}

type recallDeduper struct {
	seenIDs   map[string]struct{}
	exact     map[string]struct{}
	summaries []coveredSummaryRange
	entries   []dedupeEntry
}

func newRecallDeduper(capacity int) *recallDeduper {
	if capacity < 0 {
		capacity = 0
	}
	return &recallDeduper{
		seenIDs: make(map[string]struct{}, capacity),
		exact:   make(map[string]struct{}, capacity),
		entries: make([]dedupeEntry, 0, capacity),
	}
}

func normalizeRecallContent(content string) string {
	return strings.Join(strings.Fields(strings.ToLower(content)), " ")
}

func recallTokenSet(normalized string) map[string]struct{} {
	raw := textsearch.Tokenize(normalized)
	if len(raw) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(raw))
	for _, token := range raw {
		set[token] = struct{}{}
	}
	return set
}

func tokenJaccardAtLeast(a, b map[string]struct{}) bool {
	if len(a) < minJaccardTokens || len(b) < minJaccardTokens {
		return false
	}
	small, large := a, b
	if len(small) > len(large) {
		small, large = large, small
	}
	intersection := 0
	for token := range small {
		if _, ok := large[token]; ok {
			intersection++
		}
	}
	union := len(a) + len(b) - intersection
	if union <= 0 {
		return false
	}
	return intersection*jaccardDenominator >= union*jaccardNumerator
}

func (d *recallDeduper) isCoveredBySummary(doc *RecallDocument) bool {
	if doc.PromptVersion != "" {
		return false
	}
	for i := range d.summaries {
		r := &d.summaries[i]
		if r.sessionID == doc.SessionID && doc.FromSequence >= r.from && doc.ToSequence <= r.to {
			return true
		}
	}
	return false
}

func (d *recallDeduper) isNearDuplicate(normalized string, tokens map[string]struct{}) bool {
	if normalized == "" {
		return false
	}
	if _, exists := d.exact[normalized]; exists {
		return true
	}
	checkSubstring := utf8.RuneCountInString(normalized) >= minSubstringDuplicateRunes
	checkJaccard := len(tokens) >= minJaccardTokens
	if !checkSubstring && !checkJaccard {
		return false
	}
	for i := range d.entries {
		entry := &d.entries[i]
		if checkSubstring && strings.Contains(entry.normalized, normalized) {
			return true
		}
		if checkJaccard && tokenJaccardAtLeast(tokens, entry.tokens) {
			return true
		}
	}
	return false
}

func (d *recallDeduper) prepare(doc *RecallDocument) (preparedCandidate, bool) {
	if _, exists := d.seenIDs[doc.ID]; exists {
		return preparedCandidate{}, false
	}
	if d.isCoveredBySummary(doc) {
		return preparedCandidate{}, false
	}
	normalized := normalizeRecallContent(doc.Content)
	tokens := recallTokenSet(normalized)
	if d.isNearDuplicate(normalized, tokens) {
		return preparedCandidate{}, false
	}
	return preparedCandidate{
		doc:        doc,
		normalized: normalized,
		tokens:     tokens,
	}, true
}

func (d *recallDeduper) record(candidate *preparedCandidate) {
	d.seenIDs[candidate.doc.ID] = struct{}{}
	if candidate.doc.PromptVersion != "" {
		d.summaries = append(d.summaries, coveredSummaryRange{
			sessionID: candidate.doc.SessionID,
			from:      candidate.doc.FromSequence,
			to:        candidate.doc.ToSequence,
		})
	}
	if candidate.normalized != "" {
		d.exact[candidate.normalized] = struct{}{}
		d.entries = append(d.entries, dedupeEntry{
			normalized: candidate.normalized,
			tokens:     candidate.tokens,
		})
	}
}

func orderSummariesFirst(candidates []RecallDocument) []RecallDocument {
	if len(candidates) < 2 {
		return candidates
	}
	summaries := make([]RecallDocument, 0, len(candidates))
	raw := make([]RecallDocument, 0, len(candidates))
	for i := range candidates {
		if candidates[i].PromptVersion != "" {
			summaries = append(summaries, candidates[i])
		} else {
			raw = append(raw, candidates[i])
		}
	}
	if len(summaries) == 0 || len(raw) == 0 {
		return candidates
	}
	ordered := make([]RecallDocument, 0, len(candidates))
	ordered = append(ordered, summaries...)
	ordered = append(ordered, raw...)
	return ordered
}

func prioritizeCoveringSummaries(candidates []RecallDocument) []RecallDocument {
	if len(candidates) < 2 {
		return candidates
	}
	summaryIndices := make([]int, 0, len(candidates))
	for i := range candidates {
		if candidates[i].PromptVersion != "" {
			summaryIndices = append(summaryIndices, i)
		}
	}
	if len(summaryIndices) == 0 {
		return candidates
	}
	emitted := make([]bool, len(candidates))
	ordered := make([]RecallDocument, 0, len(candidates))
	for i := range candidates {
		if emitted[i] {
			continue
		}
		if candidates[i].PromptVersion == "" {
			for _, sumIdx := range summaryIndices {
				if emitted[sumIdx] {
					continue
				}
				sum := &candidates[sumIdx]
				if sum.SessionID == candidates[i].SessionID &&
					candidates[i].FromSequence >= sum.FromSequence &&
					candidates[i].ToSequence <= sum.ToSequence {
					ordered = append(ordered, candidates[sumIdx])
					emitted[sumIdx] = true
				}
			}
		}
		ordered = append(ordered, candidates[i])
		emitted[i] = true
	}
	return ordered
}

func selectUniqueRecallDocuments(
	candidates []RecallDocument,
	deduper *recallDeduper,
	maxDocs, tokenBudget int,
) (selected []RecallDocument, usedTokens int) {
	if maxDocs <= 0 || tokenBudget <= 0 || len(candidates) == 0 {
		return []RecallDocument{}, 0
	}
	selected = make([]RecallDocument, 0, min(len(candidates), maxDocs))
	for i := range candidates {
		if len(selected) >= maxDocs {
			break
		}
		prepared, ok := deduper.prepare(&candidates[i])
		if !ok {
			continue
		}
		estimate := estimateTokens(candidates[i].Content)
		if usedTokens+estimate > tokenBudget {
			continue
		}
		deduper.record(&prepared)
		usedTokens += estimate
		selected = append(selected, candidates[i])
	}
	return selected, usedTokens
}
