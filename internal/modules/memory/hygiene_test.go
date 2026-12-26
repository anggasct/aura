package memory

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/embedding"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type countingDocumentStore struct {
	DocumentStore
	searchCalls int
}

func (s *countingDocumentStore) Search(ctx context.Context, query *StoredQuery) ([]StoredHit, error) {
	s.searchCalls++
	return s.DocumentStore.Search(ctx, query)
}

func TestProviderTurnContextUsesEphemeralPlacementAndBoundedRender(t *testing.T) {
	store := newFakeDocumentStore()
	obs := &observationSink{}
	service := providerService(t, store, obs)
	longBody := strings.Repeat("deployment checklist item ", 80)
	for i := 1; i <= 5; i++ {
		event := batchEvent(t, "sess-prev", uint64(i), "user", "turn.message", longBody+string(rune('a'+i)))
		if _, _, err := service.ProjectEvent(t.Context(), principal.OwnerID, event); err != nil {
			t.Fatalf("ProjectEvent(%d): %v", i, err)
		}
	}
	provider, err := NewProvider(service, &ProviderConfig{Scopes: testScopes})
	if err != nil {
		t.Fatalf("NewProvider(): %v", err)
	}
	blocks, err := provider.TurnContext(t.Context(), turnRequest("sess-now", "deployment checklist"))
	if err != nil {
		t.Fatalf("TurnContext(): %v", err)
	}
	if len(blocks) != 1 {
		t.Fatalf("len(blocks) = %d, want 1", len(blocks))
	}
	if blocks[0].Placement != turn.ContextPlacementEphemeral {
		t.Fatalf("Placement = %v, want ContextPlacementEphemeral", blocks[0].Placement)
	}
	if len(blocks[0].Content) > defaultMaxRecallRenderBytes {
		t.Fatalf("len(Content) = %d, want <= %d", len(blocks[0].Content), defaultMaxRecallRenderBytes)
	}
	if !utf8.ValidString(blocks[0].Content) {
		t.Fatal("rendered recall block is not valid UTF-8")
	}
}

func TestProviderDroppedTrailingTaintedDocumentDoesNotTaintTurnOrCountInObservation(t *testing.T) {
	db, store := newTestSQLiteStore(t)
	ctx := t.Context()
	seedMemorySession(t, db, "sess-prev", principal.OwnerID)
	obs := &observationSink{}
	service, err := NewService(store, &fakeSecrets{known: map[string]bool{}}, &ServiceOptions{
		Observer: obs.observe,
	})
	if err != nil {
		t.Fatalf("NewService(): %v", err)
	}
	now := time.Now().UTC()
	cleanTopics := []string{"alpha", "beta", "gamma", "delta", "epsilon", "zeta", "eta", "theta"}
	for i, topic := range cleanTopics {
		doc := testMemoryDocument("mem-clean-"+topic, "sess-prev", KindEventText)
		doc.OwnerID = principal.OwnerID
		doc.FromSequence, doc.ToSequence = int64(i+2), int64(i+2)
		doc.Tainted = boolPtr(false)
		doc.CreatedAt = now.Add(-time.Duration(i+1) * time.Minute)
		doc.Content = "deployment checklist " + topic + " " + strings.Repeat("runbook "+topic+" ", 45)
		if _, err := store.UpsertDocument(ctx, doc); err != nil {
			t.Fatalf("UpsertDocument(%s): %v", topic, err)
		}
	}
	taintedDoc := testMemoryDocument("mem-tainted-tail", "sess-prev", KindEventText)
	taintedDoc.OwnerID = principal.OwnerID
	taintedDoc.FromSequence, taintedDoc.ToSequence = 1, 1
	taintedDoc.Tainted = boolPtr(true)
	taintedDoc.CreatedAt = now.Add(-48 * time.Hour)
	taintedDoc.Content = "deployment checklist omega " + strings.Repeat("legacy note ", 45)
	if _, err := store.UpsertDocument(ctx, taintedDoc); err != nil {
		t.Fatalf("UpsertDocument(tainted): %v", err)
	}

	provider, err := NewProvider(service, &ProviderConfig{Scopes: testScopes})
	if err != nil {
		t.Fatalf("NewProvider(): %v", err)
	}
	blocks, err := provider.TurnContext(ctx, turnRequest("sess-now", "deployment checklist"))
	if err != nil {
		t.Fatalf("TurnContext(): %v", err)
	}
	if len(blocks) != 1 {
		t.Fatalf("len(blocks) = %d, want 1", len(blocks))
	}
	if blocks[0].Taint != nil {
		t.Fatalf("blocks[0].Taint = %+v, want nil when trailing tainted doc is dropped by render cap", blocks[0].Taint)
	}
	if strings.Contains(blocks[0].Content, "mem-tainted-tail") {
		t.Fatalf("tainted tail doc should have been dropped by render cap:\n%s", blocks[0].Content)
	}
	if len(obs.observations) != 1 {
		t.Fatalf("observations = %d, want 1", len(obs.observations))
	}
	if obs.observations[0].Documents >= len(cleanTopics)+1 {
		t.Fatalf("observation.Documents = %d, want < %d", obs.observations[0].Documents, len(cleanTopics)+1)
	}
	for _, id := range obs.observations[0].SourceIDs {
		if id == "mem-tainted-tail" {
			t.Fatalf("dropped tainted doc recorded in observation.SourceIDs: %v", obs.observations[0].SourceIDs)
		}
	}
}

