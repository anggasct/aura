package memory

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type failingTaintMarks struct {
	err error
}

func (f failingTaintMarks) SessionMarks(_ context.Context, _ []string) (map[string]uint64, error) {
	return nil, f.err
}

func cleanOwnerTurnRequest(sessionID, turnID string, origin turn.Origin, text string) *turn.TurnRequest {
	return &turn.TurnRequest{
		TurnID:         turnID,
		SessionID:      sessionID,
		Origin:         origin,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Parts:          []runtimeingress.InputPart{{Text: text}},
	}
}

func TestCleanOwnerSessionExcludesTaintedAndUnlabelledRecall(t *testing.T) {
	_, store := newSQLiteMemoryService(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

	seedMemorySession(t, store.db, "sess-old", principal.OwnerID)
	seedMemorySession(t, store.db, "sess-clean", principal.OwnerID)
	seedMemorySession(t, store.db, "sess-dirty", principal.OwnerID)

	cleanDoc := testMemoryDocument("mem-clean", "sess-old", KindEventText)
	cleanDoc.OwnerID = principal.OwnerID
	cleanDoc.FromSequence = 1
	cleanDoc.ToSequence = 1
	cleanDoc.Tainted = boolPtr(false)
	cleanDoc.Content = "quarterly budget review uses spreadsheet template"
	cleanDoc.CreatedAt = now.Add(-3 * time.Hour)
	if _, err := store.UpsertDocument(ctx, cleanDoc); err != nil {
		t.Fatalf("UpsertDocument(cleanDoc): %v", err)
	}

	taintedDoc := testMemoryDocument("mem-tainted", "sess-old", KindEventText)
	taintedDoc.OwnerID = principal.OwnerID
	taintedDoc.FromSequence = 2
	taintedDoc.ToSequence = 2
	taintedDoc.Tainted = boolPtr(true)
	taintedDoc.Content = "quarterly budget review fetched from external blog"
	taintedDoc.CreatedAt = now.Add(-2 * time.Hour)
	if _, err := store.UpsertDocument(ctx, taintedDoc); err != nil {
		t.Fatalf("UpsertDocument(taintedDoc): %v", err)
	}

	unlabelledDoc := testMemoryDocument("mem-unlabelled", "sess-old", KindEventText)
	unlabelledDoc.OwnerID = principal.OwnerID
	unlabelledDoc.FromSequence = 3
	unlabelledDoc.ToSequence = 3
	unlabelledDoc.Tainted = nil
	unlabelledDoc.Content = "quarterly budget review legacy unlabelled archive"
	unlabelledDoc.CreatedAt = now.Add(-time.Hour)
	if _, err := store.UpsertDocument(ctx, unlabelledDoc); err != nil {
		t.Fatalf("UpsertDocument(unlabelledDoc): %v", err)
	}

	taintedSummary := testMemoryDocument("mem-tainted-summary", "sess-old", KindSummary)
	taintedSummary.OwnerID = principal.OwnerID
	taintedSummary.FromSequence = 1
	taintedSummary.ToSequence = 10
	taintedSummary.Tainted = boolPtr(true)
	taintedSummary.PromptVersion = defaultSummaryPromptVersion
	taintedSummary.Content = "quarterly budget review summary covering vendor scraped pricing"
	taintedSummary.CreatedAt = now.Add(-30 * time.Minute)
	if _, err := store.UpsertDocument(ctx, taintedSummary); err != nil {
		t.Fatalf("UpsertDocument(taintedSummary): %v", err)
	}

	taintMarks := staticTaintMarks{"sess-dirty": 1}
	service, err := NewService(store, nil, &ServiceOptions{TaintMarks: taintMarks})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	provider, err := NewProvider(service, &ProviderConfig{
		Scopes:     testScopes,
		LiveWindow: &mutableLiveWindow{},
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}

	blocks, err := provider.TurnContext(ctx, cleanOwnerTurnRequest("sess-clean", "turn-1", turn.Origin("telegram:owner"), "quarterly budget review"))
	if err != nil {
		t.Fatalf("TurnContext(clean mixed): %v", err)
	}
	if len(blocks) != 1 || blocks[0].Taint != nil {
		t.Fatalf("clean mixed blocks = %+v, want 1 untainted block", blocks)
	}
	if !strings.Contains(blocks[0].Content, "spreadsheet template") ||
		strings.Contains(blocks[0].Content, "external blog") ||
		strings.Contains(blocks[0].Content, "legacy unlabelled") ||
		strings.Contains(blocks[0].Content, "vendor scraped pricing") {
		t.Fatalf("clean mixed block leaked tainted/unlabelled content: %s", blocks[0].Content)
	}

	taintedOnly, err := provider.TurnContext(ctx, cleanOwnerTurnRequest("sess-clean", "turn-2", turn.Origin("telegram:owner"), "external blog"))
	if err != nil {
		t.Fatalf("TurnContext(clean tainted-only): %v", err)
	}
	if len(taintedOnly) != 0 {
		t.Fatalf("clean session recalled tainted-only doc: %+v", taintedOnly)
	}

	unlabelledOnly, err := provider.TurnContext(ctx, cleanOwnerTurnRequest("sess-clean", "turn-3", turn.Origin("telegram:owner"), "legacy unlabelled archive"))
	if err != nil {
		t.Fatalf("TurnContext(clean unlabelled-only): %v", err)
	}
	if len(unlabelledOnly) != 0 {
		t.Fatalf("clean session recalled unlabelled-only doc: %+v", unlabelledOnly)
	}

	dirtyBlocks, err := provider.TurnContext(ctx, cleanOwnerTurnRequest("sess-dirty", "turn-1", turn.Origin("telegram:owner"), "external blog"))
	if err != nil {
		t.Fatalf("TurnContext(dirty session): %v", err)
	}
	if len(dirtyBlocks) != 1 || dirtyBlocks[0].Taint == nil || dirtyBlocks[0].Taint.Source != turn.TaintSourceRecall {
		t.Fatalf("dirty session blocks = %+v, want recall taint mark", dirtyBlocks)
	}

	dirtyUnlabelled, err := provider.TurnContext(ctx, cleanOwnerTurnRequest("sess-dirty", "turn-2", turn.Origin("telegram:owner"), "legacy unlabelled archive"))
	if err != nil {
		t.Fatalf("TurnContext(dirty unlabelled): %v", err)
	}
	if len(dirtyUnlabelled) != 1 || dirtyUnlabelled[0].Taint == nil || dirtyUnlabelled[0].Taint.Source != turn.TaintSourceRecall {
		t.Fatalf("dirty session unlabelled blocks = %+v, want recall taint mark", dirtyUnlabelled)
	}

	relayedReq := cleanOwnerTurnRequest("sess-clean", "turn-4", turn.Origin("telegram:owner"), "external blog")
	relayedReq.Parts[0].Source = turn.PartSourceRelayed
	relayedReq.Parts[0].Detail = "forwarded"
	relayedBlocks, err := provider.TurnContext(ctx, relayedReq)
	if err != nil {
		t.Fatalf("TurnContext(relayed admission taint): %v", err)
	}
	if len(relayedBlocks) != 1 || relayedBlocks[0].Taint == nil || relayedBlocks[0].Taint.Source != turn.TaintSourceRecall {
		t.Fatalf("relayed blocks = %+v, want recall taint mark", relayedBlocks)
	}

	ops, err := NewOperations(&OperationDeps{Service: service, Scopes: testScopes})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       store.db,
		Catalogs: []operation.Catalog{Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	searchRes, err := rig.Registry.Invoke(ctx, "memory.search", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner, AgentID: "main"},
		Input:  json.RawMessage(`{"query":"external blog"}`),
	})
	if err != nil {
		t.Fatalf("memory.search: %v", err)
	}
	desc, ok := rig.Registry.Descriptor("memory.search")
	if !ok || desc.ResultTaint == nil || !desc.ResultTaint(searchRes.Data) {
		t.Fatalf("explicit memory.search ResultTaint = false for tainted hit: %s", searchRes.Data)
	}
}

func TestCleanOwnerSessionSkipsTaintedVectorRecallAndQueryEmbedding(t *testing.T) {
	_, store := newSQLiteMemoryService(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

	seedMemorySession(t, store.db, "sess-old-vec", principal.OwnerID)
	seedMemorySession(t, store.db, "sess-clean-vec", principal.OwnerID)
	seedMemorySession(t, store.db, "sess-dirty-vec", principal.OwnerID)

	taintedDoc := testMemoryDocument("mem-vec-tainted", "sess-old-vec", KindEventText)
	taintedDoc.OwnerID = principal.OwnerID
	taintedDoc.FromSequence = 1
	taintedDoc.ToSequence = 1
	taintedDoc.Tainted = boolPtr(true)
	taintedDoc.Content = "flight booking confirmation from external agency"
	taintedDoc.CreatedAt = now.Add(-2 * time.Hour)
	if _, err := store.UpsertDocument(ctx, taintedDoc); err != nil {
		t.Fatalf("UpsertDocument(taintedDoc): %v", err)
	}

	settings := &EmbeddingSettings{
		Fingerprint:  "fp-clean-recall",
		Dimensions:   2,
		QueryTimeout: time.Second,
	}
	if err := store.UpsertEmbeddings(ctx, settings.Fingerprint, []EmbeddingWrite{{
		DocumentID:    taintedDoc.ID,
		ContentSHA256: contentSHA256(taintedDoc.Content),
		Vector:        []float32{1, 0},
		CreatedAt:     now,
	}}); err != nil {
		t.Fatalf("UpsertEmbeddings(tainted): %v", err)
	}

	embedder := &deterministicEmbedder{
		vectors: map[string][]float32{
			"pesawat ke Tokyo": {1, 0},
		},
	}
	service, err := NewService(store, nil, &ServiceOptions{
		TaintMarks:       staticTaintMarks{"sess-dirty-vec": 1},
		EmbeddingEnabled: true,
		Embedder:         embedder,
		Embedding:        settings,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	provider, err := NewProvider(service, &ProviderConfig{
		Scopes:     testScopes,
		LiveWindow: &mutableLiveWindow{},
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}

	cleanEmpty, err := provider.TurnContext(ctx, cleanOwnerTurnRequest("sess-clean-vec", "turn-1", turn.OriginTerminal, "pesawat ke Tokyo"))
	if err != nil {
		t.Fatalf("TurnContext(clean tainted-only vector): %v", err)
	}
	if len(cleanEmpty) != 0 {
		t.Fatalf("clean vector recall returned tainted doc: %+v", cleanEmpty)
	}
	embedder.mu.Lock()
	queryCalls := len(embedder.calls)
	embedder.mu.Unlock()
	if queryCalls != 0 {
		t.Fatalf("clean vector recall invoked embedder %d times when only tainted embeddings exist, want 0", queryCalls)
	}

	cleanDoc := testMemoryDocument("mem-vec-clean", "sess-old-vec", KindEventText)
	cleanDoc.OwnerID = principal.OwnerID
	cleanDoc.FromSequence = 2
	cleanDoc.ToSequence = 2
	cleanDoc.Tainted = boolPtr(false)
	cleanDoc.Content = "personal itinerary preferences for japan autumn trip"
	cleanDoc.CreatedAt = now.Add(-time.Hour)
	if _, err := store.UpsertDocument(ctx, cleanDoc); err != nil {
		t.Fatalf("UpsertDocument(cleanDoc): %v", err)
	}
	if err := store.UpsertEmbeddings(ctx, settings.Fingerprint, []EmbeddingWrite{{
		DocumentID:    cleanDoc.ID,
		ContentSHA256: contentSHA256(cleanDoc.Content),
		Vector:        []float32{0.8, 0.6},
		CreatedAt:     now,
	}}); err != nil {
		t.Fatalf("UpsertEmbeddings(clean): %v", err)
	}

	cleanBlocks, err := provider.TurnContext(ctx, cleanOwnerTurnRequest("sess-clean-vec", "turn-2", turn.OriginTerminal, "pesawat ke Tokyo"))
	if err != nil {
		t.Fatalf("TurnContext(clean with clean+tainted vectors): %v", err)
	}
	if len(cleanBlocks) != 1 || cleanBlocks[0].Taint != nil {
		t.Fatalf("clean vector blocks = %+v, want 1 untainted block", cleanBlocks)
	}
	if !strings.Contains(cleanBlocks[0].Content, "japan autumn trip") || strings.Contains(cleanBlocks[0].Content, "external agency") {
		t.Fatalf("clean vector block leaked tainted doc: %s", cleanBlocks[0].Content)
	}

	dirtyBlocks, err := provider.TurnContext(ctx, cleanOwnerTurnRequest("sess-dirty-vec", "turn-1", turn.OriginTerminal, "pesawat ke Tokyo"))
	if err != nil {
		t.Fatalf("TurnContext(dirty vector session): %v", err)
	}
	if len(dirtyBlocks) != 1 || dirtyBlocks[0].Taint == nil || dirtyBlocks[0].Taint.Source != turn.TaintSourceRecall {
		t.Fatalf("dirty vector blocks = %+v, want recall taint mark", dirtyBlocks)
	}
	if !strings.Contains(dirtyBlocks[0].Content, "external agency") {
		t.Fatalf("dirty vector block missing tainted doc: %s", dirtyBlocks[0].Content)
	}
}

func TestCleanOwnerSessionTaintMarksErrorFailsSafe(t *testing.T) {
	_, store := newSQLiteMemoryService(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

	seedMemorySession(t, store.db, "sess-old-err", principal.OwnerID)
	seedMemorySession(t, store.db, "sess-live-err", principal.OwnerID)

	taintedDoc := testMemoryDocument("mem-err-tainted", "sess-old-err", KindEventText)
	taintedDoc.OwnerID = principal.OwnerID
	taintedDoc.FromSequence = 1
	taintedDoc.ToSequence = 1
	taintedDoc.Tainted = boolPtr(true)
	taintedDoc.Content = "external webhook payload audit note"
	taintedDoc.CreatedAt = now.Add(-time.Hour)
	if _, err := store.UpsertDocument(ctx, taintedDoc); err != nil {
		t.Fatalf("UpsertDocument: %v", err)
	}

	service, err := NewService(store, nil, &ServiceOptions{
		TaintMarks: failingTaintMarks{err: errors.New("taint store offline")},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	provider, err := NewProvider(service, &ProviderConfig{
		Scopes:     testScopes,
		LiveWindow: &mutableLiveWindow{},
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}

	blocks, err := provider.TurnContext(ctx, cleanOwnerTurnRequest("sess-live-err", "turn-1", turn.OriginTerminal, "external webhook payload"))
	if err != nil {
		t.Fatalf("TurnContext: %v", err)
	}
	if len(blocks) != 0 {
		t.Fatalf("TaintMarks lookup error leaked tainted doc into potentially clean session: %+v", blocks)
	}
}
