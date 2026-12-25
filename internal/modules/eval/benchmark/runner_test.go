package benchmark

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

type recordingVariantFactory struct {
	mu    sync.Mutex
	order []string
	fn    func(ctx context.Context, in *TrialExecutionInput) (TrialExecutionResult, error)
}

func (f *recordingVariantFactory) ExecuteTrial(ctx context.Context, in *TrialExecutionInput) (TrialExecutionResult, error) {
	f.mu.Lock()
	f.order = append(f.order, in.Variant.Name+":"+in.Fixture.Slug)
	f.mu.Unlock()
	return f.fn(ctx, in)
}

func makeAssistantEvent(seq uint64, text string, u *llm.UsageMetadata, modelDefID string) turn.Event {
	ev, _ := turnstore.RuntimeEventFromLLM(replaySessionID, "t1", &llm.Event{
		ID:        "ev",
		Author:    "assistant",
		Timestamp: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC),
		LLMResponse: llm.LLMResponse{
			Content: &llm.Content{
				Role:  "model",
				Parts: []*llm.Part{{Text: text}},
			},
			UsageMetadata: u,
			FinishReason:  llm.FinishReasonStop,
			CustomMetadata: map[string]any{
				"model_definition_id": modelDefID,
			},
		},
	})
	ev.Sequence = seq
	return ev
}