func TestProviderTinyTokenBudgetReturnsNilContextBlock(t *testing.T) {
	store := newFakeDocumentStore()
	obs := &observationSink{}
	service, err := NewService(store, &fakeSecrets{known: map[string]bool{}}, &ServiceOptions{
		TokenBudget: 20,
		Observer:    obs.observe,
	})
	if err != nil {
		t.Fatalf("NewService(): %v", err)
	}
	event := batchEvent(t, "sess-prev", 1, "user", "turn.message", "deployment checklist for production cluster")
	if _, _, err := service.ProjectEvent(t.Context(), principal.OwnerID, event); err != nil {
		t.Fatalf("ProjectEvent(): %v", err)
	}
	provider, err := NewProvider(service, &ProviderConfig{Scopes: testScopes})
	if err != nil {
		t.Fatalf("NewProvider(): %v", err)
	}
	blocks, err := provider.TurnContext(t.Context(), turnRequest("sess-now", "deployment checklist"))
	if err != nil {
		t.Fatalf("TurnContext(): %v", err)
	}
	if len(blocks) != 0 {
		t.Fatalf("len(blocks) = %d, want 0 for tiny token budget", len(blocks))
	}
	if len(obs.observations) != 1 || obs.observations[0].Outcome != OutcomeEmpty {
		t.Fatalf("observations = %+v, want OutcomeEmpty", obs.observations)
	}
}

func TestProviderNoiseQueryGateSkipsDBAndEmbedder(t *testing.T) {
	db, base := newTestSQLiteStore(t)
	seedMemorySession(t, db, "sess-1", principal.OwnerID)
	counting := &countingDocumentStore{DocumentStore: base}
	embedder := &deterministicEmbedder{vectors: map[string][]float32{}}
	obs := &observationSink{}
	service, err := NewService(counting, &fakeSecrets{known: map[string]bool{}}, &ServiceOptions{
		Observer:         obs.observe,
		EmbeddingEnabled: true,
		Embedder:         embedder,
		Embedding:        &EmbeddingSettings{Fingerprint: "embed-v1", Dimensions: 3},
	})
	if err != nil {
		t.Fatalf("NewService(): %v", err)
	}
	for i, text := range []string{
		"DNS resolver outage on primary cluster",
		"JWT signing key rotation procedure",
		"SSH bastion host configuration",
		"PR review checklist for database migrations",
		"DB connection pool tuning notes",
		"Go runtime garbage collector tuning",
		"deployment checklist for staging release",
	} {
		event := batchEvent(t, "sess-1", uint64(i+1), "user", "turn.message", text)
		if _, _, err := service.ProjectEvent(t.Context(), principal.OwnerID, event); err != nil {
			t.Fatalf("ProjectEvent(%d): %v", i, err)
		}
	}
	embedCallsBefore := len(embedder.calls)
	provider, err := NewProvider(service, &ProviderConfig{Scopes: testScopes})
	if err != nil {
		t.Fatalf("NewProvider(): %v", err)
	}

	noiseQueries := []string{"coba lu kasih saran", "helo", "kok lama", "ok thanks", "ya"}
	for _, query := range noiseQueries {
		obs.observations = nil
		evidence, err := provider.RecallTurn(t.Context(), turnRequest("sess-1", query))
		if err != nil {
			t.Fatalf("RecallTurn(%q): %v", query, err)
		}
		if evidence != nil {
			t.Errorf("RecallTurn(%q) = %+v, want nil", query, evidence)
		}
		if len(obs.observations) != 1 || obs.observations[0].Outcome != OutcomeEmpty {
			t.Errorf("RecallTurn(%q) observations = %+v, want OutcomeEmpty", query, obs.observations)
		}
	}
	if counting.searchCalls != 0 {
		t.Errorf("searchCalls = %d after noise queries, want 0", counting.searchCalls)
	}
	if len(embedder.calls) != embedCallsBefore {
		t.Errorf("embed calls = %d after noise queries, want %d", len(embedder.calls), embedCallsBefore)
	}

	substantive := []string{"apa itu DNS?", "JWT", "SSH", "PR", "DB", "Go", "deployment checklist"}
	for _, query := range substantive {
		if isNoiseRecallQuery(query) {
			t.Errorf("isNoiseRecallQuery(%q) = true, want false", query)
		}
		evidence, err := provider.RecallTurn(t.Context(), turnRequest("sess-1", query))
		if err != nil {
			t.Fatalf("RecallTurn(%q): %v", query, err)
		}
		if evidence == nil || len(evidence.Documents) == 0 {
			t.Errorf("RecallTurn(%q) returned empty evidence, want match", query)
		}
	}
}

