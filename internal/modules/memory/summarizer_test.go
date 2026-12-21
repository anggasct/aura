package memory

import (
	"context"
	"iter"
	"log/slog"
	"sync"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/model"
)

type stubSummaryLLM struct {
	text string
}

func (*stubSummaryLLM) Name() string {
	return "stub-summary-llm"
}

func (s *stubSummaryLLM) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		yield(&llm.LLMResponse{
			Content:      &llm.Content{Parts: []*llm.Part{{Text: s.text}}},
			TurnComplete: true,
		}, nil)
	}
}

type stubModelSource struct {
	mu    sync.Mutex
	llm   llm.LLM
	calls int
	names []string
}

func (s *stubModelSource) LLM(_ context.Context, name string) (llm.LLM, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	s.names = append(s.names, name)
	return s.llm, nil
}

type recordingLogHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (*recordingLogHandler) Enabled(_ context.Context, _ slog.Level) bool {
	return true
}

func (h *recordingLogHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}

func (h *recordingLogHandler) WithAttrs(_ []slog.Attr) slog.Handler {
	return h
}

func (h *recordingLogHandler) WithGroup(_ string) slog.Handler {
	return h
}

func (h *recordingLogHandler) warnCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	count := 0
	for i := range h.records {
		if h.records[i].Level == slog.LevelWarn {
			count++
		}
	}
	return count
}

func summaryCapabilities() model.Capabilities {
	return model.Capabilities{
		Tokenizer:        "cl100k_base",
		ContextTokens:    128000,
		StructuredOutput: true,
	}
}