func TestRunnerOfflineReplayAndRealHarnessDoomLoopAndCacheMetrics(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	now := time.Date(2026, 12, 19, 11, 0, 0, 0, time.UTC)
	store, err := NewSQLiteStore(db, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	args1, digest1, err := CanonicalArgsDigest(map[string]any{"q": "same"})
	if err != nil {
		t.Fatalf("CanonicalArgsDigest: %v", err)
	}
	spec := FixtureSpec{
		SchemaVersion: FixtureSchemaVersion,
		PrefixEvents:  []FixtureEvent{},
		TriggerTurn:   FixtureTurn{Text: "check status", Origin: "cli"},
		RecordedTools: []RecordedToolCall{
			{ToolName: "check_status", ArgsDigest: digest1, ArgsCanonical: args1, ResultJSON: json.RawMessage(`{"status":"pending"}`)},
			{ToolName: "check_status", ArgsDigest: digest1, ArgsCanonical: args1, ResultJSON: json.RawMessage(`{"status":"pending"}`)},
			{ToolName: "check_status", ArgsDigest: digest1, ArgsCanonical: args1, ResultJSON: json.RawMessage(`{"status":"pending"}`)},
			{ToolName: "check_status", ArgsDigest: digest1, ArgsCanonical: args1, ResultJSON: json.RawMessage(`{"status":"pending"}`)},
		},
		RecordedModel: []RecordedModelStep{
			{
				ToolCalls: []RecordedModelCall{{ID: "c1", Name: "check_status", Args: map[string]any{"q": "same"}}},
				Usage:     &llm.UsageMetadata{PromptTokenCount: 200, CachedContentTokenCount: 800, CandidatesTokenCount: 100, ThoughtsTokenCount: 50},
			},
			{
				ToolCalls: []RecordedModelCall{{ID: "c2", Name: "check_status", Args: map[string]any{"q": "same"}}},
				Usage:     &llm.UsageMetadata{PromptTokenCount: 200, CachedContentTokenCount: 800, CandidatesTokenCount: 100, ThoughtsTokenCount: 50},
			},
			{
				ToolCalls: []RecordedModelCall{{ID: "c3", Name: "check_status", Args: map[string]any{"q": "same"}}},
				Usage:     &llm.UsageMetadata{PromptTokenCount: 200, CachedContentTokenCount: 800, CandidatesTokenCount: 100, ThoughtsTokenCount: 50},
			},
			{
				Text:  "Stopped repeating after reflection nudge.",
				Usage: &llm.UsageMetadata{PromptTokenCount: 200, CachedContentTokenCount: 800, CandidatesTokenCount: 100, ThoughtsTokenCount: 50},
			},
		},
		ToolReplayPolicy: ToolReplayPolicyStrictDeny,
		Expectation: BenchmarkExpectation{
			Outcome:       "completed",
			RequiredKinds: []string{turnstore.EventKindMessage},
			MinScore:      100,
		},
	}
	rawSpec, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("marshal spec: %v", err)
	}
	_, canon, err := ValidateAndCanonicalizeFixture(rawSpec, nil)
	if err != nil {
		t.Fatalf("ValidateAndCanonicalizeFixture: %v", err)
	}
	fix, err := store.CreateActive(t.Context(), &CapturedFixtureInput{
		Slug:          "doom-loop-offline",
		Title:         "Doom loop offline replay",
		Category:      CategoryDoomLoop,
		AgentID:       "main",
		Origin:        OriginOwner,
		FixtureJSON:   canon,
		ContentDigest: ContentDigest(CategoryDoomLoop, "main", canon),
		Surface:       "cli",
	})
	if err != nil {
		t.Fatalf("CreateActive: %v", err)
	}

	runner, err := NewRunner(&RunnerDeps{
		Store:  store,
		Config: DefaultConfig(),
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	loopEnabled := true
	threshold := 2
	var progressCount int
	ctx := operation.WithProgress(t.Context(), func(_ operation.ProgressUpdate) {
		progressCount++
	})
	report, err := runner.Run(ctx, &RunRequest{
		Mode:     ModeOfflineReplay,
		Fixtures: []string{fix.Slug},
		Trials:   2,
		K:        2,
		Variant: &VariantConfig{
			Name:                 "loop-breaker-on",
			LoopBreakerEnabled:   &loopEnabled,
			LoopBreakerThreshold: &threshold,
		},
	})
	if err != nil {
		t.Fatalf("Runner.Run: %v", err)
	}
	if progressCount != 2 {
		t.Errorf("progress updates = %d, want 2", progressCount)
	}
	if report.TotalCostMicros != 0 {
		t.Errorf("offline_replay cost = %d, want 0", report.TotalCostMicros)
	}
	if report.PromptTokensTotal == 0 || report.CachedTokensTotal == 0 || report.ThinkingTokensTotal == 0 {
		t.Errorf("expected prompt/cached/thinking tokens extracted: prompt=%d cached=%d thinking=%d",
			report.PromptTokensTotal, report.CachedTokensTotal, report.ThinkingTokensTotal)
	}
	if report.CacheHitRatio < 0.79 || report.CacheHitRatio > 0.81 {
		t.Errorf("cache_hit_ratio = %f, want ~0.80", report.CacheHitRatio)
	}
}

func TestRunnerLiveABInterleavingAndBudgetExhaustion(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	store, err := NewSQLiteStore(db, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	canon := sampleCanonicalFixture(t, "answer cleanly")
	fix, err := store.CreateActive(t.Context(), &CapturedFixtureInput{
		Slug:          "live-ab-case",
		Title:         "Live A/B fixture",
		Category:      CategoryRegression,
		AgentID:       "main",
		Origin:        OriginOwner,
		FixtureJSON:   canon,
		ContentDigest: ContentDigest(CategoryRegression, "main", canon),
		Surface:       "cli",
	})
	if err != nil {
		t.Fatalf("CreateActive: %v", err)
	}

	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:               "primary",
		Currency:                        "USD",
		MicrosPerMillionInputTokens:     10000000,
		MicrosPerMillionOutputTokens:    20000000,
		MicrosPerMillionCacheTokens:     2000000,
		MicrosPerMillionReasoningTokens: 15000000,
		EffectiveFrom:                   now.Add(-time.Hour),
		MaxReservationRate:              100,
	}); err != nil {
		t.Fatalf("prices.Put: %v", err)
	}

	factory := &recordingVariantFactory{
		fn: func(_ context.Context, _ *TrialExecutionInput) (TrialExecutionResult, error) {
			ev := makeAssistantEvent(1, "clean reply", &llm.UsageMetadata{
				PromptTokenCount:        100,
				CachedContentTokenCount: 50,
				CandidatesTokenCount:    20,
				ThoughtsTokenCount:      10,
			}, "primary")
			return TrialExecutionResult{
				Outcome:           "completed",
				Events:            []turn.Event{ev},
				AssistantReply:    "clean reply",
				ModelDefinitionID: "primary",
			}, nil
		},
	}

	runner, err := NewRunner(&RunnerDeps{
		Store:          store,
		Config:         DefaultConfig(),
		VariantFactory: factory,
		Prices:         &PriceRegistryPricer{Registry: prices, Currency: "USD"},
		Now:            func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	budget := int64(50000)
	ab, err := runner.RunAB(t.Context(), &RunABRequest{
		Mode:             ModeLiveAB,
		Fixtures:         []string{fix.ID},
		Trials:           2,
		K:                2,
		BudgetMicros:     &budget,
		BaselineVariant:  &VariantConfig{Name: "A"},
		CandidateVariant: &VariantConfig{Name: "B"},
	})
	if err != nil {
		t.Fatalf("RunAB: %v", err)
	}
	wantOrder := []string{"A:live-ab-case", "B:live-ab-case", "A:live-ab-case", "B:live-ab-case"}
	if !slices.Equal(factory.order, wantOrder) {
		t.Fatalf("interleaving order = %v, want %v", factory.order, wantOrder)
	}
	if ab.Compare.Verdict != VerdictPass {
		t.Fatalf("verdict = %s, want pass (violations=%+v)", ab.Compare.Verdict, ab.Compare.Violations)
	}
	if ab.Baseline.TotalCostMicros == 0 || ab.Candidate.TotalCostMicros == 0 {
		t.Fatalf("expected non-zero priced cost in live_ab: base=%d cand=%d", ab.Baseline.TotalCostMicros, ab.Candidate.TotalCostMicros)
	}

	tightBudget := int64(1000)
	abExhausted, err := runner.RunAB(t.Context(), &RunABRequest{
		Mode:             ModeLiveAB,
		Fixtures:         []string{fix.ID},
		Trials:           3,
		K:                1,
		BudgetMicros:     &tightBudget,
		BaselineVariant:  &VariantConfig{Name: "A"},
		CandidateVariant: &VariantConfig{Name: "B"},
	})
	if err != nil {
		t.Fatalf("RunAB tight budget: %v", err)
	}
	if abExhausted.Candidate.Status != RunStatusBudgetExhausted {
		t.Errorf("candidate status = %s, want %s", abExhausted.Candidate.Status, RunStatusBudgetExhausted)
	}
	if abExhausted.Compare.Verdict != VerdictInconclusiveBudget {
		t.Errorf("verdict = %s, want %s", abExhausted.Compare.Verdict, VerdictInconclusiveBudget)
	}

	zeroBudget := int64(0)
	abZero, err := runner.RunAB(t.Context(), &RunABRequest{
		Mode:             ModeLiveAB,
		Fixtures:         []string{fix.ID},
		Trials:           2,
		K:                1,
		BudgetMicros:     &zeroBudget,
		BaselineVariant:  &VariantConfig{Name: "A"},
		CandidateVariant: &VariantConfig{Name: "B"},
	})
	if err != nil {
		t.Fatalf("RunAB zero budget: %v", err)
	}
	if abZero.Baseline.Status != RunStatusBudgetExhausted || abZero.Candidate.Status != RunStatusBudgetExhausted {
		t.Errorf("zero budget statuses = (%s, %s), want budget_exhausted", abZero.Baseline.Status, abZero.Candidate.Status)
	}
	if abZero.Baseline.TrialsCompleted != 0 || abZero.Candidate.TrialsCompleted != 0 {
		t.Errorf("zero budget executed trials = (%d, %d), want (0, 0)", abZero.Baseline.TrialsCompleted, abZero.Candidate.TrialsCompleted)
	}
	if abZero.Compare.Verdict != VerdictInconclusiveBudget {
		t.Errorf("zero budget verdict = %s, want %s", abZero.Compare.Verdict, VerdictInconclusiveBudget)
	}
}