func TestSQLiteStoreDropAllStopwordAppliesOnlyWhenOptedIn(t *testing.T) {
	db, store := newTestSQLiteStore(t)
	ctx := t.Context()
	seedMemorySession(t, db, "sess-1", "owner-1")
	doc := testMemoryDocument("mem-1", "sess-1", KindEventText)
	doc.Content = "ok thanks coba kasih saran deployment"
	if _, err := store.UpsertDocument(ctx, doc); err != nil {
		t.Fatalf("UpsertDocument: %v", err)
	}

	dropped, err := store.Search(ctx, &StoredQuery{
		OwnerID:         "owner-1",
		Terms:           "ok thanks coba kasih saran",
		Mode:            MatchFallbackOR,
		DropAllStopword: true,
		Limit:           10,
	})
	if err != nil {
		t.Fatalf("Search(DropAllStopword=true): %v", err)
	}
	if len(dropped) != 0 {
		t.Fatalf("Search(DropAllStopword=true) = %d hits, want 0", len(dropped))
	}

	kept, err := store.Search(ctx, &StoredQuery{
		OwnerID:         "owner-1",
		Terms:           "ok thanks coba kasih saran",
		Mode:            MatchFallbackOR,
		DropAllStopword: false,
		Limit:           10,
	})
	if err != nil {
		t.Fatalf("Search(DropAllStopword=false): %v", err)
	}
	if len(kept) == 0 {
		t.Fatal("Search(DropAllStopword=false) = 0 hits, want explicit search unaffected")
	}
}

func TestSQLiteStoreSearchVectorsEnforcesMinCosineFloor(t *testing.T) {
	db, store := newTestSQLiteStore(t)
	ctx := t.Context()
	seedMemorySession(t, db, "sess-1", "owner-1")

	highDoc := testMemoryDocument("mem-high", "sess-1", KindEventText)
	highDoc.FromSequence, highDoc.ToSequence = 1, 1
	highDoc.Content = "high cosine match"
	if _, err := store.UpsertDocument(ctx, highDoc); err != nil {
		t.Fatalf("UpsertDocument(high): %v", err)
	}
	lowDoc := testMemoryDocument("mem-low", "sess-1", KindEventText)
	lowDoc.FromSequence, lowDoc.ToSequence = 2, 2
	lowDoc.Content = "low cosine unrelated"
	if _, err := store.UpsertDocument(ctx, lowDoc); err != nil {
		t.Fatalf("UpsertDocument(low): %v", err)
	}

	if err := store.UpsertEmbeddings(ctx, "embed-v1", []EmbeddingWrite{
		{DocumentID: "mem-high", ContentSHA256: contentSHA256(highDoc.Content), Vector: []float32{0.8, 0.6}},
		{DocumentID: "mem-low", ContentSHA256: contentSHA256(lowDoc.Content), Vector: []float32{0.1, float32(math.Sqrt(1 - 0.01))}},
	}); err != nil {
		t.Fatalf("UpsertEmbeddings: %v", err)
	}

	res, err := store.SearchVectors(ctx, &VectorQuery{
		OwnerID:     "owner-1",
		Fingerprint: "embed-v1",
		Dimensions:  2,
		QueryVector: []float32{1, 0},
		Limit:       10,
	})
	if err != nil {
		t.Fatalf("SearchVectors: %v", err)
	}
	if len(res.Hits) != 1 || res.Hits[0].ID != "mem-high" {
		t.Fatalf("SearchVectors = %+v, want only mem-high above 0.25 floor", res.Hits)
	}
}

