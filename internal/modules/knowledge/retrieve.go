package knowledge

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/textsearch"
)

const (
	SearchDepth = 50

	MaxQueryTerms  = 16
	MaxFinalTerms  = 8
	MaxCountSum    = 30000
	MinTermCap     = 1000
	TermCapPercent = 10
	MaxTermRunes   = 64
	MaxQueryRunes  = 500

	countParallelism = 4
)

type Hit struct {
	ChunkID     string
	SourceID    string
	Collection  string
	URI         string
	Label       string
	Heading     string
	Ordinal     int
	TotalChunks int
	IngestedAt  string
	Content     string
	Score       float64
	Trusted     bool
}

type OutlineHit struct {
	ChunkID     string
	SourceID    string
	Collection  string
	URI         string
	Label       string
	Heading     string
	Ordinal     int
	TotalChunks int
	Bytes       int
	IngestedAt  string
	Trusted     bool
}

type DocumentExclusion func(ctx context.Context, collection, uri, label string) (bool, error)

type Index interface {
	ScopeChunks(ctx context.Context, collections []string) (int, error)
	TermFrequency(ctx context.Context, collections []string, term string, limit int) (int, error)
	Search(ctx context.Context, collections []string, terms []string, depth int) ([]Hit, error)
	ReadNeighbors(ctx context.Context, collections []string, chunkID string, before, after int) ([]Hit, error)
}

type FilteredIndex interface {
	SearchFiltered(ctx context.Context, collections []string, labelPrefix string, terms []string, depth int) ([]Hit, error)
	ReadSourceRange(ctx context.Context, collection, label string, startOrdinal, limit int) ([]Hit, error)
}

type StructuredIndex interface {
	ReadSourceRangeFiltered(ctx context.Context, collection, label string, startOrdinal, limit int, heading string) ([]Hit, error)
	ReadSourceOutline(ctx context.Context, collection, label string, startOrdinal, limit int, heading string) ([]OutlineHit, error)
}

type VectorConfig struct {
	Index    VectorIndex
	Embedder Embedder
	Settings *EmbeddingSettings
	Logger   *slog.Logger
}

type RetrieverOption func(*Retriever) error

func WithVectors(cfg *VectorConfig) RetrieverOption {
	return func(r *Retriever) error {
		if cfg == nil || cfg.Index == nil || cfg.Embedder == nil || cfg.Settings == nil || !cfg.Settings.valid() {
			return Errorf(ErrorCodeInvalidArgument, "vector retrieval needs an index, an embedder and valid settings")
		}
		logger := cfg.Logger
		if logger == nil {
			logger = slog.Default()
		}
		r.vectors = &vectorPath{index: cfg.Index, embedder: cfg.Embedder, settings: cfg.Settings, timeout: QueryEmbedTimeout, logger: logger}
		return nil
	}
}

func WithEmbedTimeout(timeout time.Duration) RetrieverOption {
	return func(r *Retriever) error {
		if r.vectors == nil || timeout <= 0 {
			return Errorf(ErrorCodeInvalidArgument, "an embed timeout needs vector retrieval and a positive duration")
		}
		r.vectors.timeout = timeout
		return nil
	}
}

func WithReranker(cfg *RerankWiringConfig) RetrieverOption {
	return func(r *Retriever) error {
		if cfg == nil || cfg.Reranker == nil || cfg.Settings == nil || !cfg.Settings.valid() {
			return Errorf(ErrorCodeInvalidArgument, "reranking needs a reranker and valid settings")
		}
		settings := *cfg.Settings
		settings.Collections = slices.Clone(cfg.Settings.Collections)
		r.rerank = &rerankPath{reranker: cfg.Reranker, settings: &settings}
		return nil
	}
}

func WithDocumentExclusion(fn DocumentExclusion) RetrieverOption {
	return func(r *Retriever) error {
		r.excluded = fn
		return nil
	}
}

type Retriever struct {
	index    Index
	secrets  SecretSource
	vectors  *vectorPath
	rerank   *rerankPath
	excluded DocumentExclusion
}

func (r *Retriever) Budget() time.Duration {
	if r == nil || r.rerank == nil {
		return RetrievalBudget
	}
	return RetrievalBudget + min(r.rerank.settings.Timeout, time.Duration(MaxRerankTimeout))
}

func NewRetriever(index Index, secrets SecretSource, opts ...RetrieverOption) (*Retriever, error) {
	if index == nil || secrets == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "index and secrets are required")
	}
	retriever := &Retriever{index: index, secrets: secrets}
	for _, opt := range opts {
		if err := opt(retriever); err != nil {
			return nil, err
		}
	}
	return retriever, nil
}

