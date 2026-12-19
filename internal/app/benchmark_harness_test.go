package app

import (
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	benchmark "github.com/anggasct/aura/internal/modules/eval/benchmark"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestBenchmarkVariantFactoryRealHarnessDoomLoopAndCacheExtraction(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, benchmark.Schema())
	now := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	store, err := benchmark.NewSQLiteStore(db, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	args1, digest1, err := benchmark.CanonicalArgsDigest(map[string]any{"q": "same"})
	if err != nil {
		t.Fatalf("CanonicalArgsDigest: %v", err)
	}
	spec := benchmark.FixtureSpec{
		SchemaVersion: benchmark.FixtureSchemaVersion,
		PrefixEvents:  []benchmark.FixtureEvent{},
		TriggerTurn:   benchmark.FixtureTurn{Text: "check status", Origin: "cli"},
		RecordedTools: []benchmark.RecordedToolCall{
			{ToolName: "check_status", ArgsDigest: digest1, ArgsCanonical: args1, ResultJSON: json.RawMessage(`{"status":"pending"}`)},
			{ToolName: "check_status", ArgsDigest: digest1, ArgsCanonical: args1, ResultJSON: json.RawMessage(`{"status":"pending"}`)},
			{ToolName: "check_status", ArgsDigest: digest1, ArgsCanonical: args1, ResultJSON: json.RawMessage(`{"status":"pending"}`)},
			{ToolName: "check_status", ArgsDigest: digest1, ArgsCanonical: args1, ResultJSON: json.RawMessage(`{"status":"pending"}`)},
		},
		RecordedModel: []benchmark.RecordedModelStep{
			{
				ToolCalls: []benchmark.RecordedModelCall{{ID: "c1", Name: "check_status", Args: map[string]any{"q": "same"}}},
				Usage:     &llm.UsageMetadata{PromptTokenCount: 1000, CachedContentTokenCount: 800, CandidatesTokenCount: 100, ThoughtsTokenCount: 50},
			},
			{
				ToolCalls: []benchmark.RecordedModelCall{{ID: "c2", Name: "check_status", Args: map[string]any{"q": "same"}}},
				Usage:     &llm.UsageMetadata{PromptTokenCount: 1000, CachedContentTokenCount: 800, CandidatesTokenCount: 100, ThoughtsTokenCount: 50},
			},
			{
				ToolCalls: []benchmark.RecordedModelCall{{ID: "c3", Name: "check_status", Args: map[string]any{"q": "same"}}},
				Usage:     &llm.UsageMetadata{PromptTokenCount: 1000, CachedContentTokenCount: 800, CandidatesTokenCount: 100, ThoughtsTokenCount: 50},
			},
			{
				Text:  "Stopped repeating after reflection nudge.",
				Usage: &llm.UsageMetadata{PromptTokenCount: 1000, CachedContentTokenCount: 800, CandidatesTokenCount: 100, ThoughtsTokenCount: 50},
			},
		},
		ToolReplayPolicy: benchmark.ToolReplayPolicyStrictDeny,
		Expectation: benchmark.BenchmarkExpectation{
			Outcome:       "completed",
			RequiredKinds: []string{turnstore.EventKindMessage},
			MinScore:      100,
		},
	}
	rawSpec, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("marshal spec: %v", err)
	}
	_, canon, err := benchmark.ValidateAndCanonicalizeFixture(rawSpec, nil)
	if err != nil {
		t.Fatalf("ValidateAndCanonicalizeFixture: %v", err)
	}
	fix, err := store.CreateActive(t.Context(), &benchmark.CapturedFixtureInput{
		Slug:          "harness-doom-loop-cache",
		Title:         "Real harness doom loop and cache extraction",
		Category:      benchmark.CategoryDoomLoop,
		AgentID:       "main",
		Origin:        benchmark.OriginOwner,
		FixtureJSON:   canon,
		ContentDigest: benchmark.ContentDigest(benchmark.CategoryDoomLoop, "main", canon),
		Surface:       "cli",
	})
	if err != nil {
		t.Fatalf("CreateActive: %v", err)
	}

	runner, err := newBenchmarkRunner(nil, store, nil, nil, nil, nil, nil, nil, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("newBenchmarkRunner: %v", err)
	}

	loopEnabled := true
	threshold := 2
	report, err := runner.Run(t.Context(), &benchmark.RunRequest{
		Mode:     benchmark.ModeOfflineReplay,
		Fixtures: []string{fix.Slug},
		Trials:   2,
		K:        2,
		Variant: &benchmark.VariantConfig{
			Name:                 "real-harness-variant",
			LoopBreakerEnabled:   &loopEnabled,
			LoopBreakerThreshold: &threshold,
		},
	})
	if err != nil {
		t.Fatalf("runner.Run: %v", err)
	}
	if report.LoopRate != 1.0 || report.MeanLoopInterventions < 1.0 {
		t.Errorf("expected real harness doom-loop intervention: loop_rate=%f mean=%f", report.LoopRate, report.MeanLoopInterventions)
	}
	if report.PromptTokensTotal == 0 || report.CachedTokensTotal == 0 || report.ThinkingTokensTotal == 0 {
		t.Errorf("expected prompt/cached/thinking tokens: prompt=%d cached=%d thinking=%d",
			report.PromptTokensTotal, report.CachedTokensTotal, report.ThinkingTokensTotal)
	}
	if report.CacheHitRatio < 0.79 || report.CacheHitRatio > 0.81 {
		t.Errorf("cache_hit_ratio = %f, want ~0.80", report.CacheHitRatio)
	}
}
