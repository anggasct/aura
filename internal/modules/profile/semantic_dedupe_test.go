package profile

import (
	stdcontext "context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/embedding"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type scriptedEmbedder struct {
	mu      sync.Mutex
	vectors map[string][]float32
	roles   []embedding.Role
	texts   []string
	err     error
}

func (e *scriptedEmbedder) Embed(_ stdcontext.Context, role embedding.Role, texts []string) ([][]float32, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.roles = append(e.roles, role)
	e.texts = append(e.texts, texts...)
	if e.err != nil {
		return nil, e.err
	}
	out := make([][]float32, 0, len(texts))
	for _, text := range texts {
		vec, ok := e.vectors[text]
		if !ok {
			vec = []float32{0, 1, 0, 0}
		}
		out = append(out, vec)
	}
	return out, nil
}

func (e *scriptedEmbedder) callCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.roles)
}

func TestProposeFactSemanticDedupeAndGuards(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	setup := func(t *testing.T, emb *scriptedEmbedder, scanner SecretScanner) (*SQLiteStore, *Service) {
		t.Helper()
		_, db := newTestSQLiteStore(t)
		store, err := NewSQLiteStoreWithEmbedding(db, &EmbeddingOptions{
			Enabled:  true,
			Embedder: emb,
			Settings: &EmbeddingSettings{
				Fingerprint:  "fp-test",
				Dimensions:   4,
				BatchSize:    16,
				QueryTimeout: 2 * time.Second,
			},
			Scanner: scanner,
			Logger:  slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("NewSQLiteStoreWithEmbedding: %v", err)
		}
		service, err := NewService(store, ServiceOptions{MinConfidence: 0.70, Scanner: scanner})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		return store, service
	}

	ev := func(t *testing.T, store *SQLiteStore, id string, step int) *Evidence {
		t.Helper()
		seedProfileEvent(t, store.db, "sess-"+id, id)
		return &Evidence{
			SourceEventID: id,
			SourceDigest:  ValueDigest(id),
			Provider:      "p",
			Model:         "m",
			PromptVersion: "v2",
			ObservedAt:    now.Add(time.Duration(step) * time.Second),
		}
	}

	t.Run("reinforces verified active fact above cosine threshold with RoleQuery", func(t *testing.T) {
		t.Parallel()
		emb := &scriptedEmbedder{vectors: map[string][]float32{
			factEmbedText("language", "Indonesian"):                    {1, 0, 0, 0},
			factEmbedText("language", "Indonesian daily conversation"): {0.95, 0.31, 0, 0},
		}}
		store, service := setup(t, emb, &stubScanner{})
		verified, err := service.SetFact(ctx, "owner-1", "communication", "language", "Indonesian", nil, now)
		if err != nil {
			t.Fatalf("SetFact: %v", err)
		}
		store.EmbedFactBestEffort(ctx, &verified)

		got, err := service.ProposeFact(ctx, "owner-1", "preference", "language", "Indonesian daily conversation", ev(t, store, "ev-sem-1", 1), now.Add(time.Second))
		if err != nil {
			t.Fatalf("ProposeFact: %v", err)
		}
		if got.ID != verified.ID {
			t.Fatalf("ProposeFact ID = %s, want reinforced %s", got.ID, verified.ID)
		}
		emb.mu.Lock()
		lastRole := emb.roles[len(emb.roles)-1]
		emb.mu.Unlock()
		if lastRole != embedding.RoleQuery {
			t.Fatalf("semantic dedupe embed role = %s, want %s", lastRole, embedding.RoleQuery)
		}
	})

	t.Run("does not merge below cosine threshold", func(t *testing.T) {
		t.Parallel()
		emb := &scriptedEmbedder{vectors: map[string][]float32{
			factEmbedText("language", "Indonesian"):                    {1, 0, 0, 0},
			factEmbedText("language", "Indonesian daily conversation"): {0.5, 0.866, 0, 0},
		}}
		store, service := setup(t, emb, &stubScanner{})
		verified, err := service.SetFact(ctx, "owner-1", "communication", "language", "Indonesian", nil, now)
		if err != nil {
			t.Fatalf("SetFact: %v", err)
		}
		store.EmbedFactBestEffort(ctx, &verified)

		got, err := service.ProposeFact(ctx, "owner-1", "preference", "language", "Indonesian daily conversation", ev(t, store, "ev-sem-2", 1), now.Add(time.Second))
		if err != nil {
			t.Fatalf("ProposeFact: %v", err)
		}
		if got.ID == verified.ID {
			t.Fatalf("low-cosine fact merged into %s", verified.ID)
		}
	})

	t.Run("refuses merge on disjoint entities polarity mismatch and numeric mismatch", func(t *testing.T) {
		t.Parallel()
		identical := []float32{1, 0, 0, 0}
		cases := []struct {
			name     string
			existCat string
			existKey string
			existVal string
			candCat  string
			candKey  string
			candVal  string
		}{
			{"disjoint person entities", "person", "Rivia", "Rivia is a teammate and Product Owner", "person", "Budi", "Budi is a teammate and Product Owner"},
			{"disjoint project entities", "project", "alpha", "alpha service in Go", "project", "beta", "beta service in Go"},
			{"negation polarity mismatch", "preference", "ui theme", "prefers dark mode", "preference", "ui theme", "does not prefer dark mode"},
			{"numeric token mismatch", "identity", "local timezone", "UTC+7", "identity", "local timezone", "UTC+8"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				emb := &scriptedEmbedder{vectors: map[string][]float32{
					factEmbedText(tc.existKey, tc.existVal): identical,
					factEmbedText(tc.candKey, tc.candVal):   identical,
				}}
				store, service := setup(t, emb, &stubScanner{})
				verified, err := service.SetFact(ctx, "owner-1", tc.existCat, tc.existKey, tc.existVal, nil, now)
				if err != nil {
					t.Fatalf("SetFact: %v", err)
				}
				store.EmbedFactBestEffort(ctx, &verified)

				got, err := service.ProposeFact(ctx, "owner-1", tc.candCat, tc.candKey, tc.candVal, ev(t, store, "ev-guard", 1), now.Add(time.Second))
				if err != nil {
					t.Fatalf("ProposeFact: %v", err)
				}
				if got.ID == verified.ID {
					t.Fatalf("%s falsely merged into %s", tc.name, verified.ID)
				}
			})
		}
	})

	t.Run("fast-exits inside sqlite write transaction without calling embedder", func(t *testing.T) {
		t.Parallel()
		emb := &scriptedEmbedder{vectors: map[string][]float32{
			factEmbedText("morning routine", "drinks black coffee early"): {1, 0, 0, 0},
		}}
		store, service := setup(t, emb, &stubScanner{})
		verified, err := service.SetFact(ctx, "owner-1", "routine", "morning routine", "drinks black coffee early", nil, now)
		if err != nil {
			t.Fatalf("SetFact: %v", err)
		}
		store.EmbedFactBestEffort(ctx, &verified)
		callsBefore := emb.callCount()

		if err := sqlite.RunInTx(ctx, store.db, func(txCtx stdcontext.Context) error {
			_, _, ok, findErr := store.FindSemanticDuplicate(txCtx, "owner-1", "preference", "daily beverage", "has espresso at sunrise", semanticDedupeCosineThreshold, now)
			if findErr != nil || ok {
				t.Fatalf("FindSemanticDuplicate in tx = (%v, %v), want (false, nil)", ok, findErr)
			}
			return nil
		}); err != nil {
			t.Fatalf("RunInTx: %v", err)
		}
		if emb.callCount() != callsBefore {
			t.Fatalf("embedder called %d times inside tx, want 0", emb.callCount()-callsBefore)
		}
	})

	t.Run("skips embedder call for secret-bearing text", func(t *testing.T) {
		t.Parallel()
		emb := &scriptedEmbedder{vectors: map[string][]float32{
			factEmbedText("language", "Indonesian"): {1, 0, 0, 0},
		}}
		scanner := &stubScanner{secrets: []string{"sk-live-secret"}}
		store, service := setup(t, emb, scanner)
		verified, err := service.SetFact(ctx, "owner-1", "communication", "language", "Indonesian", nil, now)
		if err != nil {
			t.Fatalf("SetFact: %v", err)
		}
		store.EmbedFactBestEffort(ctx, &verified)
		callsBefore := emb.callCount()

		_, _, ok, err := store.FindSemanticDuplicate(ctx, "owner-1", "preference", "language", "Indonesian sk-live-secret", semanticDedupeCosineThreshold, now)
		if err != nil || ok {
			t.Fatalf("FindSemanticDuplicate blocked text = (%v, %v), want (false, nil)", ok, err)
		}
		if emb.callCount() != callsBefore {
			t.Fatalf("embedder called %d times for blocked text, want 0", emb.callCount()-callsBefore)
		}
	})

	t.Run("fails open to candidate insert when embedder errors", func(t *testing.T) {
		t.Parallel()
		emb := &scriptedEmbedder{vectors: map[string][]float32{
			factEmbedText("morning routine", "drinks black coffee early"): {1, 0, 0, 0},
		}}
		store, service := setup(t, emb, &stubScanner{})
		verified, err := service.SetFact(ctx, "owner-1", "routine", "morning routine", "drinks black coffee early", nil, now)
		if err != nil {
			t.Fatalf("SetFact: %v", err)
		}
		store.EmbedFactBestEffort(ctx, &verified)

		emb.mu.Lock()
		emb.err = errors.New("upstream timeout")
		emb.mu.Unlock()

		got, err := service.ProposeFact(ctx, "owner-1", "preference", "daily beverage", "has espresso at sunrise", ev(t, store, "ev-failopen", 1), now.Add(time.Second))
		if err != nil {
			t.Fatalf("ProposeFact with embedder error = %v, want fail-open candidate", err)
		}
		if got.ID == verified.ID || got.Status != StatusCandidate {
			t.Fatalf("got = %+v, want new candidate on embedder failure", got)
		}
	})
}
