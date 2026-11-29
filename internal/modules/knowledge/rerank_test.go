package knowledge

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/rerank"
	"github.com/anggasct/aura/internal/platform/secret/secrettest"
)

type rerankCall struct {
	query     string
	documents []string
	topN      int
}

type fakeReranker struct {
	mu      sync.Mutex
	calls   []rerankCall
	fn      func(ctx context.Context, query string, documents []string, topN int) ([]rerank.Result, error)
	results []rerank.Result
	err     error
	block   chan struct{}
}

func (f *fakeReranker) Rerank(ctx context.Context, query string, documents []string, topN int) ([]rerank.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, rerankCall{
		query:     query,
		documents: slices.Clone(documents),
		topN:      topN,
	})
	fn, results, err, block := f.fn, slices.Clone(f.results), f.err, f.block
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if fn != nil {
		return fn(ctx, query, documents, topN)
	}
	if err != nil {
		return nil, err
	}
	return results, nil
}

func (f *fakeReranker) recorded() []rerankCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func testRerankSettings(maxCandidates int, timeout time.Duration, publicQueries bool, collections ...string) *RerankSettings {
	return &RerankSettings{
		Destination:   "api.example.com:443",
		Model:         "rerank-v3.5",
		APIStyle:      RerankAPIStyleCohere,
		MaxCandidates: maxCandidates,
		Timeout:       timeout,
		PublicQueries: publicQueries,
		Collections:   collections,
	}
}

