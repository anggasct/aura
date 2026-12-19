package benchmark

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestOperationsLifecycleAndFailOnRegression(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, Schema())
	now := time.Date(2026, 12, 19, 14, 0, 0, 0, time.UTC)

	sessSvc := turnstore.NewSessionService(db)
	evStore := turnstore.NewEventStore(db)
	if err := sessSvc.Create(t.Context(), &turn.Session{
		ID:        "ops-sess-1",
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    "cli",
		Metadata:  json.RawMessage(`{}`),
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	ev1, _ := turnstore.RuntimeEventFromLLM("ops-sess-1", "t1", &llm.Event{
		ID:        "e1",
		Author:    "user",
		Timestamp: now,
		LLMResponse: llm.LLMResponse{
			Content: &llm.Content{Role: "user", Parts: []*llm.Part{{Text: "hello"}}},
		},
	})
	ev1.Sequence = 1
	if err := evStore.Append(t.Context(), &ev1); err != nil {
		t.Fatalf("append e1: %v", err)
	}

	store, err := NewSQLiteStore(db, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	runner, err := NewRunner(&RunnerDeps{
		Store:  store,
		Config: DefaultConfig(),
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	ops, err := NewOperations(&OperationDeps{
		Store:  store,
		Runner: runner,
		Lineage: lineageReaderFunc(func(ctx context.Context, req *turnstore.LineagePrefixRequest) (*turnstore.LineagePrefix, error) {
			return turnstore.ReadLineagePrefix(ctx, db, req)
		}),
		Config: DefaultConfig(),
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}

	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})

	cliCall := func(params any) *operation.Call {
		raw, marshalErr := json.Marshal(params)
		if marshalErr != nil {
			t.Fatalf("marshal params: %v", marshalErr)
		}
		return &operation.Call{
			Caller: operation.Caller{
				PrincipalID: principal.OwnerID,
				Class:       principal.ClassOwner,
				Surface:     operation.SurfaceCLI,
			},
			Input: raw,
		}
	}

	capRes, err := rig.Registry.Invoke(t.Context(), "benchmarks.capture", cliCall(map[string]any{
		"slug":            "ops-fixture",
		"category":        CategoryRegression,
		"session_id":      "ops-sess-1",
		"source_sequence": 1,
		"trigger_text":    "run check",
	}))
	if err != nil {
		t.Fatalf("benchmarks.capture: %v", err)
	}
	var capOut map[string]any
	_ = json.Unmarshal(capRes.Data, &capOut)
	if capOut["status"] != StatusProposed {
		t.Fatalf("captured status = %v, want proposed", capOut["status"])
	}

	prev, err := rig.Registry.Preview(t.Context(), "benchmarks.activate", cliCall(map[string]any{"id": "ops-fixture"}))
	if err != nil || prev.Digest == "" {
		t.Fatalf("previewActivate = (%+v, %v)", prev, err)
	}
	actCall := cliCall(map[string]any{"id": "ops-fixture"})
	actCall.PreviewDigest = prev.Digest
	actCall.Confirmation = prev.Code
	if _, err := rig.Registry.Invoke(t.Context(), "benchmarks.activate", actCall); err != nil {
		t.Fatalf("benchmarks.activate: %v", err)
	}

	if _, err := rig.Registry.Invoke(t.Context(), "benchmarks.list", cliCall(map[string]any{"status": "active", "limit": 10})); err != nil {
		t.Fatalf("benchmarks.list: %v", err)
	}

	var progressUpdates int
	runCtx := operation.WithProgress(t.Context(), func(_ operation.ProgressUpdate) {
		progressUpdates++
	})
	if _, err := rig.Registry.Invoke(runCtx, "benchmarks.run", cliCall(map[string]any{
		"mode":              ModeOfflineReplay,
		"trials":            1,
		"k":                 1,
		"baseline_variant":  map[string]any{"name": "base"},
		"candidate_variant": map[string]any{"name": "cand"},
	})); err != nil {
		t.Fatalf("benchmarks.run: %v", err)
	}
	if progressUpdates == 0 {
		t.Fatal("expected benchmarks.run to emit operation.ReportProgress updates")
	}

	if _, err := rig.Registry.Invoke(t.Context(), "benchmarks.show", cliCall(map[string]any{"id": "ops-fixture", "runs": 5})); err != nil {
		t.Fatalf("benchmarks.show: %v", err)
	}

	retPrev, err := rig.Registry.Preview(t.Context(), "benchmarks.retire", cliCall(map[string]any{"id": "ops-fixture", "reason": "done"}))
	if err != nil || retPrev.Digest == "" {
		t.Fatalf("previewRetire = (%+v, %v)", retPrev, err)
	}
	retCall := cliCall(map[string]any{"id": "ops-fixture", "reason": "done"})
	retCall.PreviewDigest = retPrev.Digest
	retCall.Confirmation = retPrev.Code
	if _, err := rig.Registry.Invoke(t.Context(), "benchmarks.retire", retCall); err != nil {
		t.Fatalf("benchmarks.retire: %v", err)
	}

	fix, err := store.GetByIDOrSlug(t.Context(), "ops-fixture")
	if err != nil {
		t.Fatalf("GetByIDOrSlug: %v", err)
	}
	sd := SuiteDigest([]Fixture{fix})
	_, vj, vd, _ := CanonicalizeVariant(&VariantConfig{Name: "v"})
	r1 := seedRun(t, store, BenchmarkRun{
		AgentID: "main", Mode: ModeOfflineReplay, Status: RunStatusPassed, SuiteDigest: sd,
		VariantName: "base", VariantJSON: vj, VariantDigest: vd, FixturesTotal: 1, TrialsPerFixture: 1, KValue: 1,
		TrialsCompleted: 1, TrialsPassed: 1, PassAt1: 1.0, PassAtK: 1.0, PassPowK: 1.0,
	}, []BenchmarkTrial{{FixtureID: fix.ID, TrialIndex: 1, FixtureDigest: fix.ContentDigest, Passed: true, Score: 1.0}})
	r2 := seedRun(t, store, BenchmarkRun{
		AgentID: "main", Mode: ModeOfflineReplay, Status: RunStatusFailed, SuiteDigest: sd,
		VariantName: "cand", VariantJSON: vj, VariantDigest: vd, FixturesTotal: 1, TrialsPerFixture: 1, KValue: 1,
		TrialsCompleted: 1, TrialsPassed: 0, PassAt1: 0.0, PassAtK: 0.0, PassPowK: 0.0,
	}, []BenchmarkTrial{{FixtureID: fix.ID, TrialIndex: 1, FixtureDigest: fix.ContentDigest, Passed: false, Score: 0.0}})

	_, err = rig.Registry.Invoke(t.Context(), "benchmarks.compare", cliCall(map[string]any{
		"baseline":           r1.ID,
		"candidate":          r2.ID,
		"fail_on_regression": true,
	}))
	if !fault.HasCode(err, ErrorCodeRegressionDetected) {
		t.Fatalf("benchmarks.compare --fail-on-regression err = %v, want %s", err, ErrorCodeRegressionDetected)
	}
}