func TestBuildSummaryResolvesProviderPresets(t *testing.T) {
	t.Parallel()

	routes := map[string]model.ModelRoute{
		"auxiliary": {Candidates: []string{"aux"}},
	}

	successCases := []struct {
		name         string
		modelConfig  model.Config
		wantProtocol string
		wantModel    string
	}{
		{
			name: "configured provider preset",
			modelConfig: model.Config{
				Providers: map[string]model.ProviderPreset{
					"router9": {
						Protocol:        model.ProtocolOpenAIChatCompat,
						BaseURL:         "https://router9.example/v1",
						AuthScheme:      model.ProviderAuthBearer,
						SessionBehavior: model.ProviderSessionNone,
					},
				},
				Definitions: map[string]model.Definition{
					"aux": {
						Provider:     "router9",
						Model:        "gpt-4o-mini",
						Capabilities: summaryCapabilities(),
					},
				},
			},
			wantProtocol: model.ProtocolOpenAIChatCompat,
			wantModel:    "gpt-4o-mini",
		},
		{
			name: "builtin provider preset",
			modelConfig: model.Config{
				Definitions: map[string]model.Definition{
					"aux": {
						Provider:     "anthropic",
						Model:        "claude-haiku",
						Capabilities: summaryCapabilities(),
					},
				},
			},
			wantProtocol: model.ProtocolAnthropicMessages,
			wantModel:    "claude-haiku",
		},
		{
			name: "custom inline provider",
			modelConfig: model.Config{
				Definitions: map[string]model.Definition{
					"aux": {
						Custom: &model.CustomProvider{
							Protocol:        model.ProtocolOpenAIResponses,
							BaseURL:         "https://custom.example/v1",
							AuthScheme:      model.ProviderAuthBearer,
							SessionBehavior: model.ProviderSessionNone,
						},
						Model:        "gpt-4.1-mini",
						Capabilities: summaryCapabilities(),
					},
				},
			},
			wantProtocol: model.ProtocolOpenAIResponses,
			wantModel:    "gpt-4.1-mini",
		},
		{
			name: "direct protocol",
			modelConfig: model.Config{
				Definitions: map[string]model.Definition{
					"aux": {
						Protocol:     model.ProtocolGeminiNative,
						Model:        "gemini-2.5-flash",
						Capabilities: summaryCapabilities(),
					},
				},
			},
			wantProtocol: model.ProtocolGeminiNative,
			wantModel:    "gemini-2.5-flash",
		},
	}

	for _, tc := range successCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := tc.modelConfig
			source := &stubModelSource{llm: &stubSummaryLLM{text: "archive backup digest"}}
			logHandler := &recordingLogHandler{}
			var observed []Observation
			observer := func(_ context.Context, obs *Observation) {
				if obs != nil {
					observed = append(observed, *obs)
				}
			}

			summaryModel, summarizer := BuildSummary(t.Context(), &cfg, routes, source, slog.New(logHandler), observer)
			if summaryModel == nil || summarizer == nil {
				t.Fatalf("BuildSummary() = (%v, %v), want non-nil model and summarizer", summaryModel, summarizer)
			}
			if summaryModel.Protocol != tc.wantProtocol {
				t.Fatalf("summaryModel.Protocol = %q, want %q", summaryModel.Protocol, tc.wantProtocol)
			}
			if summaryModel.Name != tc.wantModel {
				t.Fatalf("summaryModel.Name = %q, want %q", summaryModel.Name, tc.wantModel)
			}
			if len(observed) != 0 {
				t.Fatalf("observed = %+v, want none", observed)
			}
			if logHandler.warnCount() != 0 {
				t.Fatalf("warnCount = %d, want 0", logHandler.warnCount())
			}

			store := newFakeDocumentStore()
			service := rangeServiceWithStore(store)
			seedRangeSession(t, service, "sess-preset", 6)
			result, summarized, err := service.SummarizeClosedRange(t.Context(), "owner-1", "sess-preset", summaryModel, summarizer)
			if err != nil {
				t.Fatalf("SummarizeClosedRange(): %v", err)
			}
			if !summarized || result.Summary == "" {
				t.Fatalf("SummarizeClosedRange() = (%+v, %v), want summarized", result, summarized)
			}
			summaries, err := store.ListSessionDocumentsByKind(t.Context(), "owner-1", "sess-preset", KindSummary, 10)
			if err != nil {
				t.Fatalf("ListSessionDocumentsByKind(): %v", err)
			}
			if len(summaries) != 1 {
				t.Fatalf("summaries = %d, want 1", len(summaries))
			}
			if summaries[0].ModelProtocol != tc.wantProtocol || summaries[0].ModelName != tc.wantModel {
				t.Fatalf("persisted model = (%q, %q), want (%q, %q)", summaries[0].ModelProtocol, summaries[0].ModelName, tc.wantProtocol, tc.wantModel)
			}
		})
	}

	rejectCases := []struct {
		name        string
		modelConfig model.Config
		nilLogger   bool
	}{
		{
			name: "unknown provider preset degrades gracefully",
			modelConfig: model.Config{
				Definitions: map[string]model.Definition{
					"aux": {
						Provider:     "missing-provider",
						Model:        "gpt-4o-mini",
						Capabilities: summaryCapabilities(),
					},
				},
			},
		},
		{
			name: "invalid custom provider degrades gracefully",
			modelConfig: model.Config{
				Definitions: map[string]model.Definition{
					"aux": {
						Custom: &model.CustomProvider{
							Protocol:        "unsupported",
							BaseURL:         "https://custom.example",
							AuthScheme:      model.ProviderAuthBearer,
							SessionBehavior: model.ProviderSessionNone,
						},
						Model:        "gpt-4.1-mini",
						Capabilities: summaryCapabilities(),
					},
				},
			},
		},
		{
			name: "empty protocol degrades gracefully",
			modelConfig: model.Config{
				Definitions: map[string]model.Definition{
					"aux": {
						Model:        "gpt-4o-mini",
						Capabilities: summaryCapabilities(),
					},
				},
			},
		},
		{
			name: "unknown provider with nil logger degrades gracefully",
			modelConfig: model.Config{
				Definitions: map[string]model.Definition{
					"aux": {
						Provider:     "missing-provider",
						Model:        "gpt-4o-mini",
						Capabilities: summaryCapabilities(),
					},
				},
			},
			nilLogger: true,
		},
	}

	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := tc.modelConfig
			source := &stubModelSource{llm: &stubSummaryLLM{text: "unused"}}
			logHandler := &recordingLogHandler{}
			var logger *slog.Logger
			if !tc.nilLogger {
				logger = slog.New(logHandler)
			}
			var observed []Observation
			observer := func(_ context.Context, obs *Observation) {
				if obs != nil {
					observed = append(observed, *obs)
				}
			}

			summaryModel, summarizer := BuildSummary(t.Context(), &cfg, routes, source, logger, observer)
			if summaryModel != nil || summarizer != nil {
				t.Fatalf("BuildSummary() = (%+v, %v), want (nil, nil)", summaryModel, summarizer)
			}
			if source.calls != 0 {
				t.Fatalf("models.LLM calls = %d, want 0", source.calls)
			}
			if len(observed) != 1 || observed[0].Outcome != string(ErrorCodeUnavailable) {
				t.Fatalf("observed = %+v, want single %s observation", observed, ErrorCodeUnavailable)
			}
			if !tc.nilLogger && logHandler.warnCount() != 1 {
				t.Fatalf("warnCount = %d, want 1", logHandler.warnCount())
			}
		})
	}
}