type SearchRequest struct {
	Scope                     []string
	Query                     string
	LabelPrefix               string
	Depth                     int
	Class                     principal.Class
	DropConversationalFillers bool
}

type Retrieval struct {
	Hits        []Hit
	Mode        string
	ScopeChunks int
}

func (r *Retriever) Search(ctx context.Context, request *SearchRequest) (Retrieval, error) {
	if request == nil {
		return Retrieval{}, Errorf(ErrorCodeInvalidArgument, "search request must not be nil")
	}
	collections, err := validScope(request.Scope)
	if err != nil {
		return Retrieval{}, err
	}
	if request.Depth <= 0 || request.Depth > SearchDepth {
		return Retrieval{}, Errorf(ErrorCodeInvalidArgument, "depth must be between 1 and %d", SearchDepth)
	}
	vault := &vaultSnapshot{source: r.secrets}
	var lexical []Hit
	var scopeChunks int
	group, groupCtx := errgroup.WithContext(ctx)
	group.Go(func() error {
		terms := QueryTerms(request.Query)
		if request.DropConversationalFillers {
			terms = textsearch.MeaningfulTokens(terms)
		}
		found, chunks, err := r.lexicalHits(groupCtx, collections, request.LabelPrefix, terms)
		lexical = found
		scopeChunks = chunks
		return err
	})
	semantic, mode := r.vectors.search(groupCtx, collections, request, vault)
	if err := group.Wait(); err != nil {
		return Retrieval{}, err
	}
	hits := lexical
	if mode == ModeHybrid {
		hits = Fuse(lexical, semantic)
	}
	screened, err := r.screen(ctx, hits, collections, request.LabelPrefix, vault)
	if err != nil {
		return Retrieval{}, err
	}
	if request.Class != principal.ClassOwner {
		for i := range screened {
			screened[i].Trusted = false
		}
	}
	screened, mode = r.rerank.rerank(ctx, request, screened, mode, vault)
	return Retrieval{Hits: screened[:min(len(screened), request.Depth)], Mode: mode, ScopeChunks: scopeChunks}, nil
}

type ReadRequest struct {
	Scope   []string
	ChunkID string
	Before  int
	After   int
	Class   principal.Class
}

func (r *Retriever) ReadNeighbors(ctx context.Context, request *ReadRequest) ([]Hit, error) {
	if request == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "read request must not be nil")
	}
	collections, err := validScope(request.Scope)
	if err != nil {
		return nil, err
	}
	if request.ChunkID == "" || len(request.ChunkID) > MaxReadChunkIDBytes {
		return nil, Errorf(ErrorCodeInvalidArgument, "chunk id must be between 1 and %d bytes", MaxReadChunkIDBytes)
	}
	if request.Before < 0 || request.Before > MaxReadWindow || request.After < 0 || request.After > MaxReadWindow {
		return nil, Errorf(ErrorCodeInvalidArgument, "neighbor window must be between 0 and %d", MaxReadWindow)
	}
	hits, err := r.index.ReadNeighbors(ctx, collections, request.ChunkID, request.Before, request.After)
	if err != nil {
		return nil, err
	}
	screened, err := r.screen(ctx, hits, collections, "", &vaultSnapshot{source: r.secrets})
	if err != nil {
		return nil, err
	}
	if request.Class != principal.ClassOwner {
		for i := range screened {
			screened[i].Trusted = false
		}
	}
	return screened, nil
}

type ReadRangeRequest struct {
	Scope        []string
	Collection   string
	Label        string
	StartOrdinal int
	Limit        int
	Heading      string
	Class        principal.Class
}

type ReadOutlineRequest struct {
	Scope        []string
	Collection   string
	Label        string
	StartOrdinal int
	Limit        int
	Heading      string
	Class        principal.Class
}

