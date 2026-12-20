package consolidation_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/memory"
	"github.com/anggasct/aura/internal/modules/memory/consolidation"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

type staticScopes map[string][]string

func (s staticScopes) RecallScope(agentID string) ([]string, bool) {
	v, ok := s[agentID]
	return v, ok
}

type stubBudgetReader struct {
	status *usage.Status
}

func (s *stubBudgetReader) PoolStatus(_ context.Context, _ string) (*usage.Status, error) {
	return s.status, nil
}

func TestGraphAndPlaybookReadResultTaint(t *testing.T) {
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
	if _, _, err := store.UpsertRelation(ctx, &consolidation.Relation{
		OwnerID:         principal.OwnerID,
		AgentID:         "main",
		SubjectEntityID: alice.ID,
		Predicate:       "note",
		ObjectLiteral:   "untrusted-fact",
		Confidence:      0.8,
		Tainted:         true,
		ValidFrom:       now,
		SourceDocIDs:    []string{"doc-t"},
	}, now); err != nil {
		t.Fatalf("UpsertRelation tainted: %v", err)
	}
	if _, _, err := store.UpsertPlaybook(ctx, &consolidation.Playbook{
		OwnerID:          principal.OwnerID,
		AgentID:          "main",
		Slug:             "tainted-pb",
		Title:            "Tainted PB",
		TriggerPattern:   "tainted",
		Steps:            []consolidation.PlaybookStep{{Tool: "shell", Summary: "run"}},
		Tainted:          true,
		SourceSessionIDs: []string{"s1", "s2"},
	}, now); err != nil {
		t.Fatalf("UpsertPlaybook tainted: %v", err)
	}

	svc, err := consolidation.NewService(&consolidation.ServiceDeps{
		Config:   consolidation.Default(),
		Store:    store,
		Entities: entities,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ops, err := consolidation.NewOperations(&consolidation.OperationDeps{
		Service: svc,
		Scopes:  staticScopes{"main": {"main"}},
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	byID := make(map[string]operation.Binding)
	for _, b := range ops.Bindings() {
		byID[b.ID] = b
	}

	graphCall := &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceAgent, AgentID: "main", PrincipalID: principal.OwnerID, Tainted: true},
		Input:  json.RawMessage(`{"limit":10}`),
	}
	graphRes, err := byID[consolidation.OperationGraphSearch].Handle(ctx, graphCall)
	if err != nil {
		t.Fatalf("graph-search tainted caller: %v", err)
	}
	if !consolidation.GraphRowsTaint(graphRes.Data) {
		t.Fatalf("expected GraphRowsTaint == true when tainted relation returned, payload=%s", graphRes.Data)
	}

	cleanGraphCall := &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceAgent, AgentID: "main", PrincipalID: principal.OwnerID, Tainted: false},
		Input:  json.RawMessage(`{"limit":10}`),
	}
	cleanGraphRes, err := byID[consolidation.OperationGraphSearch].Handle(ctx, cleanGraphCall)
	if err != nil {
		t.Fatalf("graph-search clean caller: %v", err)
	}
	if consolidation.GraphRowsTaint(cleanGraphRes.Data) {
		t.Fatalf("expected GraphRowsTaint == false when clean caller excludes tainted rows, payload=%s", cleanGraphRes.Data)
	}

	pbCall := &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceAgent, AgentID: "main", PrincipalID: principal.OwnerID, Tainted: true},
		Input:  json.RawMessage(`{"limit":10}`),
	}
	pbRes, err := byID[consolidation.OperationPlaybooksList].Handle(ctx, pbCall)
	if err != nil {
		t.Fatalf("playbooks-list tainted caller: %v", err)
	}
	if !consolidation.PlaybookRowsTaint(pbRes.Data) {
		t.Fatalf("expected PlaybookRowsTaint == true when tainted playbook returned, payload=%s", pbRes.Data)
	}

	if !consolidation.GraphRowsTaint(json.RawMessage(`not-json`)) {
		t.Fatal("GraphRowsTaint must fail closed on invalid JSON")
	}
	if !consolidation.PlaybookRowsTaint(json.RawMessage(`not-json`)) {
		t.Fatal("PlaybookRowsTaint must fail closed on invalid JSON")
	}
}

