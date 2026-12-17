package capability_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/eval"
	"github.com/anggasct/aura/internal/modules/eval/capability"
	personaeval "github.com/anggasct/aura/internal/modules/eval/persona"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/telemetry"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func seedActiveCase(t *testing.T, store *capability.SQLiteStore, slug, kind, spec string) *capability.EvalCase {
	t.Helper()
	canon, err := capability.ValidateAndCanonicalizeSpec(kind, json.RawMessage(spec), nil)
	if err != nil {
		t.Fatalf("ValidateAndCanonicalizeSpec(%s): %v", slug, err)
	}
	c, err := store.CreateActiveFromLimitation(t.Context(), &capability.CreateActiveInput{
		Slug:            slug,
		Title:           "Case " + slug,
		CapabilityGroup: "kb",
		AgentID:         "main",
		Kind:            kind,
		CanonicalSpec:   canon,
		ContentDigest:   capability.ContentDigest(kind, "main", "kb", canon),
		Surface:         "cli",
	})
	if err != nil {
		t.Fatalf("CreateActiveFromLimitation(%s): %v", slug, err)
	}
	return c
}

func TestDeterministicRunnerPersistsResultsAndFailsClosed(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, capability.Schema())
	clock := durabletest.NewManualClock(operationtest.Epoch)
	store, err := capability.NewSQLiteStore(db, clock.Now)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	seedActiveCase(t, store, "det-op-ok", capability.KindDeterministic, `{"check":"operation_available","operation_id":"kb.list"}`)
	seedActiveCase(t, store, "det-tool-ok", capability.KindDeterministic, `{"check":"tool_offered","tool_name":"aura_kb_list","principal_class":"owner"}`)
	seedActiveCase(t, store, "det-trace-ok", capability.KindDeterministic, `{"check":"trace_grade","scripted_turns":["list kb"],"expectation":{"outcome":"completed","required_kinds":["turn.message"],"min_score":100}}`)

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	recorder, err := telemetry.NewLimitationRecorder(mp)
	if err != nil {
		t.Fatalf("NewLimitationRecorder: %v", err)
	}

	opEnabled := true
	runner, err := capability.NewRunner(&capability.RunnerDeps{
		Store:  store,
		Config: capability.DefaultConfig(),
		CheckOperation: func(_ context.Context, _, opID string) (bool, error) {
			return opEnabled && opID == "kb.list", nil
		},
		CaptureTools: func(_ context.Context, _ string, _ principal.Class) (personaeval.Capture, error) {
			return personaeval.Capture{Tools: []string{"aura_kb_list"}}, nil
		},
		RunTrace: func(_ context.Context, agentID string, _ []string) (eval.Trace, error) {
			return eval.Trace{
				Profile: agentID,
				Outcome: "completed",
				Events:  []turn.Event{{Sequence: 1, Kind: "turn.message"}},
			}, nil
		},
		Telemetry: recorder,
		Now:       clock.Now,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	ops, err := capability.NewOperations(&capability.OperationDeps{Store: store, Runner: runner, Now: clock.Now})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Clock:    clock,
		Catalogs: []operation.Catalog{capability.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	ownerCLI := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner}

	passRes, err := rig.Registry.Invoke(t.Context(), "evals.run", &operation.Call{
		Caller: ownerCLI,
		Input:  json.RawMessage(`{"mode":"deterministic","label":"baseline"}`),
	})
	if err != nil {
		t.Fatalf("evals.run pass: %v", err)
	}
	var passReport capability.RunReport
	if err := json.Unmarshal(passRes.Data, &passReport); err != nil {
		t.Fatalf("unmarshal passReport: %v", err)
	}
	if passReport.Status != capability.RunStatusPassed || passReport.CasesTotal != 3 || passReport.CasesPassed != 3 || passReport.CasesFailed != 0 || passReport.CostMicros != 0 {
		t.Fatalf("passReport = %+v", passReport)
	}

	opEnabled = false
	_, failErr := rig.Registry.Invoke(t.Context(), "evals.run", &operation.Call{
		Caller: ownerCLI,
		Input:  json.RawMessage(`{"mode":"deterministic","label":"candidate"}`),
	})
	if !fault.HasCode(failErr, capability.ErrorCodeRunFailed) {
		t.Fatalf("failed run err = %v, want %s", failErr, capability.ErrorCodeRunFailed)
	}
	if !strings.Contains(failErr.Error(), "cer_") || !strings.Contains(failErr.Error(), "failed=1") {
		t.Fatalf("failed run detail missing run_id/counts: %v", failErr)
	}

	listRes, err := rig.Registry.Invoke(t.Context(), "evals.results", &operation.Call{
		Caller: ownerCLI,
		Input:  json.RawMessage(`{"limit":10}`),
	})
	if err != nil {
		t.Fatalf("evals.results: %v", err)
	}
	var resultsTable struct {
		Rows []capability.EvalRun `json:"rows"`
	}
	if err := json.Unmarshal(listRes.Data, &resultsTable); err != nil {
		t.Fatalf("unmarshal evals.results: %v", err)
	}
	if len(resultsTable.Rows) != 2 {
		t.Fatalf("evals.results rows = %d, want 2", len(resultsTable.Rows))
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	foundMetrics := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			foundMetrics[m.Name] = true
		}
	}
	for _, name := range []string{telemetry.MetricCapabilityEvalRunsTotal, telemetry.MetricCapabilityEvalCasesTotal} {
		if !foundMetrics[name] {
			t.Fatalf("expected metric %q to be recorded; got %v", name, foundMetrics)
		}
	}
}