func TestNewServiceValidatesMinVectorCosineAndEventTTL(t *testing.T) {
	store := newFakeDocumentStore()
	secrets := &fakeSecrets{known: map[string]bool{}}
	invalid := []*ServiceOptions{
		{MinVectorCosine: -0.1},
		{MinVectorCosine: 1.1},
		{MinVectorCosine: math.NaN()},
		{EventTTL: -time.Second},
	}
	for i, opts := range invalid {
		if _, err := NewService(store, secrets, opts); err == nil {
			t.Errorf("case %d: NewService(%+v) = nil, want error", i, opts)
		}
	}
	svc, err := NewService(store, secrets, &ServiceOptions{})
	if err != nil {
		t.Fatalf("NewService(default): %v", err)
	}
	if svc.minVectorCosine != defaultMinVectorCosine || svc.eventTTL.Load() != 0 {
		t.Fatalf("defaults = cosine:%v ttl:%v, want %v / 0", svc.minVectorCosine, time.Duration(svc.eventTTL.Load()), defaultMinVectorCosine)
	}
}

func TestSelectUniqueRecallDocumentsSymmetricDedupeAndTruncation(t *testing.T) {
	shortBody := "primary cluster failover runbook verified"
	longerBody := "notes from ops meeting: primary cluster failover runbook verified on staging"

	forward, _ := selectUniqueRecallDocuments([]RecallDocument{
		{ID: "d1", SessionID: "s1", FromSequence: 1, ToSequence: 1, Content: shortBody},
		{ID: "d2", SessionID: "s2", FromSequence: 1, ToSequence: 1, Content: longerBody},
	}, newRecallDeduper(5, nil), 5, 2000)
	if len(forward) != 1 {
		t.Fatalf("shorter-then-longer count = %d, want 1", len(forward))
	}

	reverse, _ := selectUniqueRecallDocuments([]RecallDocument{
		{ID: "d1", SessionID: "s1", FromSequence: 1, ToSequence: 1, Content: longerBody},
		{ID: "d2", SessionID: "s2", FromSequence: 1, ToSequence: 1, Content: shortBody},
	}, newRecallDeduper(5, nil), 5, 2000)
	if len(reverse) != 1 {
		t.Fatalf("longer-then-shorter count = %d, want 1", len(reverse))
	}

	overlap, _ := selectUniqueRecallDocuments([]RecallDocument{
		{ID: "d1", SessionID: "s1", FromSequence: 1, ToSequence: 1, Content: "redis cache cluster timeout"},
		{ID: "d2", SessionID: "s2", FromSequence: 1, ToSequence: 1, Content: "redis cache cluster timeout today"},
	}, newRecallDeduper(5, nil), 5, 2000)
	if len(overlap) != 1 {
		t.Fatalf("short overlap count = %d, want 1", len(overlap))
	}

	huge := strings.Repeat("word ", 300)
	truncated, _ := selectUniqueRecallDocuments([]RecallDocument{
		{ID: "d1", SessionID: "s1", FromSequence: 1, ToSequence: 1, Content: huge},
	}, newRecallDeduper(5, nil), 5, 2000)
	if len(truncated) != 1 {
		t.Fatalf("len(truncated) = %d, want 1", len(truncated))
	}
	if utf8.RuneCountInString(truncated[0].Content) > maxRecallDocRunes || len(truncated[0].Content) > maxRecallDocBytes {
		t.Fatalf("truncated doc exceeds bounds: runes=%d bytes=%d", utf8.RuneCountInString(truncated[0].Content), len(truncated[0].Content))
	}
	if !strings.HasSuffix(truncated[0].Content, "...") || !utf8.ValidString(truncated[0].Content) {
		t.Fatalf("truncated doc invalid suffix/UTF-8: %q", truncated[0].Content)
	}
}

