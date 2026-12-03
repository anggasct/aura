package memory

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/textsearch"
)

const (
	minSubstringDuplicateRunes  = 24
	minJaccardTokens            = 5
	jaccardNumerator            = 7
	jaccardDenominator          = 10
	minOverlapTokens            = 3
	overlapNumerator            = 4
	overlapDenominator          = 5
	maxRecallDocRunes           = 600
	maxRecallDocBytes           = 1024
	defaultMaxRecallRenderBytes = 4096
)

func recallRenderByteBudget(tokenBudget int) int {
	if tokenBudget > 0 {
		return min(defaultMaxRecallRenderBytes, tokenBudget*4)
	}
	return defaultMaxRecallRenderBytes
}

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
	skip      func(doc *RecallDocument) bool
}

func newRecallDeduper(capacity int, skip func(doc *RecallDocument) bool) *recallDeduper {
	if capacity < 0 {
		capacity = 0
	}
	return &recallDeduper{
		seenIDs: make(map[string]struct{}, capacity),
		exact:   make(map[string]struct{}, capacity),
		entries: make([]dedupeEntry, 0, capacity),
		skip:    skip,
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

func tokenOverlapAtLeast(a, b map[string]struct{}) bool {
	minLen := min(len(a), len(b))
	if minLen < minOverlapTokens {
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
	return intersection*overlapDenominator >= minLen*overlapNumerator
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
	normRunes := utf8.RuneCountInString(normalized)
	checkJaccard := len(tokens) >= minJaccardTokens
	checkOverlap := len(tokens) >= minOverlapTokens
	for i := range d.entries {
		entry := &d.entries[i]
		shorter, longer := normalized, entry.normalized
		shorterRunes := normRunes
		if entryRunes := utf8.RuneCountInString(entry.normalized); entryRunes < normRunes {
			shorter, longer = entry.normalized, normalized
			shorterRunes = entryRunes
		}
		if shorterRunes >= minSubstringDuplicateRunes && strings.Contains(longer, shorter) {
			return true
		}
		if checkJaccard && tokenJaccardAtLeast(tokens, entry.tokens) {
			return true
		}
		if checkOverlap && tokenOverlapAtLeast(tokens, entry.tokens) {
			return true
		}
	}
	return false
}

func (d *recallDeduper) prepare(doc *RecallDocument) (preparedCandidate, bool) {
	if d.skip != nil && d.skip(doc) {
		return preparedCandidate{}, false
	}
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

func truncateRecallDocContent(content string) string {
	if utf8.RuneCountInString(content) <= maxRecallDocRunes && len(content) <= maxRecallDocBytes {
		return content
	}
	const ellipsis = "..."
	if !utf8.ValidString(content) {
		content = strings.ToValidUTF8(content, "\uFFFD")
	}
	runes := []rune(content)
	maxR := min(len(runes), maxRecallDocRunes-len(ellipsis))
	for maxR > 0 && len(string(runes[:maxR]))+len(ellipsis) > maxRecallDocBytes {
		maxR--
	}
	if maxR <= 0 {
		return ellipsis
	}
	cut := maxR
	floor := max(cut-32, cut/2)
	for cut > floor && !unicode.IsSpace(runes[cut-1]) {
		cut--
	}
	if cut == floor {
		cut = maxR
	}
	trimmed := strings.TrimRightFunc(string(runes[:cut]), unicode.IsSpace)
	if trimmed == "" {
		trimmed = string(runes[:maxR])
	}
	return trimmed + ellipsis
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
		doc := candidates[i]
		doc.Content = truncateRecallDocContent(doc.Content)
		prepared, ok := deduper.prepare(&doc)
		if !ok {
			continue
		}
		estimate := estimateTokens(doc.Content)
		if usedTokens+estimate > tokenBudget {
			continue
		}
		deduper.record(&prepared)
		usedTokens += estimate
		selected = append(selected, doc)
	}
	return selected, usedTokens
}