func (r *Retriever) ReadSourceRange(ctx context.Context, request *ReadRangeRequest) ([]Hit, error) {
	if request == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "read range request must not be nil")
	}
	collections, err := validScope(request.Scope)
	if err != nil {
		return nil, err
	}
	if err := requireCollection(request.Collection); err != nil {
		return nil, err
	}
	if request.Label == "" || len(request.Label) > MaxReadLabelBytes {
		return nil, Errorf(ErrorCodeInvalidArgument, "label must be between 1 and %d bytes", MaxReadLabelBytes)
	}
	if request.StartOrdinal < 0 || request.StartOrdinal > MaxReadStartOrdinal {
		return nil, Errorf(ErrorCodeInvalidArgument, "start_ordinal must be between 0 and %d", MaxReadStartOrdinal)
	}
	if request.Limit <= 0 || request.Limit > MaxReadRangeLimit {
		return nil, Errorf(ErrorCodeInvalidArgument, "limit must be between 1 and %d", MaxReadRangeLimit)
	}
	if !slices.Contains(collections, request.Collection) {
		return []Hit{}, nil
	}
	var hits []Hit
	if request.Heading != "" {
		si, ok := r.index.(StructuredIndex)
		if !ok {
			return nil, Errorf(ErrorCodeUnavailable, "knowledge heading filter is not available")
		}
		hits, err = si.ReadSourceRangeFiltered(ctx, request.Collection, request.Label, request.StartOrdinal, request.Limit, request.Heading)
	} else {
		fi, ok := r.index.(FilteredIndex)
		if !ok {
			return nil, Errorf(ErrorCodeUnavailable, "knowledge range read is not available")
		}
		hits, err = fi.ReadSourceRange(ctx, request.Collection, request.Label, request.StartOrdinal, request.Limit)
	}
	if err != nil {
		return nil, err
	}
	screened, err := r.screen(ctx, hits, []string{request.Collection}, "", &vaultSnapshot{source: r.secrets})
	if err != nil {
		return nil, err
	}
	if request.Class != principal.ClassOwner {
		for i := range screened {
			screened[i].Trusted = false
		}
	}
	return screened, nil
}

func (r *Retriever) ReadSourceOutline(ctx context.Context, request *ReadOutlineRequest) ([]OutlineHit, error) {
	if request == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "read outline request must not be nil")
	}
	collections, err := validScope(request.Scope)
	if err != nil {
		return nil, err
	}
	if err := requireCollection(request.Collection); err != nil {
		return nil, err
	}
	if request.Label == "" || len(request.Label) > MaxReadLabelBytes {
		return nil, Errorf(ErrorCodeInvalidArgument, "label must be between 1 and %d bytes", MaxReadLabelBytes)
	}
	if request.StartOrdinal < 0 || request.StartOrdinal > MaxReadStartOrdinal {
		return nil, Errorf(ErrorCodeInvalidArgument, "start_ordinal must be between 0 and %d", MaxReadStartOrdinal)
	}
	if request.Limit < 0 || request.Limit > MaxReadRangeLimit {
		return nil, Errorf(ErrorCodeInvalidArgument, "limit must be between 0 and %d", MaxReadRangeLimit)
	}
	if !slices.Contains(collections, request.Collection) {
		return []OutlineHit{}, nil
	}
	si, ok := r.index.(StructuredIndex)
	if !ok {
		return nil, Errorf(ErrorCodeUnavailable, "knowledge outline read is not available")
	}
	entries, err := si.ReadSourceOutline(ctx, request.Collection, request.Label, request.StartOrdinal, request.Limit, request.Heading)
	if err != nil {
		return nil, err
	}
	screened, err := r.screenOutline(ctx, entries, []string{request.Collection}, &vaultSnapshot{source: r.secrets})
	if err != nil {
		return nil, err
	}
	if request.Class != principal.ClassOwner {
		for i := range screened {
			screened[i].Trusted = false
		}
	}
	return screened, nil
}

func (r *Retriever) screenOutline(ctx context.Context, entries []OutlineHit, collections []string, snapshot *vaultSnapshot) ([]OutlineHit, error) {
	if len(entries) == 0 {
		return []OutlineHit{}, nil
	}
	vault, err := snapshot.get(ctx)
	if err != nil {
		return nil, Errorf(ErrorCodeSecretUnavailable, "a configured secret reference could not be resolved")
	}
	kept := make([]OutlineHit, 0, len(entries))
	for i := range entries {
		entry := &entries[i]
		if !slices.Contains(collections, entry.Collection) {
			continue
		}
		if r.excluded != nil {
			excluded, eErr := r.excluded(ctx, entry.Collection, entry.URI, entry.Label)
			if eErr != nil || excluded {
				continue
			}
		}
		if vault != nil && vault.Contains(entry.Label+"\n"+entry.Heading) {
			continue
		}
		kept = append(kept, *entry)
	}
	return kept, nil
}

