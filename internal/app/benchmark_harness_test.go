package app

import (
	"context"
	"encoding/json"
	"iter"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	benchmark "github.com/anggasct/aura/internal/modules/eval/benchmark"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/model"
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
				Usage:     &llm.UsageMetadata{PromptTokenCount: 200, CachedContentTokenCount: 800, CandidatesTokenCount: 100, ThoughtsTokenCount: 50},
			},
			{
				ToolCalls: []benchmark.RecordedModelCall{{ID: "c2", Name: "check_status", Args: map[string]any{"q": "same"}}},
				Usage:     &llm.UsageMetadata{PromptTokenCount: 200, CachedContentTokenCount: 800, CandidatesTokenCount: 100, ThoughtsTokenCount: 50},
			},
			{
				ToolCalls: []benchmark.RecordedModelCall{{ID: "c3", Name: "check_status", Args: map[string]any{"q": "same"}}},
				Usage:     &llm.UsageMetadata{PromptTokenCount: 200, CachedContentTokenCount: 800, CandidatesTokenCount: 100, ThoughtsTokenCount: 50},
			},
			{
				Text:  "Stopped repeating after reflection nudge.",
				Usage: &llm.UsageMetadata{PromptTokenCount: 200, CachedContentTokenCount: 800, CandidatesTokenCount: 100, ThoughtsTokenCount: 50},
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

	runner, err := newBenchmarkRunner(nil, store, nil, nil, nil, nil, nil, slog.New(slog.DiscardHandler))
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

type captureRequestLLM struct {
	mu   sync.Mutex
	reqs []*llm.LLMRequest
}

func (m *captureRequestLLM) Name() string { return "capture-llm" }

func (m *captureRequestLLM) LLM(_ context.Context, _ string) (llm.LLM, error) { return m, nil }

func (m *captureRequestLLM) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		m.mu.Lock()
		m.reqs = append(m.reqs, req)
		m.mu.Unlock()
		yield(&llm.LLMResponse{
			Content:      &llm.Content{Role: "model", Parts: []*llm.Part{{Text: "ok"}}},
			FinishReason: llm.FinishReasonStop,
		}, nil)
	}
}

func TestBenchmarkVariantFactoryAppliesPromptCacheThinkingAndCompactionOverrides(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, benchmark.Schema())
	now := time.Date(2026, 12, 19, 16, 0, 0, 0, time.UTC)
	store, err := benchmark.NewSQLiteStore(db, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	prefixPayload, err := json.Marshal(map[string]any{
		"content": map[string]any{
			"role":  "user",
			"parts": []map[string]any{{"text": strings.Repeat("history ", 120)}},
		},
	})
	if err != nil {
		t.Fatalf("marshal prefix payload: %v", err)
	}
	spec := benchmark.FixtureSpec{
		SchemaVersion: benchmark.FixtureSchemaVersion,
		PrefixEvents: []benchmark.FixtureEvent{
			{Sequence: 1, TurnID: "p1", Author: "user", Kind: turnstore.EventKindMessage, SchemaVersion: 1, Payload: prefixPayload},
			{Sequence: 2, TurnID: "p2", Author: "user", Kind: turnstore.EventKindMessage, SchemaVersion: 1, Payload: prefixPayload},
		},
		TriggerTurn:      benchmark.FixtureTurn{Text: "final question", Origin: "cli"},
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
		Slug:          "variant-overrides",
		Title:         "Variant overrides check",
		Category:      benchmark.CategoryCompaction,
		AgentID:       "main",
		Origin:        benchmark.OriginOwner,
		FixtureJSON:   canon,
		ContentDigest: benchmark.ContentDigest(benchmark.CategoryCompaction, "main", canon),
		Surface:       "cli",
	})
	if err != nil {
		t.Fatalf("CreateActive: %v", err)
	}

	capModel := &captureRequestLLM{}
	cfg := appconfig.Default()
	cfg.Models.Definitions = map[string]model.Definition{
		"primary": {Provider: "openai", Model: "capture-llm"},
	}
	cfg.Models.Routing = map[string]string{"agent": "primary"}

	runner, err := benchmark.NewRunner(&benchmark.RunnerDeps{
		Store:  store,
		Config: benchmark.DefaultConfig(),
		VariantFactory: &benchmarkVariantFactory{
			cfg:    &cfg,
			models: capModel,
			logger: slog.New(slog.DiscardHandler),
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	cacheOff := false
	compactOn := true
	maxSrc := 50
	budget := int64(100000)
	if _, err := runner.Run(t.Context(), &benchmark.RunRequest{
		Mode:         benchmark.ModeLiveAB,
		Fixtures:     []string{fix.Slug},
		Trials:       1,
		K:            1,
		BudgetMicros: &budget,
		Variant: &benchmark.VariantConfig{
			Name:                      "overrides-on",
			PromptCachingEnabled:      &cacheOff,
			ThinkingMode:              benchmark.ThinkingModeSuppressed,
			CompactionEnabled:         &compactOn,
			CompactionMaxSourceTokens: &maxSrc,
		},
	}); err != nil {
		t.Fatalf("runner.Run: %v", err)
	}

	capModel.mu.Lock()
	defer capModel.mu.Unlock()
	if len(capModel.reqs) == 0 || capModel.reqs[0].Config == nil {
		t.Fatalf("expected captured LLMRequest with Config, got %d reqs", len(capModel.reqs))
	}
	gotCfg := capModel.reqs[0].Config
	if gotCfg.PromptCacheKey != "" {
		t.Errorf("PromptCacheKey = %q, want empty when PromptCachingEnabled=false", gotCfg.PromptCacheKey)
	}
	if gotCfg.ThinkingConfig == nil || gotCfg.ThinkingConfig.IncludeThoughts || gotCfg.ThinkingConfig.ThinkingLevel != "none" {
		t.Errorf("ThinkingConfig = %+v, want suppressed", gotCfg.ThinkingConfig)
	}
	sawCompacted := false
	for _, c := range capModel.reqs[0].Contents {
		for _, p := range c.Parts {
			if p != nil && strings.Contains(p.Text, "Compacted") {
				sawCompacted = true
			}
		}
	}
	if !sawCompacted {
		t.Errorf("expected history compaction summary in Contents under CompactionMaxSourceTokens=50")
	}
}