func TestBudgetedLiveRunnerAndCompareFailOnRegression(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, capability.Schema())
	clock := durabletest.NewManualClock(operationtest.Epoch)
	store, err := capability.NewSQLiteStore(db, clock.Now)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	seedActiveCase(t, store, "rubric-a", capability.KindRubric, `{"turns":["hello"],"rubric":"be helpful","min_score":0.8}`)
	seedActiveCase(t, store, "rubric-b", capability.KindRubric, `{"turns":["summarize"],"rubric":"be concise","min_score":0.8}`)

	scores := map[string]float64{"hello": 0.95, "summarize": 0.90}
	cfg := capability.DefaultConfig()
	cfg.DefaultBudgetMicros = 500
	runner, err := capability.NewRunner(&capability.RunnerDeps{
		Store:  store,
		Config: cfg,
		Converse: func(_ context.Context, _ string, turns []string) ([]personaeval.Exchange, int64, error) {
			return []personaeval.Exchange{{User: turns[0], Assistant: "SENSITIVE_TRANSCRIPT_DO_NOT_STORE"}}, 300, nil
		},
		Judge: func(_ context.Context, prompt string) (string, int64, error) {
			score := 0.9
			for k, v := range scores {
				if strings.Contains(prompt, "User: "+k) {
					score = v
				}
			}
			raw, _ := json.Marshal(map[string]any{"score": score, "reason": "JUDGE_PROSE_DO_NOT_STORE"})
			return string(raw), 300, nil
		},
		Now: clock.Now,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	ops, err := capability.NewOperations(&capability.OperationDeps{Store: store, Runner: runner, Config: cfg, Now: clock.Now})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Clock:    clock,
		Catalogs: []operation.Catalog{capability.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	ownerCLI := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner}

	baseRes, err := rig.Registry.Invoke(t.Context(), "evals.run", &operation.Call{
		Caller: ownerCLI,
		Input:  json.RawMessage(`{"mode":"live","label":"base","budget_micros":2000}`),
	})
	if err != nil {
		t.Fatalf("baseline live run: %v", err)
	}
	var baseReport capability.RunReport
	if err := json.Unmarshal(baseRes.Data, &baseReport); err != nil {
		t.Fatalf("unmarshal baseReport: %v", err)
	}
	if baseReport.Status != capability.RunStatusPassed || baseReport.CostMicros != 1200 {
		t.Fatalf("baseReport = %+v", baseReport)
	}

	var leakedCount int
	if err := db.QueryRowContext(t.Context(), `
		SELECT COUNT(*) FROM capability_eval_case_result
		WHERE failure_code LIKE '%TRANSCRIPT%' OR failure_code LIKE '%JUDGE_PROSE%'`).Scan(&leakedCount); err != nil || leakedCount != 0 {
		t.Fatalf("unexpected transcript/judge leak: count=%d err=%v", leakedCount, err)
	}

	_, budgetErr := rig.Registry.Invoke(t.Context(), "evals.run", &operation.Call{
		Caller: ownerCLI,
		Input:  json.RawMessage(`{"mode":"live","label":"tight-budget","budget_micros":600}`),
	})
	if !fault.HasCode(budgetErr, capability.ErrorCodeBudgetExhausted) {
		t.Fatalf("tight-budget err = %v, want %s", budgetErr, capability.ErrorCodeBudgetExhausted)
	}
	if !strings.Contains(budgetErr.Error(), "skipped=1") {
		t.Fatalf("tight-budget err missing skipped=1: %v", budgetErr)
	}

	agentReq := operationtest.RequestFor("aura_evals_run", json.RawMessage(`{"mode":"live","label":"agent-capped","budget_micros":50000}`), "agent-run-1")
	agentOut := rig.Execute(t.Context(), agentReq)
	if agentOut.Class == toolbroker.ResultOK {
		t.Fatalf("agent live run with default_budget_micros=500 should exhaust budget on 2nd case, got ok: %+v", agentOut)
	}

	runs, err := store.ListRuns(t.Context(), &capability.RunListFilter{Label: "tight-budget", Limit: 1})
	if err != nil || len(runs) != 1 || runs[0].Status != capability.RunStatusBudgetExhausted || runs[0].CasesSkipped != 1 {
		t.Fatalf("tight-budget persisted run = %+v, err=%v", runs, err)
	}
	tightRunID := runs[0].ID

	compTight, err := rig.Registry.Invoke(t.Context(), "evals.compare", &operation.Call{
		Caller: ownerCLI,
		Input:  json.RawMessage(`{"baseline":"` + baseReport.RunID + `","candidate":"` + tightRunID + `"}`),
	})
	if err != nil {
		t.Fatalf("evals.compare tight without fail_on_regression: %v", err)
	}
	var tightDiff capability.CompareReport
	if err := json.Unmarshal(compTight.Data, &tightDiff); err != nil {
		t.Fatalf("unmarshal tightDiff: %v", err)
	}
	if tightDiff.Verdict != "fail" || len(tightDiff.Regressed) != 1 || tightDiff.Regressed[0].Slug != "rubric-b" {
		t.Fatalf("tightDiff = %+v, want fail with rubric-b regressed", tightDiff)
	}

	scores["summarize"] = 0.50
	_, _ = rig.Registry.Invoke(t.Context(), "evals.run", &operation.Call{
		Caller: ownerCLI,
		Input:  json.RawMessage(`{"mode":"live","label":"regressed","budget_micros":2000}`),
	})
	regRuns, err := store.ListRuns(t.Context(), &capability.RunListFilter{Label: "regressed", Limit: 1})
	if err != nil || len(regRuns) != 1 {
		t.Fatalf("regressed run = %+v, err=%v", regRuns, err)
	}

	_, regErr := rig.Registry.Invoke(t.Context(), "evals.compare", &operation.Call{
		Caller: ownerCLI,
		Input:  json.RawMessage(`{"baseline":"` + baseReport.RunID + `","candidate":"` + regRuns[0].ID + `","target":["rubric-b"],"tolerance":"0.10","fail_on_regression":true}`),
	})
	if !fault.HasCode(regErr, capability.ErrorCodeRegressionDetected) {
		t.Fatalf("fail_on_regression err = %v, want %s", regErr, capability.ErrorCodeRegressionDetected)
	}
	if !strings.Contains(regErr.Error(), "rubric-b") || !strings.Contains(regErr.Error(), baseReport.RunID) {
		t.Fatalf("regression detail missing slugs/ids: %v", regErr)
	}

	narrowRes, err := rig.Registry.Invoke(t.Context(), "evals.run", &operation.Call{
		Caller: ownerCLI,
		Input:  json.RawMessage(`{"mode":"live","label":"narrow","case":["rubric-a"],"budget_micros":2000}`),
	})
	if err != nil {
		t.Fatalf("narrow live run: %v", err)
	}
	var narrowReport capability.RunReport
	if err := json.Unmarshal(narrowRes.Data, &narrowReport); err != nil {
		t.Fatalf("unmarshal narrowReport: %v", err)
	}
	compNarrow, err := rig.Registry.Invoke(t.Context(), "evals.compare", &operation.Call{
		Caller: ownerCLI,
		Input:  json.RawMessage(`{"baseline":"` + baseReport.RunID + `","candidate":"` + narrowReport.RunID + `"}`),
	})
	if err != nil {
		t.Fatalf("evals.compare narrow: %v", err)
	}
	var narrowDiff capability.CompareReport
	if err := json.Unmarshal(compNarrow.Data, &narrowDiff); err != nil {
		t.Fatalf("unmarshal narrowDiff: %v", err)
	}
	if narrowDiff.Verdict != "fail" || len(narrowDiff.Regressed) != 1 || narrowDiff.Regressed[0].Slug != "rubric-b" || narrowDiff.Regressed[0].Reason != "missing_in_candidate" {
		t.Fatalf("narrowDiff = %+v, want fail with rubric-b missing_in_candidate", narrowDiff)
	}

	if _, err := store.Retire(t.Context(), &capability.RetireInput{ID: "rubric-b", Reason: "retired for test", Surface: "cli"}); err != nil {
		t.Fatalf("retire rubric-b: %v", err)
	}
	compRetired, err := rig.Registry.Invoke(t.Context(), "evals.compare", &operation.Call{
		Caller: ownerCLI,
		Input:  json.RawMessage(`{"baseline":"` + baseReport.RunID + `","candidate":"` + narrowReport.RunID + `"}`),
	})
	if err != nil {
		t.Fatalf("evals.compare after retire: %v", err)
	}
	var retiredDiff capability.CompareReport
	if err := json.Unmarshal(compRetired.Data, &retiredDiff); err != nil {
		t.Fatalf("unmarshal retiredDiff: %v", err)
	}
	if retiredDiff.Verdict != "pass" || len(retiredDiff.Regressed) != 0 {
		t.Fatalf("retiredDiff = %+v, want pass when omitted baseline case is retired", retiredDiff)
	}
}