func TestConsolidationOperationCatalogAndConfigValidation(t *testing.T) {
	t.Parallel()
	descs := consolidation.Descriptors()
	if len(descs) != 6 {
		t.Fatalf("len(Descriptors()) = %d, want 6", len(descs))
	}
	byID := make(map[string]operation.Descriptor, len(descs))
	for _, d := range descs {
		byID[d.ID] = d
	}

	if d := byID[consolidation.OperationConsolidate]; d.Exposure != operation.ExposureOwner || d.Risk != operation.RiskChange || d.Commit != operation.CommitExternalIdempotent || !d.ReachesNetwork || d.Preview {
		t.Fatalf("unexpected memory.consolidate descriptor: %+v", d)
	}
	if d := byID[consolidation.OperationGraphSearch]; d.Exposure != operation.ExposureAgent || d.Risk != operation.RiskRead || d.Commit != operation.CommitNone || d.ResultTaint == nil {
		t.Fatalf("unexpected memory.graph-search descriptor: %+v", d)
	}
	if d := byID[consolidation.OperationGraphRebuild]; d.Exposure != operation.ExposureOwner || d.Risk != operation.RiskDestructive || d.Commit != operation.CommitExternalIdempotent || !d.ReachesNetwork || !d.Preview || d.Confirmation != operation.ConfirmPreviewUntilApply {
		t.Fatalf("unexpected memory.graph-rebuild descriptor: %+v", d)
	}
	if d := byID[consolidation.OperationPlaybooksList]; d.Exposure != operation.ExposureAgent || d.Risk != operation.RiskRead || d.Commit != operation.CommitNone || d.ResultTaint == nil {
		t.Fatalf("unexpected memory.playbooks-list descriptor: %+v", d)
	}
	if d := byID[consolidation.OperationPlaybooksApprove]; d.Exposure != operation.ExposureOwner || d.Risk != operation.RiskTrustGrant || d.Commit != operation.CommitTransactional || !d.Preview || d.Confirmation != operation.ConfirmPreviewWithCode {
		t.Fatalf("unexpected memory.playbooks-approve descriptor: %+v", d)
	}
	if d := byID[consolidation.OperationPlaybooksRetire]; d.Exposure != operation.ExposureOwner || d.Risk != operation.RiskChange || d.Commit != operation.CommitTransactional || d.Preview {
		t.Fatalf("unexpected memory.playbooks-retire descriptor: %+v", d)
	}

	cfg := consolidation.Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate(): %v", err)
	}
	badPoll := consolidation.Default()
	badPoll.PollInterval = configkit.Duration(time.Minute)
	if err := badPoll.Validate(); err == nil {
		t.Fatal("expected PollInterval < 5m validation error")
	}
	badBatch := consolidation.Default()
	badBatch.BatchSize = 0
	if err := badBatch.Validate(); err == nil {
		t.Fatal("expected BatchSize <= 0 validation error")
	}

	uCfg := usage.Default()
	if uCfg.ConsolidationDailyBudgetMicros != 500000 || uCfg.ConsolidationMonthlyBudgetMicros != 10000000 {
		t.Fatalf("unexpected default consolidation usage caps: daily=%d monthly=%d", uCfg.ConsolidationDailyBudgetMicros, uCfg.ConsolidationMonthlyBudgetMicros)
	}
	uCfg.ConsolidationDailyBudgetMicros = -1
	if err := uCfg.Validate(); err == nil {
		t.Fatal("expected negative consolidation_daily_budget_micros validation error")
	}
}

