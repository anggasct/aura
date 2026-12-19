package textsearch

import (
	"cmp"
	"math"
	"slices"
	"strings"
)

const (
	bm25K1 = 1.2
	bm25B  = 0.75

	bm25NameWeight      = 4
	bm25NamespaceWeight = 3
	bm25TagWeight       = 3
	bm25DescWeight      = 1
)

type BM25Document struct {
	ID          string
	Name        string
	Namespace   string
	Tags        []string
	Description string
}

type BM25Hit struct {
	ID    string
	Score float64
}

type bm25Entry struct {
	id         string
	lowerName  string
	nameTokens []string
	termFreq   map[string]int
	docLen     int
}

type BM25Index struct {
	entries   []bm25Entry
	docFreq   map[string]int
	avgDocLen float64
}

func NewBM25Index(docs []BM25Document) *BM25Index {
	entries := make([]bm25Entry, 0, len(docs))
	docFreq := make(map[string]int, len(docs)*4)
	totalLen := 0

	for i := range docs {
		doc := &docs[i]
		tf := make(map[string]int, 16)
		nameToks := lowerTokens(doc.Name)
		addWeightedTokens(tf, nameToks, bm25NameWeight)
		addWeightedTokens(tf, lowerTokens(doc.Namespace), bm25NamespaceWeight)
		for _, tag := range doc.Tags {
			addWeightedTokens(tf, lowerTokens(tag), bm25TagWeight)
		}
		addWeightedTokens(tf, FilterStopwords(lowerTokens(doc.Description)), bm25DescWeight)

		docLen := 0
		for term, count := range tf {
			docLen += count
			docFreq[term]++
		}
		totalLen += docLen
		entries = append(entries, bm25Entry{
			id:         doc.ID,
			lowerName:  strings.ToLower(doc.Name),
			nameTokens: nameToks,
			termFreq:   tf,
			docLen:     docLen,
		})
	}

	avgLen := 0.0
	if len(entries) > 0 {
		avgLen = float64(totalLen) / float64(len(entries))
	}
	return &BM25Index{
		entries:   entries,
		docFreq:   docFreq,
		avgDocLen: avgLen,
	}
}

func (idx *BM25Index) Search(query string, limit int) []BM25Hit {
	if idx == nil || len(idx.entries) == 0 || limit <= 0 {
		return nil
	}
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return nil
	}
	lowerQuery := strings.ToLower(trimmed)
	qTokens := FilterStopwords(lowerTokens(trimmed))
	if len(qTokens) == 0 {
		qTokens = lowerTokens(trimmed)
	}
	if len(qTokens) == 0 {
		return nil
	}

	n := float64(len(idx.entries))
	avgLen := idx.avgDocLen
	if avgLen <= 0 {
		avgLen = 1
	}

	hits := make([]BM25Hit, 0, min(limit, len(idx.entries)))
	for i := range idx.entries {
		entry := &idx.entries[i]
		score := 0.0
		if entry.lowerName == lowerQuery {
			score += 100.0
		} else if strings.Contains(entry.lowerName, lowerQuery) {
			score += 20.0
		}
		for _, qt := range qTokens {
			if tf := entry.termFreq[qt]; tf > 0 {
				df := float64(idx.docFreq[qt])
				idf := math.Log((n-df+0.5)/(df+0.5) + 1.0)
				tfFloat := float64(tf)
				denom := tfFloat + bm25K1*(1.0-bm25B+bm25B*(float64(entry.docLen)/avgLen))
				score += idf * (tfFloat * (bm25K1 + 1.0)) / denom
				continue
			}
			for _, nt := range entry.nameTokens {
				if strings.HasPrefix(nt, qt) {
					score += 0.5
					break
				}
			}
		}
		if score > 0 {
			hits = append(hits, BM25Hit{ID: entry.id, Score: score})
		}
	}

	slices.SortFunc(hits, func(a, b BM25Hit) int {
		if c := cmp.Compare(b.Score, a.Score); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

func lowerTokens(raw string) []string {
	toks := Tokenize(raw)
	if len(toks) == 0 {
		return nil
	}
	out := make([]string, len(toks))
	for i, tok := range toks {
		out[i] = strings.ToLower(tok)
	}
	return out
}

func addWeightedTokens(tf map[string]int, tokens []string, weight int) {
	for _, tok := range tokens {
		tf[tok] += weight
	}
}
