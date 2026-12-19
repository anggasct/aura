package consolidation_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/memory/consolidation"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/usage"
)

type staticScopes map[string][]string

func (s staticScopes) RecallScope(agentID string) ([]string, bool) {
	v, ok := s[agentID]
	return v, ok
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

	if d := byID[consolidation.OperationConsolidate]; d.Exposure != operation.ExposureOwner || d.Risk != operation.RiskChange || d.Commit != operation.CommitTransactional || d.Preview {
		t.Fatalf("unexpected memory.consolidate descriptor: %+v", d)
	}
	if d := byID[consolidation.OperationGraphSearch]; d.Exposure != operation.ExposureAgent || d.Risk != operation.RiskRead || d.Commit != operation.CommitNone || d.ResultTaint == nil {
		t.Fatalf("unexpected memory.graph-search descriptor: %+v", d)
	}
	if d := byID[consolidation.OperationGraphRebuild]; d.Exposure != operation.ExposureOwner || d.Risk != operation.RiskDestructive || d.Commit != operation.CommitTransactional || !d.Preview || d.Confirmation != operation.ConfirmPreviewUntilApply {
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
