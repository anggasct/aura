package knowledge

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/rerank"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	ModeHybridRerank                  = "hybrid_rerank"
	ModeLexicalRerank                 = "lexical_rerank"
	ModeLexicalFallbackRerank         = "lexical_fallback_rerank"
	ModeHybridRerankFallback          = "hybrid_rerank_fallback"
	ModeLexicalRerankFallback         = "lexical_rerank_fallback"
	ModeLexicalFallbackRerankFallback = "lexical_fallback_rerank_fallback"

	MaxRerankQueryBytes = 16 << 10
	MaxRerankDocBytes   = 8 << 10
)

type Reranker interface {
	Rerank(ctx context.Context, query string, documents []string, topN int) ([]rerank.Result, error)
}

type RerankSettings struct {
	Destination   string
	Loopback      bool
	Model         string
	APIStyle      string
	MaxCandidates int
	Timeout       time.Duration
	PublicQueries bool
	Collections   []string
}

func (s *RerankSettings) valid() bool {
	if s.Destination == "" || s.MaxCandidates < 1 || s.MaxCandidates > MaxRerankMaxCandidates {
		return false
	}
	if s.Timeout <= 0 || s.Timeout > time.Duration(MaxRerankTimeout) {
		return false
	}
	switch s.APIStyle {
	case RerankAPIStyleCohere, RerankAPIStyleVoyage, RerankAPIStyleTEI:
		return true
	default:
		return false
	}
}

type RerankWiringConfig struct {
	Reranker Reranker
	Settings *RerankSettings
}

type RerankWiring struct {
	Settings *RerankSettings
	Reranker Reranker
}

type clientReranker struct {
	client *rerank.Client
}

func (r *clientReranker) Rerank(ctx context.Context, query string, documents []string, topN int) ([]rerank.Result, error) {
	return r.client.Rerank(ctx, query, documents, topN)
}

func ResolveRerankCredential(ref secret.Ref) (string, bool) {
	return rerank.ResolveCredential(ref)
}

func NewRerankWiring(cfg *Config, resolver egress.Resolver) (RerankWiring, error) {
	if cfg == nil || cfg.Rerank == nil {
		return RerankWiring{}, nil
	}
	rerankConfig := cfg.Rerank
	endpoint, err := rerankConfig.Endpoint()
	if err != nil {
		return RerankWiring{}, err
	}
	wiring := RerankWiring{Settings: &RerankSettings{
		Destination:   endpoint.Authority(),
		Loopback:      endpoint.Loopback,
		Model:         rerankConfig.Model,
		APIStyle:      rerankConfig.APIStyle,
		MaxCandidates: rerankConfig.MaxCandidates,
		Timeout:       time.Duration(rerankConfig.Timeout),
		PublicQueries: rerankConfig.PublicQueries,
		Collections:   slices.Clone(rerankConfig.Collections),
	}}
	credential, resolved := ResolveRerankCredential(rerankConfig.CredentialRef)
	if !resolved {
		return wiring, nil
	}
	clientCfg := rerankConfig.ClientConfig()
	client, err := rerank.New(&clientCfg, credential, resolver)
	if err != nil {
		return RerankWiring{}, err
	}
	wiring.Reranker = &clientReranker{client: client}
	return wiring, nil
}

type rerankPath struct {
	reranker Reranker
	settings *RerankSettings
}

func (p *rerankPath) allows(class principal.Class) bool {
	switch class {
	case principal.ClassOwner, principal.ClassTrusted:
		return true
	case principal.ClassPublic:
		return p.settings.PublicQueries
	default:
		return false
	}
}

func (p *rerankPath) rerank(ctx context.Context, request *SearchRequest, screened []Hit, baseMode string, vault *vaultSnapshot) (hits []Hit, mode string) {
	if p == nil || len(screened) <= 1 || !p.allows(request.Class) {
		return screened, baseMode
	}
	query := Normalize(request.Query, FormatText)
	if strings.TrimSpace(query) == "" || len(query) > MaxRerankQueryBytes {
		return screened, baseMode
	}
	screen, err := vault.get(ctx)
	if err != nil || screenText(query, screen) != nil {
		return screened, baseMode
	}
	windowLen := min(len(screened), p.settings.MaxCandidates)
	docs := make([]string, 0, windowLen)
	submittedIdx := make([]int, 0, windowLen)
	excludedIdx := make([]int, 0)
	for i := range windowLen {
		hit := &screened[i]
		if len(p.settings.Collections) > 0 && !slices.Contains(p.settings.Collections, hit.Collection) {
			excludedIdx = append(excludedIdx, i)
			continue
		}
		fullNormalized := Normalize(rerankHitText(hit), FormatText)
		if strings.TrimSpace(fullNormalized) == "" {
			excludedIdx = append(excludedIdx, i)
			continue
		}
		if screenText(fullNormalized, screen) != nil {
			excludedIdx = append(excludedIdx, i)
			continue
		}
		doc := truncateUTF8(fullNormalized, MaxRerankDocBytes)
		if strings.TrimSpace(doc) == "" {
			excludedIdx = append(excludedIdx, i)
			continue
		}
		docs = append(docs, doc)
		submittedIdx = append(submittedIdx, i)
	}
	if len(docs) < 2 {
		return screened, baseMode
	}
	rerankCtx, cancel := context.WithTimeout(ctx, p.settings.Timeout)
	defer cancel()
	results, err := p.reranker.Rerank(rerankCtx, query, docs, len(docs))
	if err != nil || !validRerankResults(results, len(docs)) {
		return screened, rerankFallbackMode(baseMode)
	}
	reordered := make([]Hit, 0, len(screened))
	returned := make([]bool, len(docs))
	for _, res := range results {
		returned[res.Index] = true
		hit := screened[submittedIdx[res.Index]]
		hit.Score = res.Score
		reordered = append(reordered, hit)
	}
	for j, idx := range submittedIdx {
		if !returned[j] {
			reordered = append(reordered, screened[idx])
		}
	}
	for _, idx := range excludedIdx {
		reordered = append(reordered, screened[idx])
	}
	reordered = append(reordered, screened[windowLen:]...)
	return reordered, rerankSuccessMode(baseMode)
}

func validRerankResults(results []rerank.Result, docCount int) bool {
	if len(results) == 0 {
		return false
	}
	seen := make([]bool, docCount)
	for _, res := range results {
		if res.Index < 0 || res.Index >= docCount || seen[res.Index] {
			return false
		}
		if math.IsNaN(res.Score) || math.IsInf(res.Score, 0) {
			return false
		}
		seen[res.Index] = true
	}
	return true
}

func rerankHitText(hit *Hit) string {
	parts := make([]string, 0, 3)
	for _, part := range []string{hit.Label, hit.Heading, hit.Content} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "\n")
}

func truncateUTF8(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

func rerankSuccessMode(baseMode string) string {
	switch baseMode {
	case ModeHybrid:
		return ModeHybridRerank
	case ModeLexicalFallback:
		return ModeLexicalFallbackRerank
	default:
		return ModeLexicalRerank
	}
}

func rerankFallbackMode(baseMode string) string {
	switch baseMode {
	case ModeHybrid:
		return ModeHybridRerankFallback
	case ModeLexicalFallback:
		return ModeLexicalFallbackRerankFallback
	default:
		return ModeLexicalRerankFallback
	}
}