func TestEventTTLProjectionAndGeneralizedPurge(t *testing.T) {
	db, store := newTestSQLiteStore(t)
	ctx := t.Context()
	seedMemorySession(t, db, "sess-1", "owner-1")

	now := time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC)
	svcWithTTL, err := NewService(store, &fakeSecrets{known: map[string]bool{}}, &ServiceOptions{
		EventTTL: 24 * time.Hour,
	})
	if err != nil {
		t.Fatalf("NewService(ttl): %v", err)
	}
	expiredEvent := batchEvent(t, "sess-1", 1, "user", "turn.message", "kubernetes ingress controller certificate renewed")
	expiredEvent.CreatedAt = now.Add(-48 * time.Hour)
	doc1, indexed, err := svcWithTTL.ProjectEvent(ctx, "owner-1", expiredEvent)
	if err != nil || !indexed || doc1.ExpiresAt == nil {
		t.Fatalf("ProjectEvent(expired): doc=%+v indexed=%v err=%v", doc1, indexed, err)
	}
	if !doc1.ExpiresAt.Equal(expiredEvent.CreatedAt.Add(24 * time.Hour)) {
		t.Fatalf("doc1.ExpiresAt = %v, want %v", doc1.ExpiresAt, expiredEvent.CreatedAt.Add(24*time.Hour))
	}
	if err := store.UpsertEmbeddings(ctx, "embed-v1", []EmbeddingWrite{
		{DocumentID: doc1.ID, ContentSHA256: strings.Repeat("b", 64), Vector: []float32{1, 0}},
	}); err != nil {
		t.Fatalf("UpsertEmbeddings: %v", err)
	}

	liveEvent := batchEvent(t, "sess-1", 2, "user", "turn.message", "postgres vacuum schedule configured")
	liveEvent.CreatedAt = now.Add(-2 * time.Hour)
	doc2, indexed, err := svcWithTTL.ProjectEvent(ctx, "owner-1", liveEvent)
	if err != nil || !indexed || doc2.ExpiresAt == nil {
		t.Fatalf("ProjectEvent(live): doc=%+v indexed=%v err=%v", doc2, indexed, err)
	}

	svcNoTTL, err := NewService(store, &fakeSecrets{known: map[string]bool{}}, &ServiceOptions{EventTTL: 0})
	if err != nil {
		t.Fatalf("NewService(no-ttl): %v", err)
	}
	nullEvent := batchEvent(t, "sess-1", 3, "user", "turn.message", "terraform state bucket policy updated")
	nullEvent.CreatedAt = now.Add(-1000 * time.Hour)
	doc3, indexed, err := svcNoTTL.ProjectEvent(ctx, "owner-1", nullEvent)
	if err != nil || !indexed || doc3.ExpiresAt != nil {
		t.Fatalf("ProjectEvent(no-ttl): doc=%+v indexed=%v err=%v", doc3, indexed, err)
	}

	expiredSummaryTime := now.Add(-time.Hour)
	summary := testMemoryDocument("mem-sum-expired", "sess-1", KindSummary)
	summary.FromSequence, summary.ToSequence = 1, 2
	summary.ExpiresAt = &expiredSummaryTime
	if _, err := store.UpsertDocument(ctx, summary); err != nil {
		t.Fatalf("UpsertDocument(summary): %v", err)
	}

	pruned, err := svcWithTTL.PurgeExpired(ctx, now, 10)
	if err != nil {
		t.Fatalf("PurgeExpired(): %v", err)
	}
	if pruned != 2 {
		t.Fatalf("pruned = %d, want 2 (expired event_text + expired summary)", pruned)
	}
	if _, found, err := store.GetDocument(ctx, doc1.ID); err != nil || found {
		t.Errorf("expired event_text still present: found=%v err=%v", found, err)
	}
	if _, found, err := store.GetDocument(ctx, doc2.ID); err != nil || !found {
		t.Errorf("live event_text missing: found=%v err=%v", found, err)
	}
	if _, found, err := store.GetDocument(ctx, doc3.ID); err != nil || !found {
		t.Errorf("null-expiry event_text missing: found=%v err=%v", found, err)
	}
	var embCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM memory_embedding WHERE document_id = ?`, doc1.ID).Scan(&embCount); err != nil {
		t.Fatalf("count memory_embedding: %v", err)
	}
	if embCount != 0 {
		t.Errorf("memory_embedding count for purged doc = %d, want 0", embCount)
	}
	hits, err := store.Search(ctx, &StoredQuery{OwnerID: "owner-1", Terms: "kubernetes", Limit: 10})
	if err != nil || len(hits) != 0 {
		t.Errorf("FTS still matched purged doc: hits=%d err=%v", len(hits), err)
	}
}

func TestProjectBatchSkipsTrivialChitchatAndKeepsSubstantiveShortAnswers(t *testing.T) {
	db, store := newTestSQLiteStore(t)
	ctx := t.Context()
	seedMemorySession(t, db, "sess-1", "owner-1")
	embedder := &deterministicEmbedder{vectors: map[string][]float32{}}
	service, err := NewService(store, &fakeSecrets{known: map[string]bool{}}, &ServiceOptions{
		EmbeddingEnabled: true,
		Embedder:         embedder,
		Embedding:        &EmbeddingSettings{Fingerprint: "embed-v1", Dimensions: 3},
	})
	if err != nil {
		t.Fatalf("NewService(): %v", err)
	}

	trivial := []string{"helo", "ok", "kok lama", "thanks bro"}
	substantive := []string{"Rivia", "Jakarta", "Redis", "PostgreSQL", "DNS", "ERR_502", "PR #420", "/etc/hosts", "Go"}

	var events []*Event
	seq := uint64(1)
	for _, msg := range trivial {
		events = append(events, batchEvent(t, "sess-1", seq, "user", "turn.message", msg))
		seq++
	}
	for _, msg := range substantive {
		events = append(events, batchEvent(t, "sess-1", seq, "user", "turn.message", msg))
		seq++
	}

	res, err := service.ProjectBatch(ctx, "owner-1", events)
	if err != nil {
		t.Fatalf("ProjectBatch(): %v", err)
	}
	if res.Skipped != len(trivial) {
		t.Errorf("Skipped = %d, want %d", res.Skipped, len(trivial))
	}
	if res.Indexed != len(substantive) {
		t.Errorf("Indexed = %d, want %d", res.Indexed, len(substantive))
	}
	count, err := store.CountSessionDocuments(ctx, "sess-1")
	if err != nil {
		t.Fatalf("CountSessionDocuments(): %v", err)
	}
	if count != len(substantive) {
		t.Errorf("stored docs = %d, want %d", count, len(substantive))
	}
	for _, call := range embedder.calls {
		for _, text := range call.texts {
			for _, bad := range trivial {
				if text == bad {
					t.Errorf("trivial text %q was sent to embedder", bad)
				}
			}
		}
	}
}

func TestBilingualFillerDropAndTwoTermFallbackBM25Floor(t *testing.T) {
	db, store := newTestSQLiteStore(t)
	ctx := t.Context()
	seedMemorySession(t, db, "sess-1", principal.OwnerID)

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	docs := []struct {
		id      string
		content string
	}{
		{"mem-emang", "emang kemarin jaringan kantor agak lambat"},
		{"mem-compaction", "compaction runs automatically before high water mark"},
		{"mem-common-1", "common note about routine check one"},
		{"mem-common-2", "common note about routine check two"},
		{"mem-common-3", "common note about routine check three"},
	}
	for i, d := range docs {
		doc := testMemoryDocument(d.id, "sess-1", KindEventText)
		doc.OwnerID = principal.OwnerID
		doc.FromSequence, doc.ToSequence = int64(i+1), int64(i+1)
		doc.Content = d.content
		doc.CreatedAt = now.Add(-time.Duration(i+1) * time.Minute)
		if _, err := store.UpsertDocument(ctx, doc); err != nil {
			t.Fatalf("UpsertDocument(%s): %v", d.id, err)
		}
	}

	service, err := NewService(store, &fakeSecrets{known: map[string]bool{}}, &ServiceOptions{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	provider, err := NewProvider(service, &ProviderConfig{Scopes: testScopes})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	evidence, err := provider.RecallTurn(ctx, turnRequest("sess-2", "emang ada compaction?"))
	if err != nil {
		t.Fatalf("RecallTurn: %v", err)
	}
	if evidence == nil || len(evidence.Documents) != 1 || evidence.Documents[0].ID != "mem-compaction" {
		t.Fatalf("RecallTurn(emang ada compaction?) = %+v, want only mem-compaction", evidence)
	}

	autoHits, err := store.Search(ctx, &StoredQuery{
		OwnerID:         principal.OwnerID,
		Terms:           "common nonexistentterm",
		Mode:            MatchFallbackOR,
		DropAllStopword: true,
		Now:             now,
		Limit:           10,
	})
	if err != nil {
		t.Fatalf("Search(DropAllStopword=true): %v", err)
	}
	if len(autoHits) != 0 {
		t.Fatalf("auto 2-term OR fallback hits = %+v, want 0 below BM25 floor", autoHits)
	}

	explicitHits, err := store.Search(ctx, &StoredQuery{
		OwnerID:         principal.OwnerID,
		Terms:           "common nonexistentterm",
		Mode:            MatchFallbackOR,
		DropAllStopword: false,
		Now:             now,
		Limit:           10,
	})
	if err != nil {
		t.Fatalf("Search(DropAllStopword=false): %v", err)
	}
	if len(explicitHits) == 0 {
		t.Fatal("explicit 2-term OR search returned 0 hits, want explicit search unconstrained")
	}
}

type blockingEmbedder struct {
	mu      sync.Mutex
	started chan struct{}
	release chan struct{}
	once    sync.Once
	calls   int
}

func (b *blockingEmbedder) Embed(ctx context.Context, _ embedding.Role, texts []string) ([][]float32, error) {
	b.mu.Lock()
	b.calls++
	b.mu.Unlock()
	b.once.Do(func() {
		if b.started != nil {
			close(b.started)
		}
	})
	if b.release != nil {
		select {
		case <-b.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	out := make([][]float32, len(texts))
	for i := range out {
		out[i] = []float32{1, 0, 0}
	}
	return out, nil
}

type asyncCountVectorStore struct {
	VectorStore
	upserted chan int
}

func (s *asyncCountVectorStore) UpsertEmbeddings(ctx context.Context, fingerprint string, writes []EmbeddingWrite) error {
	err := s.VectorStore.UpsertEmbeddings(ctx, fingerprint, writes)
	if err == nil && s.upserted != nil {
		select {
		case s.upserted <- len(writes):
		default:
		}
	}
	return err
}

func TestAsyncMemoryEmbedQueueNonBlockingBackpressureCascadeAndTaint(t *testing.T) {
	db, store := newTestSQLiteStore(t)
	ctx := t.Context()
	seedMemorySession(t, db, "sess-async", principal.OwnerID)

	embedder := &blockingEmbedder{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	upserted := make(chan int, 8)
	service, err := NewService(store, &fakeSecrets{known: map[string]bool{}}, &ServiceOptions{
		EmbeddingEnabled: true,
		Embedder:         embedder,
		Embedding:        &EmbeddingSettings{Fingerprint: "fp-async", Dimensions: 3},
		Vectors:          &asyncCountVectorStore{VectorStore: store, upserted: upserted},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	loopCtx, stopLoop := context.WithCancel(ctx)
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		service.RunEmbeddingBackfill(loopCtx, time.Hour)
	}()

	req := turnRequest("sess-async", "compaction threshold")
	events := []*Event{
		batchEvent(t, "sess-async", 1, "user", "turn.message", "compaction threshold set to eighty percent"),
		batchEvent(t, "sess-async", 2, "user", "turn.message", "database backup runs nightly at midnight"),
	}
	res, err := service.ProjectTurnBatch(ctx, req, events)
	if err != nil || res.Indexed != 2 {
		t.Fatalf("ProjectTurnBatch = (%+v, %v), want indexed=2", res, err)
	}
	select {
	case <-embedder.started:
	case <-ctx.Done():
		t.Fatal("RunEmbeddingBackfill never picked up queued batch")
	}

	close(embedder.release)
	for embedded := 0; embedded < 2; {
		select {
		case n := <-upserted:
			embedded += n
		case <-ctx.Done():
			t.Fatalf("timed out waiting for async embeddings; got %d", embedded)
		}
	}
	if got := countMemoryEmbeddings(t, db); got != 2 {
		t.Fatalf("memory_embedding count = %d, want 2", got)
	}
	stopLoop()
	<-loopDone

	if err := store.DeleteSessionDocuments(ctx, "sess-async"); err != nil {
		t.Fatalf("DeleteSessionDocuments: %v", err)
	}
	if got := countMemoryEmbeddings(t, db); got != 0 {
		t.Fatalf("memory_embedding count after cascade delete = %d, want 0", got)
	}

	docDeleted := batchEvent(t, "sess-async", 3, "user", "turn.message", "ephemeral note removed before async drain")
	if _, err := service.ProjectTurnBatch(ctx, req, []*Event{docDeleted}); err != nil {
		t.Fatalf("ProjectTurnBatch(deleted): %v", err)
	}
	if err := store.DeleteSessionDocuments(ctx, "sess-async"); err != nil {
		t.Fatalf("DeleteSessionDocuments(before drain): %v", err)
	}
	service.DrainEmbedQueue(ctx)
	if got := countMemoryEmbeddings(t, db); got != 0 {
		t.Fatalf("late async upsert created orphan embedding: count = %d", got)
	}

	taintedDoc := testMemoryDocument("mem-tainted-vec", "sess-async", KindEventText)
	taintedDoc.OwnerID = principal.OwnerID
	taintedDoc.FromSequence, taintedDoc.ToSequence = 10, 10
	taintedDoc.Tainted = boolPtr(true)
	taintedDoc.Content = "tainted semantic document"
	if _, err := store.UpsertDocument(ctx, taintedDoc); err != nil {
		t.Fatalf("UpsertDocument(tainted): %v", err)
	}
	if err := store.UpsertEmbeddings(ctx, "fp-async", []EmbeddingWrite{{
		DocumentID:    taintedDoc.ID,
		ContentSHA256: contentSHA256(taintedDoc.Content),
		Vector:        []float32{1, 0, 0},
		CreatedAt:     time.Now().UTC(),
	}}); err != nil {
		t.Fatalf("UpsertEmbeddings(tainted): %v", err)
	}
	vecRes, err := store.SearchVectors(ctx, &VectorQuery{
		OwnerID:     principal.OwnerID,
		Fingerprint: "fp-async",
		Dimensions:  3,
		QueryVector: []float32{1, 0, 0},
		Limit:       5,
	})
	if err != nil || len(vecRes.Hits) != 1 || !vecRes.Hits[0].IsTainted() {
		t.Fatalf("SearchVectors(tainted) = (%+v, %v), want tainted hit", vecRes.Hits, err)
	}

	if err := store.DeleteSessionDocuments(ctx, "sess-async"); err != nil {
		t.Fatalf("DeleteSessionDocuments(before overflow): %v", err)
	}
	overflowTotal := embedQueueCapacity + 5
	overflowDocs := make([]Document, overflowTotal)
	now := time.Now().UTC()
	for i := range overflowDocs {
		docID := fmt.Sprintf("mem-overflow-%03d", i)
		content := fmt.Sprintf("overflow document payload %d", i)
		stored := testMemoryDocument(docID, "sess-async", KindEventText)
		stored.OwnerID = principal.OwnerID
		stored.FromSequence, stored.ToSequence = int64(100+i), int64(100+i)
		stored.Content = content
		stored.CreatedAt = now.Add(-time.Duration(overflowTotal-i) * time.Second)
		if _, err := store.UpsertDocument(ctx, stored); err != nil {
			t.Fatalf("UpsertDocument(overflow %d): %v", i, err)
		}
		overflowDocs[i] = Document{
			ID:      docID,
			OwnerID: principal.OwnerID,
			Content: content,
		}
	}
	service.enqueueEmbed(overflowDocs)
	if drops := service.EmbedQueueDrops(); drops != 5 {
		t.Fatalf("EmbedQueueDrops = %d, want 5", drops)
	}
	if drained := service.DrainEmbedQueue(ctx); drained != embedQueueCapacity {
		t.Fatalf("DrainEmbedQueue(overflow) = %d, want %d", drained, embedQueueCapacity)
	}
	recovered, err := service.BackfillEmbeddingsOnce(ctx, 50)
	if err != nil || recovered != 5 {
		t.Fatalf("BackfillEmbeddingsOnce(dropped) = (%d, %v), want (5, nil)", recovered, err)
	}
	if got := countMemoryEmbeddings(t, db); got != overflowTotal {
		t.Fatalf("memory_embedding count after backfill recovery = %d, want %d", got, overflowTotal)
	}
}

func TestMemoryQueryFallbackEmitsSecretSafeWarning(t *testing.T) {
	db, store := newTestSQLiteStore(t)
	ctx := t.Context()
	seedMemorySession(t, db, "sess-warn", principal.OwnerID)
	doc := testMemoryDocument("mem-warn-1", "sess-warn", KindEventText)
	doc.OwnerID = principal.OwnerID
	doc.Content = "compaction settings reference"
	if _, err := store.UpsertDocument(ctx, doc); err != nil {
		t.Fatalf("UpsertDocument: %v", err)
	}
	if err := store.UpsertEmbeddings(ctx, "fp-warn", []EmbeddingWrite{{
		DocumentID:    doc.ID,
		ContentSHA256: contentSHA256(doc.Content),
		Vector:        []float32{1, 0, 0},
		CreatedAt:     time.Now().UTC(),
	}}); err != nil {
		t.Fatalf("UpsertEmbeddings: %v", err)
	}

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	service, err := NewService(store, &fakeSecrets{known: map[string]bool{}}, &ServiceOptions{
		EmbeddingEnabled: true,
		Embedder: &deterministicEmbedder{
			err: embedding.Errorf(embedding.ErrorCodeStatusRejected, "the embedding provider answered with status 429"),
		},
		Embedding: &EmbeddingSettings{Fingerprint: "fp-warn", Dimensions: 3},
		Vectors:   store,
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	_, mode, err := service.SearchWithMode(ctx, &SearchRequest{
		OwnerID:        principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Query:          "compaction canary-secret-query-77",
		Limit:          5,
	})
	if err != nil {
		t.Fatalf("SearchWithMode: %v", err)
	}
	if mode != ModeLexicalFallback {
		t.Fatalf("mode = %q, want %q", mode, ModeLexicalFallback)
	}
	logged := buf.String()
	if !strings.Contains(logged, "error_code=embedding_status_rejected") || !strings.Contains(logged, "component=memory") {
		t.Fatalf("warn log = %q, want component=memory and error_code=embedding_status_rejected", logged)
	}
	if strings.Contains(logged, "canary-secret-query-77") {
		t.Fatalf("warn log leaked raw query text: %q", logged)
	}
}
