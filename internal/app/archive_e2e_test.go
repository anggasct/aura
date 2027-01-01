package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/archive"
	"github.com/anggasct/aura/internal/modules/goals"
	"github.com/anggasct/aura/internal/modules/memory"
	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/embedding"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type fixedModelEmbedder struct {
	fingerprint string
	dim         int
	calls       int
}

func (e *fixedModelEmbedder) Fingerprint() string { return e.fingerprint }
func (e *fixedModelEmbedder) Dimensions() int     { return e.dim }

func (e *fixedModelEmbedder) Embed(_ context.Context, _ embedding.Role, inputs []string) ([][]float32, error) {
	e.calls += len(inputs)
	out := make([][]float32, len(inputs))
	for i, text := range inputs {
		sum := sha256.Sum256([]byte(e.fingerprint + ":" + text))
		vec := make([]float32, e.dim)
		for d := range e.dim {
			vec[d] = float32(sum[d%len(sum)])/255.0 + 0.01
		}
		out[i] = vec
	}
	return out, nil
}

func TestArchiveE2EAntiResurrectionAndModelIndependentIndexRebuild(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		now = now.Add(time.Second)
		return now
	}

	sharedKeyDir := filepath.Join(t.TempDir(), "shared-keys")

	dataRootA := t.TempDir()
	artifactRootA := filepath.Join(dataRootA, "artifacts")
	dbA, err := sqlite.OpenAndMigrate(ctx, filepath.Join(dataRootA, "aura.db"), sqlite.Options{}, Migrations())
	if err != nil {
		t.Fatalf("OpenAndMigrate DB A: %v", err)
	}
	t.Cleanup(func() { _ = dbA.Close() })

	turnStoreA := turnstore.NewTurnStore(dbA)
	if _, err := turnStoreA.ImportArchiveSession(ctx, &turnstore.ArchiveSession{
		ID: "sess-keep", OwnerID: principal.OwnerID, AgentID: "main", MetadataJSON: "{}",
		CreatedAt: "2026-12-19T10:00:00Z", UpdatedAt: "2026-12-19T10:00:00Z",
	}); err != nil {
		t.Fatalf("seed sess-keep: %v", err)
	}
	if _, err := turnStoreA.ImportArchiveSession(ctx, &turnstore.ArchiveSession{
		ID: "sess-forget", OwnerID: principal.OwnerID, AgentID: "main", MetadataJSON: "{}",
		CreatedAt: "2026-12-19T10:01:00Z", UpdatedAt: "2026-12-19T10:01:00Z",
	}); err != nil {
		t.Fatalf("seed sess-forget: %v", err)
	}
	if _, err := turnStoreA.ImportArchiveEvent(ctx, &turnstore.ArchiveEvent{
		ID: "evt-keep-1", SessionID: "sess-keep", Sequence: 1, TurnID: "turn-1", InvocationID: "inv-1",
		Author: "user", Kind: "turn.message", SchemaVersion: 1, PayloadJSON: `{"text":"quantum gardening notes"}`,
		CreatedAt: "2026-12-19T10:00:05Z",
	}); err != nil {
		t.Fatalf("seed evt-keep-1: %v", err)
	}

	memStoreA, err := memory.NewSQLiteStore(dbA, turnstore.NewSessionService(dbA))
	if err != nil {
		t.Fatalf("memory.NewSQLiteStore A: %v", err)
	}
	if _, err := memStoreA.ImportArchiveDocument(ctx, &memory.ArchiveDocument{
		ID: "doc-keep", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "sess-keep",
		Kind: "event_text", SourceFromSequence: 1, SourceToSequence: 1,
		Content: "quantum gardening telemetry blueprint for 2076", TrustLabel: "owner_input",
		CreatedAt: "2026-12-19T10:00:10Z",
	}); err != nil {
		t.Fatalf("seed doc-keep: %v", err)
	}
	if _, err := memStoreA.ImportArchiveDocument(ctx, &memory.ArchiveDocument{
		ID: "doc-forget", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "sess-forget",
		Kind: "event_text", SourceFromSequence: 1, SourceToSequence: 1,
		Content: "ephemeral secret session notes to forget", TrustLabel: "owner_input",
		CreatedAt: "2026-12-19T10:01:10Z",
	}); err != nil {
		t.Fatalf("seed doc-forget: %v", err)
	}

	profStoreA, err := profile.NewSQLiteStore(dbA)
	if err != nil {
		t.Fatalf("profile.NewSQLiteStore A: %v", err)
	}
	if _, err := profStoreA.ImportArchiveFact(ctx, &profile.ArchiveFact{
		ID: "fact-keep", OwnerID: principal.OwnerID, AgentID: "main",
		Category: "preference", FactKey: "editor", FactValue: "neovim", ValueDigest: "d_keep",
		Status: "active", Origin: "owner", OwnerVerified: true, Confidence: 1.0,
		ConfidencePolicyVersion: "v1", CreatedAt: "2026-12-19T10:00:20Z", UpdatedAt: "2026-12-19T10:00:20Z",
	}); err != nil {
		t.Fatalf("seed fact-keep: %v", err)
	}
	supersededTarget := "fact-keep"
	if _, err := profStoreA.ImportArchiveFact(ctx, &profile.ArchiveFact{
		ID: "fact-older", OwnerID: principal.OwnerID, AgentID: "main",
		Category: "preference", FactKey: "editor", FactValue: "vim", ValueDigest: "d_older",
		Status: "superseded", Origin: "owner", OwnerVerified: false, Confidence: 0.9,
		ConfidencePolicyVersion: "v1", CreatedAt: "2026-12-19T09:00:00Z", UpdatedAt: "2026-12-19T10:00:20Z",
	}); err != nil {
		t.Fatalf("seed fact-older: %v", err)
	}
	if err := profStoreA.UpdateArchiveFactLinks(ctx, principal.OwnerID, "fact-older", nil, &supersededTarget, nil, nil); err != nil {
		t.Fatalf("link fact-older -> fact-keep: %v", err)
	}
	interrupted, interruptedUntil := "fact-older", "2099-01-01T00:00:00Z"
	if err := profStoreA.UpdateArchiveFactLinks(ctx, principal.OwnerID, "fact-keep", nil, nil, &interrupted, &interruptedUntil); err != nil {
		t.Fatalf("link fact-keep -> fact-older: %v", err)
	}
	if _, err := profStoreA.ImportArchiveFact(ctx, &profile.ArchiveFact{
		ID: "fact-forget", OwnerID: principal.OwnerID, AgentID: "main",
		Category: "preference", FactKey: "old_city", FactValue: "atlantis", ValueDigest: "d_forget",
		Status: "active", Origin: "owner", OwnerVerified: true, Confidence: 1.0,
		ConfidencePolicyVersion: "v1", CreatedAt: "2026-12-19T10:01:20Z", UpdatedAt: "2026-12-19T10:01:20Z",
	}); err != nil {
		t.Fatalf("seed fact-forget: %v", err)
	}
	evID := "evt-keep-1"
	if _, err := profStoreA.ImportArchiveEvidence(ctx, &profile.ArchiveEvidence{
		ID: "ev-keep-1", FactID: "fact-keep", SourceEventID: &evID, SourceDigest: "sd1",
		ObservedAt: "2026-12-19T10:00:21Z",
	}); err != nil {
		t.Fatalf("seed ev-keep-1: %v", err)
	}

	goalStoreA, err := goals.NewSQLiteStore(dbA)
	if err != nil {
		t.Fatalf("goals.NewSQLiteStore A: %v", err)
	}
	if _, err := goalStoreA.ImportArchiveGoal(ctx, &goals.ArchiveGoal{
		ID: "goal-1", OwnerID: principal.OwnerID, AgentID: "main", Title: "Ship Archive", Intent: "Preserve truth",
		Status: "active", ConstraintsJSON: "[]", ResourceKeysJSON: "[]", RequiredDependenciesJSON: "[]",
		BudgetMicros: 1000, CreatedAt: "2026-12-19T10:00:25Z", UpdatedAt: "2026-12-19T10:00:25Z",
	}); err != nil {
		t.Fatalf("seed goal-1: %v", err)
	}
	if _, err := goalStoreA.ImportArchiveGoalEnvelope(ctx, &goals.ArchiveGoalEnvelope{
		ID: "genv-1", GoalID: "goal-1", Revision: 1, AllowedToolsJSON: "[]", AllowedRecipientsJSON: "[]",
		AllowedDomainsJSON: "[]", MaxBudgetMicros: 1000, MaxRuns: 1, MaxStepsPerRun: 5,
		Digest: "dig1", ApprovedBy: principal.OwnerID, ApprovedAt: "2026-12-19T10:00:26Z",
	}); err != nil {
		t.Fatalf("seed genv-1: %v", err)
	}
	if _, err := goalStoreA.ImportArchiveGoalPlan(ctx, &goals.ArchiveGoalPlan{
		ID: "gplan-1", GoalID: "goal-1", Revision: 1, Status: "active", Summary: "Plan 1",
		StepsJSON: "[]", WorkflowsJSON: "[]", WatchersJSON: "[]", ProposedEnvelopeJSON: "{}",
		RenderedPlan: "Step 1", PlanDigest: "pdig1", ExpansionReasonsJSON: "[]",
		CreatedAt: "2026-12-19T10:00:27Z", UpdatedAt: "2026-12-19T10:00:27Z",
	}); err != nil {
		t.Fatalf("seed gplan-1: %v", err)
	}

	artStoreA := storage.NewArtifactArchiveStore(dbA, artifactRootA)
	artBytes := []byte("archived blueprint attachment")
	artSum := sha256.Sum256(artBytes)
	artDigest := hex.EncodeToString(artSum[:])
	if _, err := artStoreA.ImportArtifact(ctx, &storage.ArchiveArtifact{
		ID: "art-keep", BlobDigest: artDigest, MediaType: "text/plain", ByteSize: int64(len(artBytes)),
		SessionID: "sess-keep", Filename: "blueprint.txt", MetadataJSON: "{}", CreatedAt: "2026-12-19T10:00:30Z",
	}, artBytes); err != nil {
		t.Fatalf("seed art-keep: %v", err)
	}

	cfgA := archive.Default()
	cfgA.KeyPath = sharedKeyDir
	modA, err := buildArchiveModule(&archiveModuleWiring{
		cfg:          cfgA,
		dataRoot:     dataRootA,
		artifactRoot: artifactRootA,
		db:           dbA,
		now:          clock,
	})
	if err != nil {
		t.Fatalf("buildArchiveModule A: %v", err)
	}

	enc := true
	archiveAPath := filepath.Join(t.TempDir(), "archive-a.aura")
	if _, err := modA.Service().Export(ctx, principal.OwnerID, &archive.ExportRequest{
		OutputPath: archiveAPath,
		Encrypted:  &enc,
	}); err != nil {
		t.Fatalf("Export Archive A: %v", err)
	}

	if _, err := modA.Service().Forget(ctx, principal.OwnerID, &archive.ForgetRequest{
		TargetKind: archive.TargetKindSession,
		TargetID:   "sess-forget",
		Reason:     "owner requested erasure",
	}); err != nil {
		t.Fatalf("Forget sess-forget: %v", err)
	}
	if _, err := modA.Service().Forget(ctx, principal.OwnerID, &archive.ForgetRequest{
		TargetKind: archive.TargetKindProfileFact,
		TargetID:   "fact-forget",
		Reason:     "outdated fact",
	}); err != nil {
		t.Fatalf("Forget fact-forget: %v", err)
	}

	archiveBPath := filepath.Join(t.TempDir(), "archive-b.aura")
	if _, err := modA.Service().Export(ctx, principal.OwnerID, &archive.ExportRequest{
		OutputPath: archiveBPath,
		Encrypted:  &enc,
	}); err != nil {
		t.Fatalf("Export Archive B: %v", err)
	}

	dataRootB := t.TempDir()
	artifactRootB := filepath.Join(dataRootB, "artifacts")
	dbB, err := sqlite.OpenAndMigrate(ctx, filepath.Join(dataRootB, "aura.db"), sqlite.Options{}, Migrations())
	if err != nil {
		t.Fatalf("OpenAndMigrate DB B: %v", err)
	}
	t.Cleanup(func() { _ = dbB.Close() })

	embedderV2 := &fixedModelEmbedder{fingerprint: "embed-model-v2-2035", dim: 8}
	memStoreB, err := memory.NewSQLiteStore(dbB, turnstore.NewSessionService(dbB))
	if err != nil {
		t.Fatalf("memory.NewSQLiteStore B: %v", err)
	}
	memSvcB, err := memory.NewService(memStoreB, nil, &memory.ServiceOptions{
		EmbeddingEnabled: true,
		Embedder:         embedderV2,
		Embedding: &memory.EmbeddingSettings{
			Fingerprint: embedderV2.Fingerprint(),
			Dimensions:  embedderV2.Dimensions(),
		},
		Vectors: memStoreB,
	})
	if err != nil {
		t.Fatalf("memory.NewService B: %v", err)
	}
	profStoreB, err := profile.NewSQLiteStoreWithEmbedding(dbB, &profile.EmbeddingOptions{
		Enabled:  true,
		Embedder: embedderV2,
		Settings: &profile.EmbeddingSettings{
			Fingerprint: embedderV2.Fingerprint(),
			Dimensions:  embedderV2.Dimensions(),
		},
	})
	if err != nil {
		t.Fatalf("profile.NewSQLiteStoreWithEmbedding B: %v", err)
	}

	cfgB := archive.Default()
	cfgB.KeyPath = sharedKeyDir
	modB, err := buildArchiveModule(&archiveModuleWiring{
		cfg:          cfgB,
		dataRoot:     dataRootB,
		artifactRoot: artifactRootB,
		db:           dbB,
		memorySvc:    memSvcB,
		profileStore: profStoreB,
		now:          clock,
	})
	if err != nil {
		t.Fatalf("buildArchiveModule B: %v", err)
	}

	if _, err := modB.Service().Import(ctx, "foreign-owner", &archive.ImportRequest{InputPath: archiveBPath}); err == nil || !fault.HasCode(err, archive.ErrorCodeForbidden) {
		t.Fatalf("expected foreign owner import to fail with archive_forbidden, got %v", err)
	}

	if _, err := modB.Service().Import(ctx, principal.OwnerID, &archive.ImportRequest{InputPath: archiveBPath}); err != nil {
		t.Fatalf("Import Archive B into clean DB: %v", err)
	}

	impA, err := modB.Service().Import(ctx, principal.OwnerID, &archive.ImportRequest{InputPath: archiveAPath})
	if err != nil {
		t.Fatalf("Import older Archive A into DB with B tombstones: %v", err)
	}
	if impA.SkippedTombstone < 3 {
		t.Fatalf("expected >= 3 skipped tombstoned records (session + doc + fact), got %d", impA.SkippedTombstone)
	}

	var count int
	if err := dbB.QueryRowContext(ctx, `SELECT COUNT(*) FROM session WHERE id = 'sess-forget'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("forgotten session resurrected: count=%d err=%v", count, err)
	}
	if err := dbB.QueryRowContext(ctx, `SELECT COUNT(*) FROM memory_document WHERE id = 'doc-forget'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("forgotten session memory doc resurrected: count=%d err=%v", count, err)
	}
	if err := dbB.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_fact WHERE id = 'fact-forget'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("forgotten profile fact resurrected: count=%d err=%v", count, err)
	}
	var restoredSuperseded string
	if err := dbB.QueryRowContext(ctx, `SELECT COALESCE(superseded_by_id, '') FROM profile_fact WHERE id = 'fact-older'`).Scan(&restoredSuperseded); err != nil || restoredSuperseded != "fact-keep" {
		t.Fatalf("two-pass profile_fact self-FK lost: got %q err=%v", restoredSuperseded, err)
	}
	var resumes, resumesUntil string
	if err := dbB.QueryRowContext(ctx, `SELECT COALESCE(resumes_id, ''), COALESCE(resumes_until, '') FROM profile_fact WHERE id = 'fact-keep'`).Scan(&resumes, &resumesUntil); err != nil ||
		resumes != interrupted || resumesUntil != interruptedUntil {
		t.Fatalf("what a temporary fact interrupts is lost: got %q until %q err=%v", resumes, resumesUntil, err)
	}
	if err := dbB.QueryRowContext(ctx, `SELECT COUNT(*) FROM goal_envelope WHERE id = 'genv-1'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("goal_envelope not restored: count=%d err=%v", count, err)
	}
	if err := dbB.QueryRowContext(ctx, `SELECT COUNT(*) FROM goal_plan WHERE id = 'gplan-1'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("goal_plan not restored: count=%d err=%v", count, err)
	}
	if err := dbB.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_evidence WHERE id = 'ev-keep-1'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("profile_evidence not restored: count=%d err=%v", count, err)
	}

	impAgain, err := modB.Service().Import(ctx, principal.OwnerID, &archive.ImportRequest{InputPath: archiveAPath})
	if err != nil {
		t.Fatalf("idempotent re-import Archive A: %v", err)
	}
	if impAgain.SessionsImported != 0 || impAgain.MemoryImported != 0 || impAgain.ProfileImported != 0 {
		t.Fatalf("expected idempotent re-import to insert 0 duplicates, got %+v", impAgain)
	}

	rebuildRes, err := modB.Service().RebuildIndices(ctx, principal.OwnerID, &archive.RebuildIndicesRequest{BatchSize: 10})
	if err != nil {
		t.Fatalf("RebuildIndices: %v", err)
	}
	if !rebuildRes.MemoryFTSRebuilt || !rebuildRes.ProfileFTSRebuilt || rebuildRes.MemoryEmbeddingsRebuilt != 1 || rebuildRes.ProfileEmbeddingsRebuilt != 1 {
		t.Fatalf("unexpected rebuild result: %+v", rebuildRes)
	}

	var storedFP string
	if err := dbB.QueryRowContext(ctx, `SELECT fingerprint FROM memory_embedding WHERE document_id = 'doc-keep'`).Scan(&storedFP); err != nil || storedFP != embedderV2.Fingerprint() {
		t.Fatalf("rebuilt memory_embedding fingerprint = %q (err=%v), want %q", storedFP, err, embedderV2.Fingerprint())
	}

	hits, err := memSvcB.Search(ctx, &memory.SearchRequest{
		OwnerID:        principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentIDs:       []string{"main"},
		Query:          "quantum gardening blueprint",
		Now:            clock(),
		Limit:          5,
	})
	if err != nil || len(hits) != 1 || hits[0].ID != "doc-keep" {
		t.Fatalf("memory Search after rebuild: hits=%+v err=%v", hits, err)
	}
	rawHit, err := json.Marshal(hits[0])
	if err != nil || !strings.Contains(string(rawHit), "doc-keep") {
		t.Fatalf("unexpected hit payload: %s (err=%v)", string(rawHit), err)
	}

	dataRootC := t.TempDir()
	artifactRootC := filepath.Join(dataRootC, "artifacts")
	dbC, err := sqlite.OpenAndMigrate(ctx, filepath.Join(dataRootC, "aura.db"), sqlite.Options{}, Migrations())
	if err != nil {
		t.Fatalf("OpenAndMigrate DB C: %v", err)
	}
	t.Cleanup(func() { _ = dbC.Close() })
	cfgC := archive.Default()
	cfgC.KeyPath = sharedKeyDir
	modC, err := buildArchiveModule(&archiveModuleWiring{
		cfg:          cfgC,
		dataRoot:     dataRootC,
		artifactRoot: artifactRootC,
		db:           dbC,
		now:          clock,
	})
	if err != nil {
		t.Fatalf("buildArchiveModule C: %v", err)
	}
	if _, err := modC.Service().Import(ctx, principal.OwnerID, &archive.ImportRequest{InputPath: archiveAPath}); err != nil {
		t.Fatalf("Import Archive A into DB C: %v", err)
	}
	retroRes, err := modC.Service().Import(ctx, principal.OwnerID, &archive.ImportRequest{InputPath: archiveBPath})
	if err != nil {
		t.Fatalf("Import Archive B into DB C for retroactive purge: %v", err)
	}
	if retroRes.RetroactivelyPurged != 2 {
		t.Fatalf("expected 2 retroactively purged targets (session + fact), got %d", retroRes.RetroactivelyPurged)
	}
	if err := dbC.QueryRowContext(ctx, `SELECT COUNT(*) FROM session WHERE id = 'sess-forget'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("expected sess-forget retroactively purged in DB C, got count=%d err=%v", count, err)
	}
	if err := dbC.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_fact WHERE id = 'fact-forget'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("expected fact-forget retroactively purged in DB C, got count=%d err=%v", count, err)
	}
}

func TestArchiveForgetOrderedFKCascade(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	dataRoot := t.TempDir()
	artifactRoot := filepath.Join(dataRoot, "artifacts")
	db, err := sqlite.OpenAndMigrate(ctx, filepath.Join(dataRoot, "fk.db"), sqlite.Options{}, Migrations())
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	turnStore := turnstore.NewTurnStore(db)
	if _, err := turnStore.ImportArchiveSession(ctx, &turnstore.ArchiveSession{
		ID: "sess-parent", OwnerID: principal.OwnerID, AgentID: "main", MetadataJSON: "{}",
		CreatedAt: "2026-12-19T10:00:00Z", UpdatedAt: "2026-12-19T10:00:00Z",
	}); err != nil {
		t.Fatalf("seed sess-parent: %v", err)
	}
	if _, err := turnStore.ImportArchiveSession(ctx, &turnstore.ArchiveSession{
		ID: "sess-child", OwnerID: principal.OwnerID, AgentID: "main", MetadataJSON: "{}",
		CreatedAt: "2026-12-19T10:01:00Z", UpdatedAt: "2026-12-19T10:01:00Z",
	}); err != nil {
		t.Fatalf("seed sess-child: %v", err)
	}
	if _, err := turnStore.ImportArchiveEvent(ctx, &turnstore.ArchiveEvent{
		ID: "evt-parent-1", SessionID: "sess-parent", Sequence: 1, TurnID: "t1", InvocationID: "i1",
		Author: "user", Kind: "turn.message", SchemaVersion: 1, PayloadJSON: `{"text":"hello"}`,
		CreatedAt: "2026-12-19T10:00:01Z",
	}); err != nil {
		t.Fatalf("seed evt-parent-1: %v", err)
	}
	if _, err := turnStore.ImportArchiveSessionFork(ctx, &turnstore.ArchiveSessionFork{
		ID: "fork-1", SourceSessionID: "sess-parent", ChildSessionID: "sess-child",
		SourceSequence: 1, SourceEventDigest: "dig-1", CreatedAt: "2026-12-19T10:01:00Z",
	}); err != nil {
		t.Fatalf("seed fork-1: %v", err)
	}

	profStore, err := profile.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("profile.NewSQLiteStore: %v", err)
	}
	if _, err := profStore.ImportArchiveFact(ctx, &profile.ArchiveFact{
		ID: "fact-1", OwnerID: principal.OwnerID, AgentID: "main",
		Category: "preference", FactKey: "tea", FactValue: "sencha", ValueDigest: "d1",
		Status: "active", Origin: "owner", OwnerVerified: true, Confidence: 1.0,
		ConfidencePolicyVersion: "v1", CreatedAt: "2026-12-19T10:00:02Z", UpdatedAt: "2026-12-19T10:00:02Z",
	}); err != nil {
		t.Fatalf("seed fact-1: %v", err)
	}
	srcEvent := "evt-parent-1"
	if _, err := profStore.ImportArchiveEvidence(ctx, &profile.ArchiveEvidence{
		ID: "ev-restrict-1", FactID: "fact-1", SourceEventID: &srcEvent, SourceDigest: "sd1",
		ObservedAt: "2026-12-19T10:00:03Z",
	}); err != nil {
		t.Fatalf("seed ev-restrict-1: %v", err)
	}

	artStore := storage.NewArtifactArchiveStore(db, artifactRoot)
	blobBytes := []byte("blob to be unlinked post-commit")
	blobSum := sha256.Sum256(blobBytes)
	blobDigest := hex.EncodeToString(blobSum[:])
	if _, err := artStore.ImportArtifact(ctx, &storage.ArchiveArtifact{
		ID: "art-parent-1", BlobDigest: blobDigest, MediaType: "text/plain", ByteSize: int64(len(blobBytes)),
		SessionID: "sess-parent", Filename: "f.txt", MetadataJSON: "{}", CreatedAt: "2026-12-19T10:00:04Z",
	}, blobBytes); err != nil {
		t.Fatalf("seed art-parent-1: %v", err)
	}
	blobDiskPath := filepath.Join(artifactRoot, "blobs", blobDigest[:2], blobDigest)
	if _, err := os.Stat(blobDiskPath); err != nil {
		t.Fatalf("expected seeded blob on disk: %v", err)
	}

	mod, err := buildArchiveModule(&archiveModuleWiring{
		cfg:          archive.Default(),
		dataRoot:     dataRoot,
		artifactRoot: artifactRoot,
		db:           db,
	})
	if err != nil {
		t.Fatalf("buildArchiveModule: %v", err)
	}

	prevRes, err := mod.Service().PreviewForget(ctx, principal.OwnerID, &archive.ForgetRequest{
		TargetKind: archive.TargetKindSession,
		TargetID:   "sess-parent",
	})
	if err != nil {
		t.Fatalf("PreviewForget: %v", err)
	}
	if len(prevRes.AffectedChildForkIDs) != 1 || prevRes.AffectedChildForkIDs[0] != "sess-child" {
		t.Fatalf("expected affected child fork [sess-child], got %+v", prevRes.AffectedChildForkIDs)
	}

	fRes, err := mod.Service().Forget(ctx, principal.OwnerID, &archive.ForgetRequest{
		TargetKind: archive.TargetKindSession,
		TargetID:   "sess-parent",
		Reason:     "ordered FK cascade test",
	})
	if err != nil {
		t.Fatalf("Forget sess-parent with ON DELETE RESTRICT dependents: %v", err)
	}
	if !fRes.Purged {
		t.Fatal("expected Purged=true")
	}

	var cnt int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM session WHERE id = 'sess-parent'`).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("sess-parent still exists: cnt=%d err=%v", cnt, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM blob WHERE digest = ?`, blobDigest).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("unreferenced blob row still exists: cnt=%d err=%v", cnt, err)
	}
	if _, err := os.Stat(blobDiskPath); !os.IsNotExist(err) {
		t.Fatalf("expected unreferenced blob file to be unlinked post-commit, stat err=%v", err)
	}
}

func TestArchiveMigrationFromV84(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	allSchemas := Schemas()
	baseSchemas := make([]sqlite.SchemaOwner, 0, len(allSchemas)-1)
	for _, s := range allSchemas {
		if s.SchemaName() == "archive" {
			continue
		}
		baseSchemas = append(baseSchemas, s)
	}
	baseMigrations, err := sqlite.History(baseSchemas...)
	if err != nil {
		t.Fatalf("base sqlite.History: %v", err)
	}
	dbPath := filepath.Join(t.TempDir(), "v84-to-v85.db")
	baseDB, err := sqlite.OpenAndMigrate(ctx, dbPath, sqlite.Options{}, baseMigrations)
	if err != nil {
		t.Fatalf("OpenAndMigrate v84: %v", err)
	}
	if err := baseDB.Close(); err != nil {
		t.Fatalf("close v84 db: %v", err)
	}
	upgradedDB, err := sqlite.OpenAndMigrate(ctx, dbPath, sqlite.Options{}, Migrations())
	if err != nil {
		t.Fatalf("OpenAndMigrate v84->v85: %v", err)
	}
	t.Cleanup(func() { _ = upgradedDB.Close() })
	var tableCount int
	if err := upgradedDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('archive_tombstone', 'archive_audit_log')`).Scan(&tableCount); err != nil || tableCount != 2 {
		t.Fatalf("expected 2 archive tables after v84->v85 migration, got %d (err=%v)", tableCount, err)
	}
}

