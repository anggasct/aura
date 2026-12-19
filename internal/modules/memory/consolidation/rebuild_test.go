package consolidation_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/memory/consolidation"
	"github.com/anggasct/aura/internal/platform/principal"
)

func TestGraphRebuildGenerationFencingAndPlaybookPreservation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openConsolidationTestDB(t)
	store, err := consolidation.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)

	pb, _, err := store.UpsertPlaybook(ctx, &consolidation.Playbook{
		OwnerID:          principal.OwnerID,
		AgentID:          "main",
		Slug:             "approved-pb",
		Title:            "Approved Playbook",
		TriggerPattern:   "deploy",
		Steps:            []consolidation.PlaybookStep{{Tool: "shell", Summary: "deploy"}},
		Tainted:          false,
		SourceSessionIDs: []string{"s1", "s2"},
	}, now)
	if err != nil {
		t.Fatalf("UpsertPlaybook: %v", err)
	}
	if _, err := store.SetPlaybookActive(ctx, principal.OwnerID, pb.ID, "bench-1", principal.OwnerID, now); err != nil {
		t.Fatalf("SetPlaybookActive: %v", err)
	}

	epReader := &stubEpisodeReader{
		episodes: map[string][]consolidation.Episode{
			"main": {
				{ID: "doc-1", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "s1", Content: "Alice builds Aura", CreatedAt: now.Add(-time.Hour)},
			},
		},
	}

	inFlightStarted := make(chan struct{})
	releaseInFlight := make(chan struct{})
	firstCall := true

	caller := &stubCaller{
		fn: func(callCtx context.Context, in *consolidation.ExtractionInput) (consolidation.ExtractionResult, error) {
			if firstCall {
				firstCall = false
				close(inFlightStarted)
				select {
				case <-callCtx.Done():
					return consolidation.ExtractionResult{}, callCtx.Err()
				case <-releaseInFlight:
				}
			}
			return consolidation.ExtractionResult{
				Relations: []consolidation.ExtractedRelation{
					{
						SubjectKind:  "person",
						SubjectName:  "Alice",
						Predicate:    "builds",
						ObjectKind:   "project",
						ObjectName:   "Aura",
						Confidence:   0.95,
						SourceDocIDs: []string{"doc-1"},
					},
				},
			}, nil
		},
	}

	cfg := consolidation.Default()
	cfg.Enabled = true
	svc, err := consolidation.NewService(&consolidation.ServiceDeps{
		Config:   cfg,
		Store:    store,
		Episodes: epReader,
		Entities: &testEntityStore{db: db},
		Caller:   caller,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	manualDone := make(chan consolidation.RunSummary, 1)
	go func() {
		sum, _ := svc.RunOnce(ctx, &consolidation.RunRequest{
			OwnerID:     principal.OwnerID,
			TriggerKind: consolidation.TriggerManual,
			IgnoreIdle:  true,
		})
		manualDone <- sum
	}()

	<-inFlightStarted

	rebuildSum, err := svc.RebuildGraph(ctx, principal.OwnerID, []string{"main"})
	if err != nil {
		t.Fatalf("RebuildGraph: %v", err)
	}
	close(releaseInFlight)
	manualSum := <-manualDone

	if !manualSum.Superseded {
		t.Fatalf("expected concurrent manual run to be fenced/superseded by rebuild, got %+v", manualSum)
	}
	if rebuildSum.RelationsUpserted != 1 {
		t.Fatalf("expected rebuild to regenerate 1 relation, got %+v", rebuildSum)
	}

	cur, found, err := store.GetCursor(ctx, principal.OwnerID, "main")
	if err != nil || !found || cur.Generation < 2 {
		t.Fatalf("expected generation >= 2 after rebuild, got cur=%+v found=%v err=%v", cur, found, err)
	}

	gotPB, found, err := store.GetPlaybook(ctx, principal.OwnerID, "approved-pb")
	if err != nil || !found || gotPB.Status != consolidation.PlaybookStatusActive {
		t.Fatalf("expected approved playbook preserved across rebuild, got pb=%+v found=%v err=%v", gotPB, found, err)
	}
}

func TestPartialAndCompleteSourceForgetCascade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openConsolidationTestDB(t)
	store, err := consolidation.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	entities := &testEntityStore{db: db}
	alice, err := entities.UpsertEntity(ctx, principal.OwnerID, "main", &consolidation.EntityInput{Kind: "person", Name: "Alice"})
	if err != nil {
		t.Fatalf("UpsertEntity: %v", err)
	}

	singleRel, _, err := store.UpsertRelation(ctx, &consolidation.Relation{
		OwnerID:         principal.OwnerID,
		AgentID:         "main",
		SubjectEntityID: alice.ID,
		Predicate:       "single_src",
		ObjectLiteral:   "only-doc-1",
		Confidence:      0.9,
		ValidFrom:       now,
		SourceDocIDs:    []string{"doc-1"},
	}, now)
	if err != nil {
		t.Fatalf("UpsertRelation single: %v", err)
	}
	multiRel, _, err := store.UpsertRelation(ctx, &consolidation.Relation{
		OwnerID:         principal.OwnerID,
		AgentID:         "main",
		SubjectEntityID: alice.ID,
		Predicate:       "multi_src",
		ObjectLiteral:   "both-docs",
		Confidence:      0.9,
		ValidFrom:       now,
		SourceDocIDs:    []string{"doc-1", "doc-2"},
	}, now)
	if err != nil {
		t.Fatalf("UpsertRelation multi: %v", err)
	}

	qPB, _, err := store.UpsertPlaybook(ctx, &consolidation.Playbook{
		OwnerID:          principal.OwnerID,
		AgentID:          "main",
		Slug:             "q-pb",
		Title:            "Quarantined PB",
		TriggerPattern:   "q",
		Steps:            []consolidation.PlaybookStep{{Tool: "shell", Summary: "s"}},
		SourceSessionIDs: []string{"sess-1"},
	}, now)
	if err != nil {
		t.Fatalf("UpsertPlaybook q: %v", err)
	}
	aPB, _, err := store.UpsertPlaybook(ctx, &consolidation.Playbook{
		OwnerID:          principal.OwnerID,
		AgentID:          "main",
		Slug:             "a-pb",
		Title:            "Active PB",
		TriggerPattern:   "a",
		Steps:            []consolidation.PlaybookStep{{Tool: "shell", Summary: "s"}},
		SourceSessionIDs: []string{"sess-1"},
	}, now)
	if err != nil {
		t.Fatalf("UpsertPlaybook a: %v", err)
	}
	if _, err := store.SetPlaybookActive(ctx, principal.OwnerID, aPB.ID, "b1", principal.OwnerID, now); err != nil {
		t.Fatalf("SetPlaybookActive: %v", err)
	}

	svc, err := consolidation.NewService(&consolidation.ServiceDeps{
		Config: consolidation.Default(),
		Store:  store,
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	res, err := svc.CascadeForget(ctx, principal.OwnerID, []string{"doc-1"}, []string{"sess-1"})
	if err != nil {
		t.Fatalf("CascadeForget: %v", err)
	}
	if res.RelationsDeleted != 1 || res.RelationsReverified != 1 {
		t.Fatalf("unexpected relation cascade result: %+v", res)
	}
	if res.PlaybooksDeleted != 1 || res.PlaybooksRetired != 1 {
		t.Fatalf("unexpected playbook cascade result: %+v", res)
	}

	rels, err := store.ListRelations(ctx, &consolidation.RelationFilter{OwnerID: principal.OwnerID, IncludeHistorical: true})
	if err != nil {
		t.Fatalf("ListRelations: %v", err)
	}
	if len(rels) != 1 || rels[0].ID != multiRel.ID || rels[0].ID == singleRel.ID {
		t.Fatalf("expected only multiRel surviving, got %+v", rels)
	}
	if !rels[0].NeedsReverify || slices.Contains(rels[0].SourceDocIDs, "doc-1") || !slices.Equal(rels[0].SourceDocIDs, []string{"doc-2"}) {
		t.Fatalf("multiRel not stripped/marked reverify properly: %+v", rels[0])
	}

	if _, found, err := store.GetPlaybook(ctx, principal.OwnerID, qPB.ID); err != nil || found {
		t.Fatalf("expected quarantined zero-source playbook deleted, found=%v err=%v", found, err)
	}
	gotActive, found, err := store.GetPlaybook(ctx, principal.OwnerID, aPB.ID)
	if err != nil || !found || gotActive.Status != consolidation.PlaybookStatusRetired || len(gotActive.SourceSessionIDs) != 0 {
		t.Fatalf("expected active zero-source playbook retired with empty sources, got %+v found=%v err=%v", gotActive, found, err)
	}
}
