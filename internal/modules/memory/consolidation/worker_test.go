package consolidation_test

import (
	"context"
	"database/sql"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/memory/consolidation"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/usage"
)

type stubIdleTracker struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func (s *stubIdleTracker) LastInteractiveTurn(_ context.Context, ownerID string) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.last[ownerID]
	return t, ok
}

type stubEpisodeReader struct {
	mu       sync.Mutex
	episodes map[string][]consolidation.Episode
}

func (r *stubEpisodeReader) ListEpisodeScopes(_ context.Context, _ string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.episodes))
	for agent := range r.episodes {
		out = append(out, agent)
	}
	slices.Sort(out)
	return out, nil
}

func (r *stubEpisodeReader) ListEpisodesSince(_ context.Context, _, agentID string, afterCreatedAt time.Time, afterID string, limit int) ([]consolidation.Episode, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	all := r.episodes[agentID]
	out := make([]consolidation.Episode, 0, len(all))
	for i := range all {
		ep := all[i]
		if !afterCreatedAt.IsZero() {
			if ep.CreatedAt.Before(afterCreatedAt) || (ep.CreatedAt.Equal(afterCreatedAt) && ep.ID <= afterID) {
				continue
			}
		}
		out = append(out, ep)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

type stubCaller struct {
	fn func(ctx context.Context, input *consolidation.ExtractionInput) (consolidation.ExtractionResult, error)
}

func (c *stubCaller) Extract(ctx context.Context, input *consolidation.ExtractionInput) (consolidation.ExtractionResult, error) {
	return c.fn(ctx, input)
}

type stubStage1 struct {
	pools []string
	fn    func(ctx context.Context) error
}

func (s *stubStage1) ConsolidateStage1(ctx context.Context, _ string, _ []string) error {
	if attr, ok := usage.AttributionFromContext(ctx); ok {
		s.pools = append(s.pools, attr.BudgetPool)
	}
	if s.fn != nil {
		return s.fn(ctx)
	}
	return nil
}

func newTestUsageLedger(t *testing.T, db *sql.DB, now time.Time, consDaily, consMonthly int64) *usage.Ledger {
	t.Helper()
	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:            "aux",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  1000000000,
		MicrosPerMillionOutputTokens: 1000000000,
		MaxReservationRate:           100,
		EffectiveFrom:                time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("Put price: %v", err)
	}
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices:   prices,
		Currency: "USD",
		Pools: &usage.PoolCaps{
			ConsolidationDailyMicros:   consDaily,
			ConsolidationMonthlyMicros: consMonthly,
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}
	return ledger
}

func TestSleepTimeWorkerIdleGateAndSameSecondWatermark(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openConsolidationTestDB(t)
	store, err := consolidation.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	sameSec := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	epReader := &stubEpisodeReader{
		episodes: map[string][]consolidation.Episode{
			"main": {
				{ID: "doc-a", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "s1", Content: "Alice uses Go", CreatedAt: sameSec},
				{ID: "doc-b", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "s1", Content: "Alice lives in Tokyo", CreatedAt: sameSec},
				{ID: "doc-c", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "s1", Content: "Alice builds Aura", CreatedAt: sameSec},
			},
		},
	}
	idle := &stubIdleTracker{
		last: map[string]time.Time{
			principal.OwnerID: now.Add(-10 * time.Minute),
		},
	}
	var seenBatches [][]string
	caller := &stubCaller{
		fn: func(_ context.Context, in *consolidation.ExtractionInput) (consolidation.ExtractionResult, error) {
			ids := make([]string, 0, len(in.Episodes))
			for _, ep := range in.Episodes {
				ids = append(ids, ep.ID)
			}
			seenBatches = append(seenBatches, ids)
			return consolidation.ExtractionResult{
				Relations: []consolidation.ExtractedRelation{
					{
						SubjectKind:   "person",
						SubjectName:   "Alice",
						Predicate:     "note_" + ids[0],
						ObjectLiteral: "val_" + ids[0],
						Confidence:    0.9,
						SourceDocIDs:  ids,
					},
				},
			}, nil
		},
	}

	cfg := consolidation.Default()
	cfg.Enabled = true
	cfg.IdleWindow = configkit.Duration(30 * time.Minute)
	cfg.BatchSize = 2

	svc, err := consolidation.NewService(&consolidation.ServiceDeps{
		Config:   cfg,
		Store:    store,
		Episodes: epReader,
		Entities: &testEntityStore{db: db},
		Caller:   caller,
		Idle:     idle,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	sum, err := svc.RunOnce(ctx, &consolidation.RunRequest{
		OwnerID:     principal.OwnerID,
		TriggerKind: consolidation.TriggerIdle,
	})
	if err != nil {
		t.Fatalf("RunOnce while active: %v", err)
	}
	if !sum.SkippedIdle || len(seenBatches) != 0 {
		t.Fatalf("expected idle gate skip, got summary=%+v batches=%v", sum, seenBatches)
	}

	idle.mu.Lock()
	idle.last[principal.OwnerID] = now.Add(-45 * time.Minute)
	idle.mu.Unlock()

	sum1, err := svc.RunOnce(ctx, &consolidation.RunRequest{
		OwnerID:     principal.OwnerID,
		TriggerKind: consolidation.TriggerIdle,
	})
	if err != nil {
		t.Fatalf("RunOnce batch 1: %v", err)
	}
	if sum1.DocsScanned != 2 {
		t.Fatalf("batch 1 docs_scanned = %d, want 2", sum1.DocsScanned)
	}

	sum2, err := svc.RunOnce(ctx, &consolidation.RunRequest{
		OwnerID:     principal.OwnerID,
		TriggerKind: consolidation.TriggerIdle,
	})
	if err != nil {
		t.Fatalf("RunOnce batch 2: %v", err)
	}
	if sum2.DocsScanned != 1 {
		t.Fatalf("batch 2 docs_scanned = %d, want 1", sum2.DocsScanned)
	}

	sum3, err := svc.RunOnce(ctx, &consolidation.RunRequest{
		OwnerID:     principal.OwnerID,
		TriggerKind: consolidation.TriggerIdle,
	})
	if err != nil {
		t.Fatalf("RunOnce batch 3: %v", err)
	}
	if sum3.DocsScanned != 0 {
		t.Fatalf("batch 3 docs_scanned = %d, want 0", sum3.DocsScanned)
	}

	if len(seenBatches) != 2 || !slices.Equal(seenBatches[0], []string{"doc-a", "doc-b"}) || !slices.Equal(seenBatches[1], []string{"doc-c"}) {
		t.Fatalf("same-second watermark batches = %v, want [[doc-a doc-b] [doc-c]]", seenBatches)
	}
}

func TestConsolidationBudgetPoolIsolation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openConsolidationTestDB(t)
	store, err := consolidation.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	ledger := newTestUsageLedger(t, db, now, 4000, 20000)

	stage1 := &stubStage1{
		fn: func(callCtx context.Context) error {
			attr, _ := usage.AttributionFromContext(callCtx)
			res, err := ledger.Reserve(callCtx, &usage.ReserveRequest{
				InvocationID:             "stage1-inv",
				Attempt:                  1,
				ModelDefinitionID:        "aux",
				BudgetPool:               attr.BudgetPool,
				KnownInputTokens:         1,
				RequestedMaxOutputTokens: 1,
			})
			if err != nil {
				return err
			}
			_, err = ledger.Settle(callCtx, &usage.SettleRequest{
				ReservationID: res.ID,
				Usage:         usage.Usage{InputTokens: 1, OutputTokens: 1},
			})
			return err
		},
	}

	var stage2Pool string
	caller := &stubCaller{
		fn: func(callCtx context.Context, _ *consolidation.ExtractionInput) (consolidation.ExtractionResult, error) {
			attr, _ := usage.AttributionFromContext(callCtx)
			stage2Pool = attr.BudgetPool
			res, err := ledger.Reserve(callCtx, &usage.ReserveRequest{
				InvocationID:             "stage2-inv",
				Attempt:                  1,
				ModelDefinitionID:        "aux",
				BudgetPool:               attr.BudgetPool,
				KnownInputTokens:         1,
				RequestedMaxOutputTokens: 1,
			})
			if err != nil {
				return consolidation.ExtractionResult{}, err
			}
			if _, err := ledger.Settle(callCtx, &usage.SettleRequest{
				ReservationID: res.ID,
				Usage:         usage.Usage{InputTokens: 1, OutputTokens: 1},
			}); err != nil {
				return consolidation.ExtractionResult{}, err
			}
			return consolidation.ExtractionResult{}, nil
		},
	}

	epReader := &stubEpisodeReader{
		episodes: map[string][]consolidation.Episode{
			"main": {
				{ID: "doc-1", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "s1", Content: "One", CreatedAt: now.Add(-time.Hour)},
				{ID: "doc-2", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "s1", Content: "Two", CreatedAt: now.Add(-30 * time.Minute)},
			},
		},
	}

	cfg := consolidation.Default()
	cfg.Enabled = true
	cfg.BatchSize = 1

	svc, err := consolidation.NewService(&consolidation.ServiceDeps{
		Config:              cfg,
		Store:               store,
		Episodes:            epReader,
		Entities:            &testEntityStore{db: db},
		ProfileConsolidator: stage1,
		Budget:              ledger,
		Caller:              caller,
		Now:                 func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	sum1, err := svc.RunOnce(ctx, &consolidation.RunRequest{
		OwnerID:     principal.OwnerID,
		TriggerKind: consolidation.TriggerManual,
		IgnoreIdle:  true,
	})
	if err != nil {
		t.Fatalf("RunOnce #1: %v", err)
	}
	if sum1.BudgetPaused {
		t.Fatalf("expected first pass to succeed within 4000 micros, got %+v", sum1)
	}
	if len(stage1.pools) != 1 || stage1.pools[0] != usage.PoolConsolidation {
		t.Fatalf("stage 1 pools = %v, want [%s]", stage1.pools, usage.PoolConsolidation)
	}
	if stage2Pool != usage.PoolConsolidation {
		t.Fatalf("stage 2 pool = %q, want %q", stage2Pool, usage.PoolConsolidation)
	}

	sum2, err := svc.RunOnce(ctx, &consolidation.RunRequest{
		OwnerID:     principal.OwnerID,
		TriggerKind: consolidation.TriggerManual,
		IgnoreIdle:  true,
	})
	if err != nil {
		t.Fatalf("RunOnce #2: %v", err)
	}
	if !sum2.BudgetPaused {
		t.Fatalf("expected second pass to pause on exhausted consolidation pool, got %+v", sum2)
	}
	if len(sum2.Runs) == 0 || sum2.Runs[0].Status != consolidation.RunStatusBudgetPaused {
		t.Fatalf("expected run status budget_paused, got %+v", sum2.Runs)
	}

	chatRes, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "chat-unaffected",
		Attempt:                  1,
		ModelDefinitionID:        "aux",
		BudgetPool:               usage.PoolChat,
		KnownInputTokens:         1,
		RequestedMaxOutputTokens: 1,
	})
	if err != nil || chatRes.BudgetPool != usage.PoolChat {
		t.Fatalf("chat budget must remain unaffected when consolidation pool is exhausted: res=%+v err=%v", chatRes, err)
	}

	_, err = ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "cons-over",
		Attempt:                  1,
		ModelDefinitionID:        "aux",
		BudgetPool:               usage.PoolConsolidation,
		KnownInputTokens:         1,
		RequestedMaxOutputTokens: 1,
	})
	if !fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) {
		t.Fatalf("expected consolidation pool exhaustion error, got %v", err)
	}
}