func TestArchiveRebuildIndicesThroughRegistry(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	dataRoot := t.TempDir()
	artifactRoot := filepath.Join(dataRoot, "artifacts")
	db, err := sqlite.OpenAndMigrate(ctx, filepath.Join(dataRoot, "reg.db"), sqlite.Options{}, Migrations())
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	mod, err := buildArchiveModule(&archiveModuleWiring{
		cfg:          archive.Default(),
		dataRoot:     dataRoot,
		artifactRoot: artifactRoot,
		db:           db,
	})
	if err != nil {
		t.Fatalf("buildArchiveModule: %v", err)
	}
	confirmer, err := operation.NewConfirmer(t.TempDir())
	if err != nil {
		t.Fatalf("operation.NewConfirmer: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	executor, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}
	broker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities: capabilitytest.Host(t),
		Effects:          executor,
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	reg, err := operation.NewRegistry([]operation.Catalog{archive.Catalog()}, mod.Bindings(), &operation.Deps{
		DB:        db,
		Effects:   executor,
		Tools:     broker,
		Confirmer: confirmer,
		Logger:    slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("operation.NewRegistry: %v", err)
	}

	for _, tc := range []struct {
		name    string
		surface operation.Surface
		idemKey string
	}{
		{name: "cli", surface: operation.SurfaceCLI, idemKey: "rebuild-cli-1"},
		{name: "owner_chat", surface: operation.SurfaceChat, idemKey: "rebuild-chat-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rawInput := json.RawMessage(`{"batch_size":10}`)
			res, err := reg.Invoke(ctx, "archive.rebuild-indices", &operation.Call{
				Caller: operation.Caller{
					Surface:     tc.surface,
					Class:       principal.ClassOwner,
					PrincipalID: principal.OwnerID,
					Direct:      tc.surface == operation.SurfaceChat,
				},
				Input:          rawInput,
				IdempotencyKey: tc.idemKey,
				RequestDigest:  operation.Digest(rawInput),
			})
			if err != nil {
				t.Fatalf("Invoke(%s): %v", tc.name, err)
			}
			var out archive.RebuildIndicesResult
			if err := json.Unmarshal(res.Data, &out); err != nil {
				t.Fatalf("decode result: %v", err)
			}
			if !out.MemoryFTSRebuilt || !out.ProfileFTSRebuilt {
				t.Fatalf("expected FTS rebuilt flags true on %s, got %+v", tc.name, out)
			}
			replayRes, err := reg.Invoke(ctx, "archive.rebuild-indices", &operation.Call{
				Caller: operation.Caller{
					Surface:     tc.surface,
					Class:       principal.ClassOwner,
					PrincipalID: principal.OwnerID,
					Direct:      tc.surface == operation.SurfaceChat,
				},
				Input:          rawInput,
				IdempotencyKey: tc.idemKey,
				RequestDigest:  operation.Digest(rawInput),
			})
			if err != nil {
				t.Fatalf("Invoke replay(%s): %v", tc.name, err)
			}
			if string(replayRes.Data) != string(res.Data) {
				t.Fatalf("replay(%s) data mismatch: got %s want %s", tc.name, string(replayRes.Data), string(res.Data))
			}
		})
	}
}