func TestRetrieverReranksCandidatesPreservingTrustAndFallback(t *testing.T) {
	t.Run("reorders candidates updates score preserves trust and all three base modes", func(t *testing.T) {
		baseHits := []Hit{
			{ChunkID: "c0", Collection: "support", Label: "a.md", Heading: "H0", Content: "refund zero", Score: 0.1, Trusted: true},
			{ChunkID: "c1", Collection: "support", Label: "b.md", Heading: "H1", Content: "refund one", Score: 0.2, Trusted: false},
			{ChunkID: "c2", Collection: "support", Label: "c.md", Heading: "H2", Content: "refund two", Score: 0.3, Trusted: true},
			{ChunkID: "c3", Collection: "support", Label: "d.md", Heading: "H3", Content: "refund three", Score: 0.4, Trusted: false},
		}

		cases := map[string]struct {
			setup    func(t *testing.T, rr *fakeReranker) *Retriever
			wantMode string
		}{
			"lexical": {
				setup: func(t *testing.T, rr *fakeReranker) *Retriever {
					r, err := NewRetriever(lexicalIndex(baseHits...), &fakeSecrets{}, WithReranker(&RerankWiringConfig{
						Reranker: rr,
						Settings: testRerankSettings(3, 500*time.Millisecond, false),
					}))
					if err != nil {
						t.Fatalf("NewRetriever: %v", err)
					}
					return r
				},
				wantMode: ModeLexicalRerank,
			},
			"hybrid": {
				setup: func(t *testing.T, rr *fakeReranker) *Retriever {
					view := &fakeView{size: 1, hits: slices.Clone(baseHits)}
					embedder := &countingEmbedder{vector: []float32{1, 0, 0, 0}}
					r, err := NewRetriever(
						lexicalIndex(baseHits...),
						&fakeSecrets{},
						WithVectors(&VectorConfig{Index: &fakeVectorIndex{view: view}, Embedder: embedder, Settings: vectorSettings(false)}),
						WithReranker(&RerankWiringConfig{Reranker: rr, Settings: testRerankSettings(3, 500*time.Millisecond, false)}),
					)
					if err != nil {
						t.Fatalf("NewRetriever: %v", err)
					}
					return r
				},
				wantMode: ModeHybridRerank,
			},
			"lexical_fallback": {
				setup: func(t *testing.T, rr *fakeReranker) *Retriever {
					view := &fakeView{size: 1, hits: slices.Clone(baseHits)}
					embedder := &countingEmbedder{err: errors.New("embed down")}
					r, err := NewRetriever(
						lexicalIndex(baseHits...),
						&fakeSecrets{},
						WithVectors(&VectorConfig{Index: &fakeVectorIndex{view: view}, Embedder: embedder, Settings: vectorSettings(false)}),
						WithReranker(&RerankWiringConfig{Reranker: rr, Settings: testRerankSettings(3, 500*time.Millisecond, false)}),
					)
					if err != nil {
						t.Fatalf("NewRetriever: %v", err)
					}
					return r
				},
				wantMode: ModeLexicalFallbackRerank,
			},
		}

		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				rr := &fakeReranker{
					results: []rerank.Result{
						{Index: 2, Score: 0.99},
						{Index: 1, Score: 0.85},
					},
				}
				retriever := tc.setup(t, rr)
				found, err := retriever.Search(t.Context(), &SearchRequest{
					Scope: []string{"support"},
					Query: "refund",
					Depth: SearchDepth,
					Class: principal.ClassOwner,
				})
				if err != nil {
					t.Fatalf("Search: %v", err)
				}
				if found.Mode != tc.wantMode {
					t.Fatalf("mode = %q, want %q", found.Mode, tc.wantMode)
				}
				wantIDs := []string{"c2", "c1", "c0", "c3"}
				if got := hitIDs(found.Hits); !slices.Equal(got, wantIDs) {
					t.Fatalf("hit order = %v, want %v (returned, omitted submitted, tail)", got, wantIDs)
				}
				if found.Hits[0].Score != 0.99 || found.Hits[1].Score != 0.85 {
					t.Fatalf("scores = %v, %v; want 0.99, 0.85", found.Hits[0].Score, found.Hits[1].Score)
				}
				wantTrusted := []bool{true, false, true, false}
				for i, want := range wantTrusted {
					if found.Hits[i].Trusted != want {
						t.Errorf("hit[%d] (%s) Trusted = %v, want %v", i, found.Hits[i].ChunkID, found.Hits[i].Trusted, want)
					}
				}
				calls := rr.recorded()
				if len(calls) != 1 || len(calls[0].documents) != 3 || calls[0].topN != 3 {
					t.Fatalf("calls = %+v, want 1 call with 3 docs", calls)
				}
				if calls[0].documents[0] != "a.md\nH0\nrefund zero" {
					t.Errorf("doc[0] = %q, want formatted label+heading+content", calls[0].documents[0])
				}
			})
		}
	})

	t.Run("non owner hits stay untrusted after rerank", func(t *testing.T) {
		hits := []Hit{
			{ChunkID: "c0", Collection: "support", Label: "a.md", Content: "refund zero", Trusted: true},
			{ChunkID: "c1", Collection: "support", Label: "b.md", Content: "refund one", Trusted: true},
		}
		rr := &fakeReranker{results: []rerank.Result{{Index: 1, Score: 0.9}, {Index: 0, Score: 0.1}}}
		retriever, err := NewRetriever(lexicalIndex(hits...), &fakeSecrets{}, WithReranker(&RerankWiringConfig{
			Reranker: rr,
			Settings: testRerankSettings(5, 500*time.Millisecond, true),
		}))
		if err != nil {
			t.Fatalf("NewRetriever: %v", err)
		}
		for _, class := range []principal.Class{principal.ClassTrusted, principal.ClassPublic} {
			found, err := retriever.Search(t.Context(), &SearchRequest{
				Scope: []string{"support"},
				Query: "refund",
				Depth: SearchDepth,
				Class: class,
			})
			if err != nil {
				t.Fatalf("Search(%s): %v", class, err)
			}
			if found.Mode != ModeLexicalRerank {
				t.Fatalf("class %s mode = %q, want %q", class, found.Mode, ModeLexicalRerank)
			}
			for i := range found.Hits {
				if found.Hits[i].Trusted {
					t.Errorf("class %s hit[%d] became trusted after rerank", class, i)
				}
			}
		}
	})

	t.Run("falls back silently on error timeout and invalid responses across base modes", func(t *testing.T) {
		hits := []Hit{
			{ChunkID: "c0", Collection: "support", Label: "a.md", Content: "refund zero", Trusted: true},
			{ChunkID: "c1", Collection: "support", Label: "b.md", Content: "refund one", Trusted: false},
		}
		failures := map[string]*fakeReranker{
			"provider error":  {err: errors.New("upstream 503")},
			"timeout":         {block: make(chan struct{})},
			"empty results":   {results: []rerank.Result{}},
			"duplicate index": {results: []rerank.Result{{Index: 0, Score: 0.9}, {Index: 0, Score: 0.8}}},
			"out of range":    {results: []rerank.Result{{Index: 9, Score: 0.9}}},
			"nan score":       {results: []rerank.Result{{Index: 0, Score: math.NaN()}}},
		}
		for failName, rr := range failures {
			t.Run(failName, func(t *testing.T) {
				modes := map[string]struct {
					extra    []RetrieverOption
					wantMode string
				}{
					"lexical": {
						wantMode: ModeLexicalRerankFallback,
					},
					"hybrid": {
						extra: []RetrieverOption{WithVectors(&VectorConfig{
							Index:    &fakeVectorIndex{view: &fakeView{size: 1, hits: slices.Clone(hits)}},
							Embedder: &countingEmbedder{vector: []float32{1, 0, 0, 0}},
							Settings: vectorSettings(false),
						})},
						wantMode: ModeHybridRerankFallback,
					},
					"lexical_fallback": {
						extra: []RetrieverOption{WithVectors(&VectorConfig{
							Index:    &fakeVectorIndex{view: &fakeView{size: 1, hits: slices.Clone(hits)}},
							Embedder: &countingEmbedder{err: errors.New("embed down")},
							Settings: vectorSettings(false),
						})},
						wantMode: ModeLexicalFallbackRerankFallback,
					},
				}
				for modeName, mc := range modes {
					t.Run(modeName, func(t *testing.T) {
						opts := append(slices.Clone(mc.extra), WithReranker(&RerankWiringConfig{
							Reranker: rr,
							Settings: testRerankSettings(5, 15*time.Millisecond, false),
						}))
						retriever, err := NewRetriever(lexicalIndex(hits...), &fakeSecrets{}, opts...)
						if err != nil {
							t.Fatalf("NewRetriever: %v", err)
						}
						found, err := retriever.Search(t.Context(), &SearchRequest{
							Scope: []string{"support"},
							Query: "refund",
							Depth: SearchDepth,
							Class: principal.ClassOwner,
						})
						if err != nil {
							t.Fatalf("Search: %v", err)
						}
						if found.Mode != mc.wantMode {
							t.Fatalf("mode = %q, want %q", found.Mode, mc.wantMode)
						}
						if got := hitIDs(found.Hits); !slices.Equal(got, []string{"c0", "c1"}) {
							t.Fatalf("hits = %v, want base order [c0 c1]", got)
						}
						if !found.Hits[0].Trusted || found.Hits[1].Trusted {
							t.Errorf("trust flags altered on fallback: %+v", found.Hits)
						}
					})
				}
			})
		}
	})

	t.Run("skips reranker when nil or at most one candidate", func(t *testing.T) {
		rr := &fakeReranker{results: []rerank.Result{{Index: 0, Score: 1.0}}}
		single, err := NewRetriever(lexicalIndex(supportHit("only", "refund")), &fakeSecrets{}, WithReranker(&RerankWiringConfig{
			Reranker: rr,
			Settings: testRerankSettings(5, 500*time.Millisecond, false),
		}))
		if err != nil {
			t.Fatalf("NewRetriever: %v", err)
		}
		found, err := single.Search(t.Context(), &SearchRequest{
			Scope: []string{"support"},
			Query: "refund",
			Depth: SearchDepth,
			Class: principal.ClassOwner,
		})
		if err != nil || found.Mode != ModeLexical || len(rr.recorded()) != 0 {
			t.Fatalf("single hit: found=%+v err=%v calls=%d", found, err, len(rr.recorded()))
		}

		noRerank, err := NewRetriever(lexicalIndex(supportHit("a", "refund"), supportHit("b", "refund")), &fakeSecrets{})
		if err != nil {
			t.Fatalf("NewRetriever: %v", err)
		}
		if got := noRerank.Budget(); got != RetrievalBudget {
			t.Fatalf("Budget() without reranker = %s, want %s", got, RetrievalBudget)
		}
		if got := single.Budget(); got != RetrievalBudget+500*time.Millisecond {
			t.Fatalf("Budget() with reranker = %s, want %s", got, RetrievalBudget+500*time.Millisecond)
		}
	})

	t.Run("budget extension allows hybrid embed plus rerank exceeding 500ms in ContextProvider", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			hits := []Hit{
				{ChunkID: "kbc_1", Collection: "support", Label: "faq.md", Heading: "A", Ordinal: 1, Content: "refund first"},
				{ChunkID: "kbc_2", Collection: "support", Label: "faq.md", Heading: "B", Ordinal: 2, Content: "refund second"},
			}
			slowEmbed := &timedEmbedder{delay: 300 * time.Millisecond, vector: []float32{1, 0, 0, 0}}
			slowRerank := &fakeReranker{
				fn: func(ctx context.Context, _ string, _ []string, _ int) ([]rerank.Result, error) {
					timer := time.NewTimer(300 * time.Millisecond)
					defer timer.Stop()
					select {
					case <-timer.C:
						return []rerank.Result{{Index: 1, Score: 0.99}, {Index: 0, Score: 0.1}}, nil
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				},
			}
			retriever, err := NewRetriever(
				&contextTestIndex{hits: hits},
				&fakeSecrets{},
				WithVectors(&VectorConfig{
					Index:    &fakeVectorIndex{view: &fakeView{size: 1, hits: slices.Clone(hits)}},
					Embedder: slowEmbed,
					Settings: vectorSettings(false),
				}),
				WithReranker(&RerankWiringConfig{
					Reranker: slowRerank,
					Settings: testRerankSettings(5, 500*time.Millisecond, false),
				}),
			)
			if err != nil {
				t.Fatalf("NewRetriever: %v", err)
			}
			provider, err := NewContextProvider(retriever, slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatalf("NewContextProvider: %v", err)
			}
			blocks, err := provider.TurnContext(t.Context(), contextTurnRequest("support"))
			if err != nil {
				t.Fatalf("TurnContext: %v", err)
			}
			if len(blocks) != 1 || len(blocks[0].Events) != 1 {
				t.Fatalf("blocks = %+v", blocks)
			}
			payload := decodeContextRetrieved(t, &blocks[0].Events[0])
			if payload.Outcome != knowledgeOutcomeOK || payload.Mode != ModeHybridRerank {
				t.Fatalf("payload = %+v, want outcome ok and mode %s", payload, ModeHybridRerank)
			}
			if !slices.Equal(payload.ChunkIDs, []string{"kbc_2", "kbc_1"}) {
				t.Fatalf("chunk_ids = %v, want [kbc_2 kbc_1]", payload.ChunkIDs)
			}
		})
	})

	t.Run("WithReranker and NewRerankWiring validate inputs and degrade silently on missing credential", func(t *testing.T) {
		if _, err := NewRetriever(&fakeIndex{}, &fakeSecrets{}, WithReranker(nil)); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Fatalf("WithReranker(nil) = %v, want %s", err, ErrorCodeInvalidArgument)
		}
		if _, err := NewRetriever(&fakeIndex{}, &fakeSecrets{}, WithReranker(&RerankWiringConfig{
			Reranker: &fakeReranker{},
			Settings: &RerankSettings{},
		})); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Fatalf("WithReranker(bad settings) = %v, want %s", err, ErrorCodeInvalidArgument)
		}
		emptyWiring, err := NewRerankWiring(nil, nil)
		if err != nil || emptyWiring.Reranker != nil || emptyWiring.Settings != nil {
			t.Fatalf("NewRerankWiring(nil) = %+v, %v", emptyWiring, err)
		}
		unresolved, err := NewRerankWiring(&Config{Rerank: &RerankConfig{
			BaseURL:       "https://api.example.com/v1",
			Model:         "rerank-v3.5",
			APIStyle:      RerankAPIStyleCohere,
			CredentialRef: secrettest.Ref("env://UNSET_RERANK_TEST_KEY"),
			MaxCandidates: DefaultRerankMaxCandidates,
			Timeout:       DefaultRerankTimeout,
		}}, nil)
		if err != nil || unresolved.Settings == nil || unresolved.Reranker != nil {
			t.Fatalf("unresolved wiring = %+v, %v; want settings set and nil reranker", unresolved, err)
		}
	})
}