func (r *Retriever) lexicalHits(ctx context.Context, collections []string, labelPrefix string, terms []string) ([]Hit, int, error) {
	if len(terms) == 0 {
		return nil, 0, nil
	}
	chosen, chunks, err := r.chooseTerms(ctx, collections, terms)
	if err != nil || len(chosen) == 0 {
		return nil, chunks, err
	}
	if labelPrefix != "" {
		if fi, ok := r.index.(FilteredIndex); ok {
			hits, err := fi.SearchFiltered(ctx, collections, labelPrefix, chosen, SearchDepth)
			return hits, chunks, err
		}
	}
	hits, err := r.index.Search(ctx, collections, chosen, SearchDepth)
	return hits, chunks, err
}

type vaultSnapshot struct {
	source SecretSource
	once   sync.Once
	screen SecretScreen
	err    error
}

func (v *vaultSnapshot) get(ctx context.Context) (SecretScreen, error) {
	v.once.Do(func() { v.screen, v.err = v.source.Snapshot(ctx) })
	return v.screen, v.err
}

func validScope(scope []string) ([]string, error) {
	collections := make([]string, 0, len(scope))
	for _, collection := range scope {
		if err := requireCollection(collection); err != nil {
			return nil, err
		}
		if !slices.Contains(collections, collection) {
			collections = append(collections, collection)
		}
	}
	if len(collections) == 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "scope must list at least one collection")
	}
	return collections, nil
}

func QueryTerms(query string) []string {
	if utf8.RuneCountInString(query) > MaxQueryRunes {
		query = string([]rune(query)[:MaxQueryRunes])
	}
	fields := strings.FieldsFunc(Normalize(query, FormatText), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
	})
	terms := make([]string, 0, len(fields))
	for _, field := range fields {
		term := strings.ToLower(field)
		if utf8.RuneCountInString(term) > MaxTermRunes || slices.Contains(terms, term) {
			continue
		}
		terms = append(terms, term)
	}
	terms = textsearch.FilterStopwords(terms)
	if len(terms) > MaxQueryTerms {
		terms = terms[:MaxQueryTerms]
	}
	return terms
}

type termCount struct {
	term  string
	count int
}

func (r *Retriever) chooseTerms(ctx context.Context, collections, terms []string) (chosen []string, scopeChunks int, err error) {
	chunks, err := r.index.ScopeChunks(ctx, collections)
	if err != nil {
		return nil, 0, err
	}
	threshold := max(chunks*TermCapPercent/100, MinTermCap)
	frequencies := make([]int, len(terms))
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(countParallelism)
	for i, term := range terms {
		group.Go(func() error {
			count, err := r.index.TermFrequency(groupCtx, collections, term, threshold+1)
			frequencies[i] = count
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, chunks, err
	}
	counted := make([]termCount, 0, len(terms))
	for i, term := range terms {
		if frequencies[i] == 0 || frequencies[i] > threshold {
			continue
		}
		counted = append(counted, termCount{term: term, count: frequencies[i]})
	}
	slices.SortFunc(counted, func(a, b termCount) int {
		return cmp.Or(cmp.Compare(a.count, b.count), cmp.Compare(a.term, b.term))
	})
	chosen = make([]string, 0, MaxFinalTerms)
	sum := 0
	for _, entry := range counted {
		if len(chosen) == MaxFinalTerms || (len(chosen) > 0 && sum+entry.count > MaxCountSum) {
			break
		}
		chosen = append(chosen, entry.term)
		sum += entry.count
	}
	return chosen, chunks, nil
}

func (r *Retriever) screen(ctx context.Context, hits []Hit, collections []string, labelPrefix string, snapshot *vaultSnapshot) ([]Hit, error) {
	if len(hits) == 0 {
		return nil, nil
	}
	vault, err := snapshot.get(ctx)
	if err != nil {
		return nil, Errorf(ErrorCodeSecretUnavailable, "a configured secret reference could not be resolved")
	}
	kept := make([]Hit, 0, len(hits))
	for i := range hits {
		hit := &hits[i]
		if !slices.Contains(collections, hit.Collection) {
			continue
		}
		if r.excluded != nil {
			excluded, eErr := r.excluded(ctx, hit.Collection, hit.URI, hit.Label)
			if eErr != nil || excluded {
				continue
			}
		}
		if labelPrefix != "" && !hasLabelPrefix(hit.Label, labelPrefix) {
			continue
		}
		if vault != nil && vault.Contains(hit.Label+"\n"+hit.Heading+"\n"+hit.Content) {
			continue
		}
		kept = append(kept, *hit)
	}
	return kept, nil
}