func TestConsolidationOperationsThroughRegistry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	history, err := sqlite.History(
		turnstore.Schema(),
		effect.Schema(),
		operation.Schema(),
		usage.Schema(),
		memory.Schema(),
		testProfileEntitySchema(),
		consolidation.Schema(),
	)
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	db, err := sqlite.OpenAndMigrate(ctx, filepath.Join(t.TempDir(), "registry.db"), sqlite.Options{}, history)
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store, err := consolidation.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	entities := &testEntityStore{db: db}
	epReader := &stubEpisodeReader{
		episodes: map[string][]consolidation.Episode{
			"main": {
				{ID: "doc-1", OwnerID: operationtest.OwnerID, AgentID: "main", SessionID: "s1", Content: "Alice builds Aura", CreatedAt: now.Add(-time.Hour)},
			},
		},
	}
	caller := &stubCaller{
		fn: func(_ context.Context, _ *consolidation.ExtractionInput) (consolidation.ExtractionResult, error) {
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
		Entities: entities,
		Caller:   caller,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	consOps, err := consolidation.NewOperations(&consolidation.OperationDeps{
		Service: svc,
		Scopes:  staticScopes{"main": {"main"}},
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}

	consCatalog := operation.Catalog{
		Group:       operation.Group{Name: memory.GroupName, Summary: "Inspect and forget projected session memory"},
		Descriptors: consolidation.Descriptors(),
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{consCatalog},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return consOps.Bindings() },
	})

	ownerCall := func(input, key string) *operation.Call {
		return &operation.Call{
			Caller:         operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner, SessionID: operationtest.SessionID, Direct: true},
			Input:          json.RawMessage(input),
			IdempotencyKey: key,
			RequestDigest:  operation.Digest(json.RawMessage(input)),
		}
	}

	if _, err := rig.Registry.Invoke(ctx, consolidation.OperationConsolidate, ownerCall(`{"ignore_idle":true}`, "k-cons-1")); err != nil {
		t.Fatalf("Invoke(memory.consolidate): %v", err)
	}

	if _, err := rig.InvokePreviewed(t, consolidation.OperationGraphRebuild, ownerCall(`{}`, "k-reb-1")); err != nil {
		t.Fatalf("InvokePreviewed(memory.graph-rebuild): %v", err)
	}

	pb, _, err := store.UpsertPlaybook(ctx, &consolidation.Playbook{
		OwnerID:          operationtest.OwnerID,
		AgentID:          "main",
		Slug:             "deploy-flow",
		Title:            "Deploy Flow",
		TriggerPattern:   "deploy flow",
		Steps:            []consolidation.PlaybookStep{{Tool: "shell", Summary: "run deploy"}},
		Tainted:          false,
		SourceSessionIDs: []string{"s1", "s2"},
	}, now)
	if err != nil {
		t.Fatalf("UpsertPlaybook: %v", err)
	}

	approveInput := `{"id":"deploy-flow"}`
	preview, err := rig.Registry.Preview(ctx, consolidation.OperationPlaybooksApprove, ownerCall(approveInput, "k-app-prev"))
	if err != nil {
		t.Fatalf("Preview(memory.playbooks-approve): %v", err)
	}
	if preview.Code == "" || preview.Digest == "" {
		t.Fatalf("expected preview code and digest, got %+v", preview)
	}

	if _, _, err := store.UpsertPlaybook(ctx, &consolidation.Playbook{
		OwnerID:          operationtest.OwnerID,
		AgentID:          "main",
		Slug:             "deploy-flow",
		Title:            "Deploy Flow Updated",
		TriggerPattern:   "deploy flow",
		Steps:            []consolidation.PlaybookStep{{Tool: "shell", Summary: "run deploy v2"}},
		Tainted:          false,
		SourceSessionIDs: []string{"s1", "s2"},
	}, now.Add(time.Minute)); err != nil {
		t.Fatalf("mutate playbook after preview: %v", err)
	}

	staleCall := ownerCall(approveInput, "k-app-stale")
	staleCall.PreviewDigest = preview.Digest
	staleCall.Confirmation = preview.Code
	if _, err := rig.Registry.Invoke(ctx, consolidation.OperationPlaybooksApprove, staleCall); !fault.HasCode(err, operation.ErrorCodePreviewStale) {
		t.Fatalf("expected preview_stale when playbook mutated after preview, got %v", err)
	}

	preview2, err := rig.Registry.Preview(ctx, consolidation.OperationPlaybooksApprove, ownerCall(approveInput, "k-app-prev2"))
	if err != nil {
		t.Fatalf("Preview #2(memory.playbooks-approve): %v", err)
	}
	applyCall := ownerCall(approveInput, "k-app-apply")
	applyCall.PreviewDigest = preview2.Digest
	applyCall.Confirmation = preview2.Code
	if _, err := rig.Registry.Invoke(ctx, consolidation.OperationPlaybooksApprove, applyCall); err != nil {
		t.Fatalf("Invoke(memory.playbooks-approve): %v", err)
	}
	gotApproved, found, err := store.GetPlaybook(ctx, operationtest.OwnerID, pb.ID)
	if err != nil || !found || gotApproved.Status != consolidation.PlaybookStatusActive {
		t.Fatalf("playbook after approve = %+v (found=%v err=%v), want active", gotApproved, found, err)
	}

	if _, err := rig.Registry.Preview(ctx, consolidation.OperationPlaybooksApprove, ownerCall(approveInput, "k-app-again")); err == nil {
		t.Fatal("expected preview of already-active playbook to fail")
	}

	if _, err := rig.Registry.Invoke(ctx, consolidation.OperationPlaybooksRetire, ownerCall(approveInput, "k-retire-1")); err != nil {
		t.Fatalf("Invoke(memory.playbooks-retire): %v", err)
	}
	gotRetired, found, err := store.GetPlaybook(ctx, operationtest.OwnerID, pb.ID)
	if err != nil || !found || gotRetired.Status != consolidation.PlaybookStatusRetired {
		t.Fatalf("playbook after retire = %+v (found=%v err=%v), want retired", gotRetired, found, err)
	}
}

