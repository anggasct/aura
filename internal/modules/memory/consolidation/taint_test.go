package consolidation_test

import (
	"context"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/memory/consolidation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type stubTaintSpanReader struct {
	taintedSessions map[string]bool
}

func (r *stubTaintSpanReader) HasTaintInSpan(_ context.Context, _, sessionID string, _, _ int64) (bool, error) {
	return r.taintedSessions[sessionID], nil
}

func TestRelationContradictionAndTaintQuarantine(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openConsolidationTestDB(t)
	store, err := consolidation.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	entities := &testEntityStore{db: db}
	alice, err := entities.UpsertEntity(ctx, principal.OwnerID, "main", &consolidation.EntityInput{
		Kind: "person",
		Name: "Alice",
	})
	if err != nil {
		t.Fatalf("UpsertEntity: %v", err)
	}

	t1 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

	rel1, contr, err := store.UpsertRelation(ctx, &consolidation.Relation{
		OwnerID:         principal.OwnerID,
		AgentID:         "main",
		SubjectEntityID: alice.ID,
		Predicate:       "lives_in",
		ObjectLiteral:   "Jakarta",
		Confidence:      0.9,
		Tainted:         false,
		ValidFrom:       t1,
		SourceDocIDs:    []string{"doc-1"},
	}, t1)
	if err != nil || contr != 0 {
		t.Fatalf("UpsertRelation #1: contr=%d err=%v", contr, err)
	}

	relTainted, contrTainted, err := store.UpsertRelation(ctx, &consolidation.Relation{
		OwnerID:         principal.OwnerID,
		AgentID:         "main",
		SubjectEntityID: alice.ID,
		Predicate:       "lives_in",
		ObjectLiteral:   "PoisonedCity",
		Confidence:      0.95,
		Tainted:         true,
		ValidFrom:       t2,
		SourceDocIDs:    []string{"doc-tainted"},
	}, t2)
	if err != nil {
		t.Fatalf("UpsertRelation tainted: %v", err)
	}
	if contrTainted != 0 {
		t.Fatalf("tainted relation must NEVER supersede untainted relation, got contr=%d", contrTainted)
	}
	if !relTainted.Tainted {
		t.Fatal("expected tainted relation to remain tainted=true")
	}

	cleanActive, err := store.ListRelations(ctx, &consolidation.RelationFilter{
		OwnerID:   principal.OwnerID,
		AgentIDs:  []string{"main"},
		CleanOnly: true,
	})
	if err != nil {
		t.Fatalf("ListRelations clean: %v", err)
	}
	if len(cleanActive) != 1 || cleanActive[0].ObjectLiteral != "Jakarta" || cleanActive[0].SupersededBy != "" {
		t.Fatalf("expected Jakarta active and untainted, got %+v", cleanActive)
	}

	rel2, contr2, err := store.UpsertRelation(ctx, &consolidation.Relation{
		OwnerID:         principal.OwnerID,
		AgentID:         "main",
		SubjectEntityID: alice.ID,
		Predicate:       "lives_in",
		ObjectLiteral:   "Tokyo",
		Confidence:      0.95,
		Tainted:         false,
		ValidFrom:       t3,
		SourceDocIDs:    []string{"doc-2"},
	}, t3)
	if err != nil {
		t.Fatalf("UpsertRelation #2: %v", err)
	}
	if contr2 < 1 {
		t.Fatalf("expected newer untainted relation to supersede older relation, got contr=%d", contr2)
	}

	allHist, err := store.ListRelations(ctx, &consolidation.RelationFilter{
		OwnerID:           principal.OwnerID,
		AgentIDs:          []string{"main"},
		IncludeHistorical: true,
		CleanOnly:         true,
	})
	if err != nil {
		t.Fatalf("ListRelations historical: %v", err)
	}
	if len(allHist) != 2 {
		t.Fatalf("expected 2 clean relations (active Tokyo + superseded Jakarta), got %d", len(allHist))
	}
	foundOld := false
	for _, r := range allHist {
		if r.ID == rel1.ID {
			foundOld = true
			if r.SupersededBy != rel2.ID || r.ValidUntil == nil || !r.ValidUntil.Equal(t3) {
				t.Fatalf("old relation not closed properly: %+v", r)
			}
		}
	}
	if !foundOld {
		t.Fatal("historical relation rel1 missing from history")
	}
}

func TestPlaybookTrajectorySpanTaintCheck(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openConsolidationTestDB(t)
	store, err := consolidation.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	epReader := &stubEpisodeReader{
		episodes: map[string][]consolidation.Episode{
			"main": {
				{ID: "ep-1", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "sess-clean-1", FromSequence: 1, ToSequence: 5, Content: "deploy flow", Tainted: false, CreatedAt: now.Add(-2 * time.Hour)},
				{ID: "ep-2", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "sess-tainted-2", FromSequence: 1, ToSequence: 8, Content: "deploy flow", Tainted: false, CreatedAt: now.Add(-1 * time.Hour)},
			},
		},
	}
	taintSpan := &stubTaintSpanReader{
		taintedSessions: map[string]bool{
			"sess-tainted-2": true,
		},
	}
	caller := &stubCaller{
		fn: func(_ context.Context, _ *consolidation.ExtractionInput) (consolidation.ExtractionResult, error) {
			return consolidation.ExtractionResult{
				Playbooks: []consolidation.ExtractedPlaybook{
					{
						Slug:             "deploy-service",
						Title:            "Deploy Service",
						TriggerPattern:   "deploy service",
						Steps:            []consolidation.PlaybookStep{{Tool: "shell", Summary: "run deploy"}},
						SourceSessionIDs: []string{"sess-clean-1", "sess-tainted-2"},
					},
				},
			}, nil
		},
	}

	cfg := consolidation.Default()
	cfg.Enabled = true
	cfg.ExtractPlaybooks = true

	svc, err := consolidation.NewService(&consolidation.ServiceDeps{
		Config:    cfg,
		Store:     store,
		Episodes:  epReader,
		Entities:  &testEntityStore{db: db},
		TaintSpan: taintSpan,
		Caller:    caller,
		Now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if _, err := svc.RunOnce(ctx, &consolidation.RunRequest{
		OwnerID:     principal.OwnerID,
		TriggerKind: consolidation.TriggerManual,
		IgnoreIdle:  true,
	}); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}

	pb, found, err := store.GetPlaybook(ctx, principal.OwnerID, "deploy-service")
	if err != nil || !found {
		t.Fatalf("GetPlaybook: found=%v err=%v", found, err)
	}
	if !pb.Tainted {
		t.Fatalf("expected trajectory-span taint check to stamp playbook tainted=true, got %+v", pb)
	}
	if pb.Status != consolidation.PlaybookStatusQuarantined {
		t.Fatalf("expected quarantined status, got %q", pb.Status)
	}

	cleanList, err := store.ListPlaybooks(ctx, &consolidation.PlaybookFilter{
		OwnerID:   principal.OwnerID,
		CleanOnly: true,
	})
	if err != nil {
		t.Fatalf("ListPlaybooks clean: %v", err)
	}
	if len(cleanList) != 0 {
		t.Fatalf("clean recall must exclude tainted playbooks, got %+v", cleanList)
	}
}
