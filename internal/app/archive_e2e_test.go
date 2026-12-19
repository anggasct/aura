package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/archive"
	"github.com/anggasct/aura/internal/modules/memory"
	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/platform/embedding"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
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
	if _, err := profStoreA.ImportArchiveFact(ctx, &profile.ArchiveFact{
		ID: "fact-forget", OwnerID: principal.OwnerID, AgentID: "main",
		Category: "preference", FactKey: "old_city", FactValue: "atlantis", ValueDigest: "d_forget",
		Status: "active", Origin: "owner", OwnerVerified: true, Confidence: 1.0,
		ConfidencePolicyVersion: "v1", CreatedAt: "2026-12-19T10:01:20Z", UpdatedAt: "2026-12-19T10:01:20Z",
	}); err != nil {
		t.Fatalf("seed fact-forget: %v", err)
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
	cfgA.KeyDirectory = sharedKeyDir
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
	archiveAPath := filepath.Join(t.TempDir(), "archive-a.tar")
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

	archiveBPath := filepath.Join(t.TempDir(), "archive-b.tar")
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
	cfgB.KeyDirectory = sharedKeyDir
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
	if err := dbB.QueryRowContext(ctx, `SELECT COUNT(*) FROM memory_document WHERE id = 'doc-keep'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected surviving doc-keep=1, got count=%d err=%v", count, err)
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
	if !rebuildRes.MemoryFTSRebuilt || !rebuildRes.ProfileFTSRebuilt {
		t.Fatalf("expected FTS5 rebuilt flags true, got %+v", rebuildRes)
	}
	if rebuildRes.MemoryEmbeddingsRebuilt != 1 {
		t.Fatalf("expected 1 memory embedding rebuilt under new model, got %d", rebuildRes.MemoryEmbeddingsRebuilt)
	}
	if rebuildRes.ProfileEmbeddingsRebuilt != 1 {
		t.Fatalf("expected 1 profile embedding rebuilt under new model, got %d", rebuildRes.ProfileEmbeddingsRebuilt)
	}

	var storedFP string
	if err := dbB.QueryRowContext(ctx, `SELECT fingerprint FROM memory_embedding WHERE document_id = 'doc-keep'`).Scan(&storedFP); err != nil {
		t.Fatalf("query rebuilt memory_embedding fingerprint: %v", err)
	}
	if storedFP != embedderV2.Fingerprint() {
		t.Fatalf("rebuilt memory_embedding fingerprint = %q, want %q", storedFP, embedderV2.Fingerprint())
	}

	hits, err := memSvcB.Search(ctx, &memory.SearchRequest{
		OwnerID:        principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentIDs:       []string{"main"},
		Query:          "quantum gardening blueprint",
		Now:            clock(),
		Limit:          5,
	})
	if err != nil {
		t.Fatalf("memory Search after rebuild: %v", err)
	}
	if len(hits) != 1 || hits[0].ID != "doc-keep" {
		t.Fatalf("expected search recall to return [doc-keep], got %+v", hits)
	}

	rawHit, err := json.Marshal(hits[0])
	if err != nil {
		t.Fatalf("marshal hit: %v", err)
	}
	if !strings.Contains(string(rawHit), "doc-keep") {
		t.Fatalf("unexpected hit payload: %s", string(rawHit))
	}

	dataRootC := t.TempDir()
	artifactRootC := filepath.Join(dataRootC, "artifacts")
	dbC, err := sqlite.OpenAndMigrate(ctx, filepath.Join(dataRootC, "aura.db"), sqlite.Options{}, Migrations())
	if err != nil {
		t.Fatalf("OpenAndMigrate DB C: %v", err)
	}
	t.Cleanup(func() { _ = dbC.Close() })
	cfgC := archive.Default()
	cfgC.KeyDirectory = sharedKeyDir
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