func TestConsolidateAndPlaybooksListStructuredPayloads(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openConsolidationTestDB(t)
	store, err := consolidation.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	now := time.Date(2026, 6, 15, 14, 0, 0, 0, time.UTC)
	entities := &testEntityStore{db: db}
	epReader := &stubEpisodeReader{
		episodes: map[string][]consolidation.Episode{
			"main": {
				{ID: "doc-1", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "s1", Content: "Alice builds Aura", CreatedAt: now.Add(-time.Hour)},
			},
		},
	}
	caller := &stubCaller{
		fn: func(_ context.Context, _ *consolidation.ExtractionInput) (consolidation.ExtractionResult, error) {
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

	t.Run("consolidate emits structured counts alongside text", func(t *testing.T) {
		cfg := consolidation.Default()
		cfg.Enabled = true
		svc, svcErr := consolidation.NewService(&consolidation.ServiceDeps{
			Config:   cfg,
			Store:    store,
			Episodes: epReader,
			Entities: entities,
			Caller:   caller,
			Now:      func() time.Time { return now },
		})
		if svcErr != nil {
			t.Fatalf("NewService: %v", svcErr)
		}
		ops, opsErr := consolidation.NewOperations(&consolidation.OperationDeps{
			Service: svc,
			Scopes:  staticScopes{"main": {"main"}},
		})
		if opsErr != nil {
			t.Fatalf("NewOperations: %v", opsErr)
		}
		byID := make(map[string]operation.Binding)
		for _, b := range ops.Bindings() {
			byID[b.ID] = b
		}
		res, callErr := byID[consolidation.OperationConsolidate].Handle(ctx, &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner},
			Input:  json.RawMessage(`{"ignore_idle":true}`),
		})
		if callErr != nil {
			t.Fatalf("consolidate: %v", callErr)
		}
		var payload struct {
			Text              string `json:"text"`
			Status            string `json:"status"`
			DocumentsScanned  int    `json:"documents_scanned"`
			EntitiesUpserted  int    `json:"entities_upserted"`
			RelationsUpserted int    `json:"relations_upserted"`
			BudgetPaused      bool   `json:"budget_paused"`
		}
		if uErr := json.Unmarshal(res.Data, &payload); uErr != nil {
			t.Fatalf("unmarshal consolidate result: %v", uErr)
		}
		if payload.Text == "" {
			t.Fatal("expected non-empty text summary")
		}
		if payload.Status != consolidation.RunStatusSucceeded || payload.BudgetPaused {
			t.Fatalf("status=%q budget_paused=%t, want succeeded/false", payload.Status, payload.BudgetPaused)
		}
		if payload.DocumentsScanned != 1 || payload.EntitiesUpserted < 2 || payload.RelationsUpserted != 1 {
			t.Fatalf("unexpected counts: %+v", payload)
		}
	})

	t.Run("consolidate reports budget_paused status when consolidation budget exhausted", func(t *testing.T) {
		cfg := consolidation.Default()
		cfg.Enabled = true
		svc, svcErr := consolidation.NewService(&consolidation.ServiceDeps{
			Config:   cfg,
			Store:    store,
			Episodes: epReader,
			Entities: entities,
			Budget: &stubBudgetReader{status: &usage.Status{
				DailyCapMicros:   100,
				DaySettledMicros: 100,
			}},
			Caller: caller,
			Now:    func() time.Time { return now },
		})
		if svcErr != nil {
			t.Fatalf("NewService: %v", svcErr)
		}
		ops, opsErr := consolidation.NewOperations(&consolidation.OperationDeps{
			Service: svc,
			Scopes:  staticScopes{"main": {"main"}},
		})
		if opsErr != nil {
			t.Fatalf("NewOperations: %v", opsErr)
		}
		byID := make(map[string]operation.Binding)
		for _, b := range ops.Bindings() {
			byID[b.ID] = b
		}
		res, callErr := byID[consolidation.OperationConsolidate].Handle(ctx, &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner},
			Input:  json.RawMessage(`{"ignore_idle":true}`),
		})
		if callErr != nil {
			t.Fatalf("consolidate budget_paused: %v", callErr)
		}
		var payload struct {
			Status       string `json:"status"`
			BudgetPaused bool   `json:"budget_paused"`
		}
		if uErr := json.Unmarshal(res.Data, &payload); uErr != nil {
			t.Fatalf("unmarshal consolidate result: %v", uErr)
		}
		if payload.Status != consolidation.RunStatusBudgetPaused || !payload.BudgetPaused {
			t.Fatalf("got %+v, want status=budget_paused and budget_paused=true", payload)
		}
	})

	t.Run("playbooks-list returns integer steps plus step_items and metadata", func(t *testing.T) {
		pb, _, upErr := store.UpsertPlaybook(ctx, &consolidation.Playbook{
			OwnerID:        principal.OwnerID,
			AgentID:        "main",
			Slug:           "release-check",
			Title:          "Release Check",
			TriggerPattern: "before release",
			Steps: []consolidation.PlaybookStep{
				{Tool: "shell", Summary: "run tests", ExpectedOutcome: "all green"},
				{Tool: "git", Summary: "verify clean status"},
			},
			Tainted:          false,
			SourceSessionIDs: []string{"s1", "s2", "s3"},
			BenchmarkRunID:   "bm-42",
		}, now)
		if upErr != nil {
			t.Fatalf("UpsertPlaybook: %v", upErr)
		}
		svc, svcErr := consolidation.NewService(&consolidation.ServiceDeps{
			Config:   consolidation.Default(),
			Store:    store,
			Entities: entities,
			Now:      func() time.Time { return now },
		})
		if svcErr != nil {
			t.Fatalf("NewService: %v", svcErr)
		}
		ops, opsErr := consolidation.NewOperations(&consolidation.OperationDeps{
			Service: svc,
			Scopes:  staticScopes{"main": {"main"}},
		})
		if opsErr != nil {
			t.Fatalf("NewOperations: %v", opsErr)
		}
		byID := make(map[string]operation.Binding)
		for _, b := range ops.Bindings() {
			byID[b.ID] = b
		}
		res, callErr := byID[consolidation.OperationPlaybooksList].Handle(ctx, &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner},
			Input:  json.RawMessage(`{"status":"quarantined","limit":10}`),
		})
		if callErr != nil {
			t.Fatalf("playbooks-list: %v", callErr)
		}
		if consolidation.PlaybookRowsTaint(res.Data) {
			t.Fatalf("expected clean playbook row taint == false, payload=%s", res.Data)
		}
		var payload struct {
			Rows []struct {
				ID                 string                       `json:"id"`
				Steps              int                          `json:"steps"`
				StepCount          int                          `json:"step_count"`
				StepItems          []string                     `json:"step_items"`
				StepsDetail        []consolidation.PlaybookStep `json:"steps_detail"`
				TriggerPattern     string                       `json:"trigger_pattern"`
				SourceSessionCount int                          `json:"source_session_count"`
				BenchmarkRunID     string                       `json:"benchmark_run_id"`
			} `json:"rows"`
		}
		if uErr := json.Unmarshal(res.Data, &payload); uErr != nil {
			t.Fatalf("unmarshal playbooks-list: %v", uErr)
		}
		if len(payload.Rows) != 1 || payload.Rows[0].ID != pb.ID {
			t.Fatalf("unexpected rows: %+v", payload.Rows)
		}
		row := payload.Rows[0]
		if row.Steps != 2 || row.StepCount != 2 {
			t.Fatalf("steps=%d step_count=%d, want 2/2", row.Steps, row.StepCount)
		}
		if len(row.StepItems) != 2 || row.StepItems[0] != "shell: run tests -> all green" || row.StepItems[1] != "git: verify clean status" {
			t.Fatalf("unexpected step_items: %+v", row.StepItems)
		}
		if len(row.StepsDetail) != 2 || row.TriggerPattern != "before release" || row.SourceSessionCount != 3 || row.BenchmarkRunID != "bm-42" {
			t.Fatalf("unexpected metadata: %+v", row)
		}
	})
}