func TestConsolidationFailClosedAndBatchResilience(t *testing.T) {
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
				{ID: "doc-clean", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "s1", Content: "Alice builds Aura", Tainted: false, CreatedAt: now.Add(-time.Hour)},
			},
		},
	}

	nilCallerSvc, err := consolidation.NewService(&consolidation.ServiceDeps{
		Config:   consolidation.Default(),
		Store:    store,
		Episodes: epReader,
		Entities: &testEntityStore{db: db},
		Caller:   nil,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService(nil caller): %v", err)
	}
	if _, err := nilCallerSvc.RunOnce(ctx, &consolidation.RunRequest{
		OwnerID:     principal.OwnerID,
		TriggerKind: consolidation.TriggerManual,
		IgnoreIdle:  true,
	}); !fault.HasCode(err, consolidation.ErrorCodeUnavailable) {
		t.Fatalf("RunOnce(nil caller) err = %v, want %s", err, consolidation.ErrorCodeUnavailable)
	}
	cur, found, err := store.GetCursor(ctx, principal.OwnerID, "main")
	if err != nil || !found || cur.LastDocID != "" {
		t.Fatalf("cursor must not advance when caller is nil: cur=%+v found=%v err=%v", cur, found, err)
	}

	cfg := consolidation.Default()
	cfg.Enabled = true
	cfg.ExtractPlaybooks = true
	resilientSvc, err := consolidation.NewService(&consolidation.ServiceDeps{
		Config:   cfg,
		Store:    store,
		Episodes: epReader,
		Entities: &testEntityStore{db: db},
		Caller: &stubCaller{
			fn: func(_ context.Context, _ *consolidation.ExtractionInput) (consolidation.ExtractionResult, error) {
				return consolidation.ExtractionResult{
					Relations: []consolidation.ExtractedRelation{
						{
							SubjectKind:   "person",
							SubjectName:   "Alice",
							Predicate:     "builds",
							ObjectLiteral: "Aura",
							Confidence:    0.9,
							SourceDocIDs:  []string{"unknown-doc-id"},
						},
					},
					Playbooks: []consolidation.ExtractedPlaybook{
						{
							Slug:             "",
							Title:            "Malformed",
							TriggerPattern:   "bad",
							Steps:            []consolidation.PlaybookStep{{Tool: "shell", Summary: "x"}},
							SourceSessionIDs: []string{"s1", "s2"},
						},
					},
				}, nil
			},
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService(resilient): %v", err)
	}
	sum, err := resilientSvc.RunOnce(ctx, &consolidation.RunRequest{
		OwnerID:     principal.OwnerID,
		TriggerKind: consolidation.TriggerManual,
		IgnoreIdle:  true,
	})
	if err != nil {
		t.Fatalf("RunOnce(resilient): %v", err)
	}
	if sum.RelationsUpserted != 1 {
		t.Fatalf("expected valid relation committed despite malformed playbook, got %+v", sum)
	}
	rels, err := store.ListRelations(ctx, &consolidation.RelationFilter{OwnerID: principal.OwnerID})
	if err != nil || len(rels) != 1 || !rels[0].Tainted {
		t.Fatalf("unknown source_doc_id must fail closed with tainted=true, got %+v (err=%v)", rels, err)
	}
}