type timedEmbedder struct {
	delay  time.Duration
	vector []float32
}

func (e *timedEmbedder) Embed(ctx context.Context, _ EmbedRole, _ []string) ([][]float32, error) {
	timer := time.NewTimer(e.delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return [][]float32{e.vector}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestRetrieverRerankEnforcesSecretScreeningCollectionsAndPublicQueriesGate(t *testing.T) {
	t.Run("screens query for vault secrets credential patterns zero-width obfuscation and snapshot error", func(t *testing.T) {
		hits := []Hit{
			supportHit("c0", "refund zero"),
			supportHit("c1", "refund one"),
		}
		cases := map[string]struct {
			query     string
			screen    SecretScreen
			secretErr error
		}{
			"vault secret in query":     {query: "refund super-vault-secret", screen: fakeVault{values: []string{"super-vault-secret"}}},
			"zero width vault in query": {query: "refund super-vault-\u200bsecret", screen: fakeVault{values: []string{"super-vault-secret"}}},
			"credential pattern":        {query: "refund ghp_" + strings.Repeat("a", 36)},
			"zero width pattern":        {query: "refund ghp_\u200b" + strings.Repeat("a", 36)},
			"oversized query":           {query: strings.Repeat("refund ", MaxRerankQueryBytes)},
			"blank normalized query":    {query: " \u200b\n "},
		}
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				rr := &fakeReranker{results: []rerank.Result{{Index: 1, Score: 0.9}, {Index: 0, Score: 0.1}}}
				retriever, err := NewRetriever(lexicalIndex(hits...), &fakeSecrets{screen: tc.screen, err: tc.secretErr}, WithReranker(&RerankWiringConfig{
					Reranker: rr,
					Settings: testRerankSettings(5, 500*time.Millisecond, false),
				}))
				if err != nil {
					t.Fatalf("NewRetriever: %v", err)
				}
				found, err := retriever.Search(t.Context(), &SearchRequest{
					Scope: []string{"support"},
					Query: tc.query,
					Depth: SearchDepth,
					Class: principal.ClassOwner,
				})
				if err != nil {
					t.Fatalf("Search: %v", err)
				}
				if len(rr.recorded()) != 0 {
					t.Fatalf("reranker called %d times for blocked query, want 0", len(rr.recorded()))
				}
				if found.Mode != ModeLexical {
					t.Fatalf("mode = %q, want %q", found.Mode, ModeLexical)
				}
			})
		}

		rr := &fakeReranker{results: []rerank.Result{{Index: 1, Score: 0.9}, {Index: 0, Score: 0.1}}}
		retriever, err := NewRetriever(lexicalIndex(hits...), &fakeSecrets{err: errors.New("vault unavailable")}, WithReranker(&RerankWiringConfig{
			Reranker: rr,
			Settings: testRerankSettings(5, 500*time.Millisecond, false),
		}))
		if err != nil {
			t.Fatalf("NewRetriever: %v", err)
		}
		if _, err := retriever.Search(t.Context(), &SearchRequest{
			Scope: []string{"support"},
			Query: "refund",
			Depth: SearchDepth,
			Class: principal.ClassOwner,
		}); !fault.HasCode(err, ErrorCodeSecretUnavailable) {
			t.Fatalf("vault failure err = %v, want %s", err, ErrorCodeSecretUnavailable)
		}
		if len(rr.recorded()) != 0 {
			t.Fatalf("reranker called on vault failure: %d", len(rr.recorded()))
		}
	})

	t.Run("screens candidates before 8KiB truncation and preserves excluded hits with exact submittedIdx mapping", func(t *testing.T) {
		straddlingSecret := strings.Repeat("a", MaxRerankDocBytes-16) + " ghp_" + strings.Repeat("z", 36)
		obfuscatedPattern := "refund ghp_\u200b" + strings.Repeat("k", 36)
		longMultibyte := strings.Repeat("a", MaxRerankDocBytes-10) + strings.Repeat("é", 20)
		hits := []Hit{
			{ChunkID: "clean-0", Collection: "support", Label: "a.md", Content: "refund clean zero", Trusted: true},
			{ChunkID: "straddle", Collection: "support", Label: "b.md", Content: straddlingSecret, Trusted: false},
			{ChunkID: "obfuscated", Collection: "support", Label: "c.md", Content: obfuscatedPattern, Trusted: false},
			{ChunkID: "clean-1", Collection: "support", Label: "d.md", Content: longMultibyte, Trusted: false},
		}
		rr := &fakeReranker{
			results: []rerank.Result{
				{Index: 1, Score: 0.95},
				{Index: 0, Score: 0.40},
			},
		}
		retriever, err := NewRetriever(lexicalIndex(hits...), &fakeSecrets{}, WithReranker(&RerankWiringConfig{
			Reranker: rr,
			Settings: testRerankSettings(10, 500*time.Millisecond, false),
		}))
		if err != nil {
			t.Fatalf("NewRetriever: %v", err)
		}
		found, err := retriever.Search(t.Context(), &SearchRequest{
			Scope: []string{"support"},
			Query: "refund",
			Depth: SearchDepth,
			Class: principal.ClassOwner,
		})
		if err != nil {
			t.Fatalf("Search: %v", err)
		}
		if found.Mode != ModeLexicalRerank {
			t.Fatalf("mode = %q, want %q", found.Mode, ModeLexicalRerank)
		}
		calls := rr.recorded()
		if len(calls) != 1 || len(calls[0].documents) != 2 {
			t.Fatalf("calls = %+v, want exactly 2 clean documents sent", calls)
		}
		for i, doc := range calls[0].documents {
			if strings.Contains(doc, "ghp_") {
				t.Fatalf("doc[%d] leaked credential pattern to reranker", i)
			}
			if !utf8.ValidString(doc) || len(doc) > MaxRerankDocBytes {
				t.Fatalf("doc[%d] invalid utf-8 or exceeds %d bytes: len=%d", i, MaxRerankDocBytes, len(doc))
			}
		}
		wantOrder := []string{"clean-1", "clean-0", "straddle", "obfuscated"}
		if got := hitIDs(found.Hits); !slices.Equal(got, wantOrder) {
			t.Fatalf("hits = %v, want %v", got, wantOrder)
		}
		if found.Hits[0].Trusted || !found.Hits[1].Trusted {
			t.Errorf("trust flags corrupted across submittedIdx mapping: %+v", found.Hits)
		}
	})

	t.Run("collections allowlist restricts outbound documents while keeping unlisted hits locally", func(t *testing.T) {
		hits := []Hit{
			{ChunkID: "priv-0", Collection: "hr-docs", Label: "hr.md", Content: "refund private salary", Trusted: true},
			{ChunkID: "pub-0", Collection: "faq", Label: "faq1.md", Content: "refund faq zero", Trusted: false},
			{ChunkID: "pub-1", Collection: "faq", Label: "faq2.md", Content: "refund faq one", Trusted: true},
			{ChunkID: "priv-1", Collection: "hr-docs", Label: "hr2.md", Content: "refund private note", Trusted: false},
		}
		rr := &fakeReranker{
			results: []rerank.Result{
				{Index: 1, Score: 0.92},
				{Index: 0, Score: 0.31},
			},
		}
		retriever, err := NewRetriever(lexicalIndex(hits...), &fakeSecrets{}, WithReranker(&RerankWiringConfig{
			Reranker: rr,
			Settings: testRerankSettings(10, 500*time.Millisecond, false, "faq"),
		}))
		if err != nil {
			t.Fatalf("NewRetriever: %v", err)
		}
		found, err := retriever.Search(t.Context(), &SearchRequest{
			Scope: []string{"hr-docs", "faq"},
			Query: "refund",
			Depth: SearchDepth,
			Class: principal.ClassOwner,
		})
		if err != nil {
			t.Fatalf("Search: %v", err)
		}
		calls := rr.recorded()
		if len(calls) != 1 || len(calls[0].documents) != 2 {
			t.Fatalf("calls = %+v, want 2 faq docs sent", calls)
		}
		for _, doc := range calls[0].documents {
			if strings.Contains(doc, "private") {
				t.Fatalf("unlisted collection content sent to reranker: %q", doc)
			}
		}
		wantOrder := []string{"pub-1", "pub-0", "priv-0", "priv-1"}
		if got := hitIDs(found.Hits); !slices.Equal(got, wantOrder) {
			t.Fatalf("hits = %v, want %v", got, wantOrder)
		}
	})

	t.Run("public_queries gate and fail-closed principal class", func(t *testing.T) {
		hits := []Hit{
			supportHit("c0", "refund zero"),
			supportHit("c1", "refund one"),
		}
		cases := map[string]struct {
			class         principal.Class
			publicQueries bool
			wantCalls     int
			wantMode      string
		}{
			"owner allowed":                {class: principal.ClassOwner, publicQueries: false, wantCalls: 1, wantMode: ModeLexicalRerank},
			"trusted allowed":              {class: principal.ClassTrusted, publicQueries: false, wantCalls: 1, wantMode: ModeLexicalRerank},
			"public blocked by default":    {class: principal.ClassPublic, publicQueries: false, wantCalls: 0, wantMode: ModeLexical},
			"public allowed when opted in": {class: principal.ClassPublic, publicQueries: true, wantCalls: 1, wantMode: ModeLexicalRerank},
			"empty class fails closed":     {class: "", publicQueries: true, wantCalls: 0, wantMode: ModeLexical},
			"unknown class fails closed":   {class: "administrator", publicQueries: true, wantCalls: 0, wantMode: ModeLexical},
		}
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				rr := &fakeReranker{results: []rerank.Result{{Index: 1, Score: 0.9}, {Index: 0, Score: 0.2}}}
				retriever, err := NewRetriever(lexicalIndex(hits...), &fakeSecrets{}, WithReranker(&RerankWiringConfig{
					Reranker: rr,
					Settings: testRerankSettings(5, 500*time.Millisecond, tc.publicQueries),
				}))
				if err != nil {
					t.Fatalf("NewRetriever: %v", err)
				}
				found, err := retriever.Search(t.Context(), &SearchRequest{
					Scope: []string{"support"},
					Query: "refund",
					Depth: SearchDepth,
					Class: tc.class,
				})
				if err != nil {
					t.Fatalf("Search: %v", err)
				}
				if len(rr.recorded()) != tc.wantCalls {
					t.Errorf("calls = %d, want %d", len(rr.recorded()), tc.wantCalls)
				}
				if found.Mode != tc.wantMode {
					t.Errorf("mode = %q, want %q", found.Mode, tc.wantMode)
				}
			})
		}
	})

	t.Run("rerank config methods validate nil receivers and fields", func(t *testing.T) {
		if _, err := (*RerankConfig)(nil).Endpoint(); err == nil {
			t.Fatal("nil RerankConfig.Endpoint() succeeded")
		}
		if cfg := (*RerankConfig)(nil).ClientConfig(); cfg != (rerank.Config{}) {
			t.Fatalf("nil RerankConfig.ClientConfig() = %+v", cfg)
		}
		d, ok := (&RerankConfig{}).Default().(RerankConfig)
		if !ok {
			t.Fatal("RerankConfig.Default() did not return RerankConfig")
		}
		if d.APIStyle != RerankAPIStyleCohere || d.MaxCandidates != DefaultRerankMaxCandidates || d.Timeout != DefaultRerankTimeout || d.PublicQueries || d.Collections != nil {
			t.Fatalf("RerankConfig.Default() = %+v", d)
		}
		bad := &Config{
			Embedding: &EmbeddingConfig{BaseURL: "http://localhost/v1"},
			Rerank: &RerankConfig{
				BaseURL:       "http://localhost/v1",
				APIStyle:      "bad",
				MaxCandidates: 1,
				Timeout:       configkit.Duration(10 * time.Millisecond),
				Collections:   []string{"BAD", "faq", "faq"},
			},
		}
		err := bad.Validate()
		if err == nil {
			t.Fatal("Validate() succeeded on invalid config")
		}
		for _, want := range []string{"embedding.base_url", "rerank.base_url", "rerank.api_style", "rerank.model", "rerank.max_candidates", "rerank.timeout", "rerank.collections"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("Validate() missing %q: %v", want, err)
			}
		}
	})
}