type capturingPartsLLM struct {
	mu      sync.Mutex
	lastReq *llm.LLMRequest
	parts   []*llm.Part
}

func (*capturingPartsLLM) Name() string {
	return "capturing-parts-llm"
}

func (c *capturingPartsLLM) GenerateContent(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		c.mu.Lock()
		c.lastReq = req
		c.mu.Unlock()
		yield(&llm.LLMResponse{
			Content:      &llm.Content{Parts: c.parts},
			TurnComplete: true,
		}, nil)
	}
}

func TestLLMSummarizerStripsThoughtsAndSuppressesThinkingConfig(t *testing.T) {
	t.Parallel()

	t.Run("mixed thought and text persists only factual text", func(t *testing.T) {
		t.Parallel()
		fakeLLM := &capturingPartsLLM{
			parts: []*llm.Part{
				{Text: "internal chain of thought reasoning", Thought: true},
				{Text: "factual summary line 1. "},
				{Text: "more private reasoning", Thought: true},
				{Text: "factual summary line 2."},
			},
		}
		summarizer := &llmSummarizer{llm: fakeLLM, bound: memorySummaryOutputBound}
		store := newFakeDocumentStore()
		service := rangeServiceWithStore(store)
		seedRangeSession(t, service, "sess-mixed-thought", 6)

		result, summarized, err := service.SummarizeClosedRange(t.Context(), "owner-1", "sess-mixed-thought", capableModel(), summarizer)
		if err != nil {
			t.Fatalf("SummarizeClosedRange: %v", err)
		}
		if !summarized {
			t.Fatal("expected range to be summarized")
		}
		if fakeLLM.lastReq == nil || fakeLLM.lastReq.Config == nil || fakeLLM.lastReq.Config.ThinkingConfig == nil {
			t.Fatalf("expected ThinkingConfig on summary request, got %+v", fakeLLM.lastReq)
		}
		if fakeLLM.lastReq.Config.ThinkingConfig.IncludeThoughts {
			t.Fatal("expected IncludeThoughts=false on summary request")
		}
		want := "factual summary line 1. factual summary line 2."
		if result.Summary != want {
			t.Fatalf("Summary = %q, want %q", result.Summary, want)
		}
		summaries, err := store.ListSessionDocumentsByKind(t.Context(), "owner-1", "sess-mixed-thought", KindSummary, 10)
		if err != nil {
			t.Fatalf("ListSessionDocumentsByKind: %v", err)
		}
		if len(summaries) != 1 || summaries[0].Content != want {
			t.Fatalf("persisted summaries = %+v, want single %q", summaries, want)
		}
	})

	t.Run("thought-only response fails closed with unavailable", func(t *testing.T) {
		t.Parallel()
		fakeLLM := &capturingPartsLLM{
			parts: []*llm.Part{
				{Text: "only hidden thoughts here", Thought: true},
			},
		}
		summarizer := &llmSummarizer{llm: fakeLLM, bound: memorySummaryOutputBound}
		store := newFakeDocumentStore()
		service := rangeServiceWithStore(store)
		seedRangeSession(t, service, "sess-only-thought", 6)

		_, summarized, err := service.SummarizeClosedRange(t.Context(), "owner-1", "sess-only-thought", capableModel(), summarizer)
		if !fault.HasCode(err, ErrorCodeUnavailable) {
			t.Fatalf("thought-only err = %v, want %s", err, ErrorCodeUnavailable)
		}
		if summarized {
			t.Fatal("thought-only response must not mark range summarized")
		}
		summaries, err := store.ListSessionDocumentsByKind(t.Context(), "owner-1", "sess-only-thought", KindSummary, 10)
		if err != nil {
			t.Fatalf("ListSessionDocumentsByKind: %v", err)
		}
		if len(summaries) != 0 {
			t.Fatalf("persisted summaries = %+v, want none", summaries)
		}
	})
}
