package model

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/anggasct/aura/internal/platform/llm"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestOpenAIResponsesAdapter(t *testing.T) {
	var gotAuthorization string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Errorf("path = %q, want /v1/responses", r.URL.Path)
		}
		gotAuthorization = r.Header.Get("Authorization")
		writeFixture(t, w, fixtureBytes(t, "openai_responses.json"))
	}))
	defer srv.Close()

	adapter, err := NewOpenAIResponsesAdapter("gpt-5", srv.URL, "response-key", 0)
	if err != nil {
		t.Fatalf("NewOpenAIResponsesAdapter: %v", err)
	}
	responses, err := collect(adapter.GenerateContent(context.Background(), sampleRequest("hello"), false))
	if err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}
	if gotAuthorization != "Bearer response-key" {
		t.Errorf("Authorization = %q", gotAuthorization)
	}
	if len(responses) != 1 || responses[0].Content.Parts[0].Text != "Hello from Responses." {
		t.Fatalf("responses = %+v", responses)
	}
	if responses[0].UsageMetadata.TotalTokenCount != 13 {
		t.Errorf("usage = %+v", responses[0].UsageMetadata)
	}
}

func TestGeminiAdapter(t *testing.T) {
	var gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, ":generateContent") {
			t.Errorf("path = %q, want generateContent endpoint", r.URL.Path)
		}
		gotKey = r.Header.Get("x-goog-api-key")
		writeFixture(t, w, fixtureBytes(t, "gemini_response.json"))
	}))
	defer srv.Close()

	adapter, err := NewGeminiAdapter("gemini-2.5-pro", srv.URL, "gemini-key", 0)
	if err != nil {
		t.Fatalf("NewGeminiAdapter: %v", err)
	}
	responses, err := collect(adapter.GenerateContent(context.Background(), sampleRequest("hello"), false))
	if err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}
	if gotKey != "gemini-key" {
		t.Errorf("x-goog-api-key = %q", gotKey)
	}
	if len(responses) != 1 || responses[0].Content.Parts[0].Text != "Hello from Gemini." {
		t.Fatalf("responses = %+v", responses)
	}
}

func TestGeminiStreamFixture(t *testing.T) {
	fixture := fixtureBytes(t, "gemini_stream.txt")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeFixture(t, w, fixture)
	}))
	defer srv.Close()

	adapter, err := NewGeminiAdapter("gemini-2.5-pro", srv.URL, "gemini-key", 0)
	if err != nil {
		t.Fatalf("NewGeminiAdapter: %v", err)
	}
	responses, err := collect(adapter.GenerateContent(context.Background(), sampleRequest("hello"), true))
	if err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}
	var partials []string
	var final *llm.LLMResponse
	for _, r := range responses {
		if r.Partial {
			partials = append(partials, r.Content.Parts[0].Text)
			continue
		}
		final = r
	}
	if !slices.Equal(partials, []string{"Hello", " world"}) {
		t.Fatalf("partials = %v", partials)
	}
	if final == nil || !final.TurnComplete {
		t.Fatalf("final = %+v, want a complete terminal response", final)
	}
	if got := final.Content.Parts[0].Text; got != "Hello world" {
		t.Errorf("final text = %q, want %q", got, "Hello world")
	}
	if final.FinishReason != llm.FinishReasonStop {
		t.Errorf("final finish reason = %q, want %q", final.FinishReason, llm.FinishReasonStop)
	}
	if final.UsageMetadata == nil || final.UsageMetadata.TotalTokenCount != 8 {
		t.Errorf("final usage = %+v", final.UsageMetadata)
	}
}

func TestGeminiStreamTruncatedBeforeTerminal(t *testing.T) {
	fixture := fixtureBytes(t, "gemini_stream.txt")
	stopAt := bytes.Index(fixture, []byte(`"finishReason":"STOP"`))
	eventStart := bytes.LastIndex(fixture[:stopAt], []byte("\n\n"))
	truncated := fixture[:eventStart+2]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(truncated)
	}))
	defer srv.Close()

	adapter, err := NewGeminiAdapter("gemini-2.5-pro", srv.URL, "gemini-key", 0)
	if err != nil {
		t.Fatalf("NewGeminiAdapter: %v", err)
	}
	responses, err := collect(adapter.GenerateContent(context.Background(), sampleRequest("hello"), true))
	if err == nil {
		t.Fatal("expected truncation error, got nil")
	}
	wantCode(t, err, ErrorCodeStreamInvalid)
	if len(responses) == 0 {
		t.Error("partials should still be delivered before the truncation error")
	}
}

func TestModernProtocolBuildRouter(t *testing.T) {
	t.Setenv("TEST_MODEL_API_KEY", "key")
	router, err := BuildRouter(nil, Config{
		Definitions: map[string]Definition{
			"primary":   configuredDefinition(ProtocolOpenAIResponses, "gpt-5", "https://api.openai.com"),
			"auxiliary": configuredDefinition(ProtocolGeminiNative, "gemini-2.5-pro", "https://generativelanguage.googleapis.com"),
		},
	})
	if err != nil {
		t.Fatalf("BuildRouter: %v", err)
	}
	primary, err := router.For("turn")
	if err != nil {
		t.Fatalf("For(turn): %v", err)
	}
	if _, ok := primary.(*OpenAIResponsesAdapter); !ok {
		t.Fatalf("primary = %T, want *OpenAIResponsesAdapter", primary)
	}
	auxiliary, err := router.For("summarize")
	if err != nil {
		t.Fatalf("For(summarize): %v", err)
	}
	if _, ok := auxiliary.(*GeminiAdapter); !ok {
		t.Fatalf("auxiliary = %T, want *GeminiAdapter", auxiliary)
	}
}

func TestBuildRouterRejectsTaskWithoutCapability(t *testing.T) {
	t.Setenv("TEST_MODEL_API_KEY", "key")
	_, err := BuildRouter(nil, Config{
		Definitions: map[string]Definition{
			"primary": configuredDefinition(ProtocolOpenAIResponses, "gpt-5", "https://api.openai.com"),
		},
		Routing: map[string]string{"vision": "primary"},
	})
	if !fault.HasCode(err, ErrorCodeCapabilityUnsupported) {
		t.Fatalf("error = %v, want code %s", err, ErrorCodeCapabilityUnsupported)
	}
}

func TestModelTelemetryContainsSafeRequestMetadata(t *testing.T) {
	previous := slog.Default()
	var logs bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeFixture(t, w, fixtureBytes(t, "openai_responses.json"))
	}))
	defer srv.Close()

	adapter, err := NewOpenAIResponsesAdapter("gpt-5", srv.URL, "never-log-key", 0)
	if err != nil {
		t.Fatalf("NewOpenAIResponsesAdapter: %v", err)
	}
	request := sampleRequest("never-log-content")
	if _, err := collect(adapter.GenerateContent(WithTask(context.Background(), "summarize"), request, false)); err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}
	if !strings.Contains(logs.String(), "protocol=openai_responses") {
		t.Errorf("logs missing protocol: %s", logs.String())
	}
	if !strings.Contains(logs.String(), "model=gpt-5") || !strings.Contains(logs.String(), "task=summarize") {
		t.Errorf("logs missing model/task: %s", logs.String())
	}
	if !strings.Contains(logs.String(), "input_tokens=") || !strings.Contains(logs.String(), "retry_count=") {
		t.Errorf("logs missing usage/retry fields: %s", logs.String())
	}
	if strings.Contains(logs.String(), "never-log-key") || strings.Contains(logs.String(), "never-log-content") {
		t.Errorf("logs leaked secret or content: %s", logs.String())
	}
}

func TestBuildOpenAIResponsesAndGeminiThinkingNormalization(t *testing.T) {
	t.Run("openai responses effort mapping", func(t *testing.T) {
		cases := []struct {
			level      EffortLevel
			wantEffort string
		}{
			{EffortOff, ""},
			{EffortLow, "low"},
			{EffortMedium, "medium"},
			{EffortHigh, "high"},
			{EffortMax, "high"},
		}
		for _, tc := range cases {
			req := &llm.LLMRequest{
				Model:    "o4-mini",
				Contents: []*llm.Content{{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "hi"}}}},
				Config:   &llm.GenerateContentConfig{ThinkingConfig: ThinkingConfigForEffort(tc.level, nil)},
			}
			raw, err := buildOpenAIResponsesRequest(t.Context(), req, false, false, true, true, false)
			if err != nil {
				t.Fatalf("buildOpenAIResponsesRequest(%s): %v", tc.level, err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if tc.wantEffort == "" {
				if _, has := decoded["reasoning"]; has {
					t.Fatalf("off: reasoning = %v, want omitted", decoded["reasoning"])
				}
				continue
			}
			reasoning, ok := decoded["reasoning"].(map[string]any)
			if !ok || reasoning["effort"] != tc.wantEffort {
				t.Fatalf("level=%s reasoning = %v, want %q", tc.level, decoded["reasoning"], tc.wantEffort)
			}
			include, _ := decoded["include"].([]any)
			if len(include) != 1 || include[0] != "reasoning.encrypted_content" {
				t.Fatalf("level=%s include = %v, want [reasoning.encrypted_content]", tc.level, decoded["include"])
			}
		}
	})

	t.Run("gemini off and active levels without thinkingLevel conflict", func(t *testing.T) {
		reqOff := &llm.LLMRequest{
			Model:    "gemini-2.5-pro",
			Contents: []*llm.Content{{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "hi"}}}},
			Config:   &llm.GenerateContentConfig{ThinkingConfig: ThinkingConfigForEffort(EffortOff, nil)},
		}
		rawOff, err := buildGeminiRequestWithCaps(reqOff, true, true)
		if err != nil {
			t.Fatalf("buildGeminiRequestWithCaps(off): %v", err)
		}
		var decodedOff map[string]any
		if err := json.Unmarshal(rawOff, &decodedOff); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		genOff, ok := decodedOff["generationConfig"].(map[string]any)
		if !ok {
			t.Fatalf("gemini off generationConfig missing: %v", decodedOff)
		}
		tcOff, ok := genOff["thinkingConfig"].(map[string]any)
		if !ok {
			t.Fatalf("gemini off thinkingConfig missing: %v", genOff)
		}
		offBudget, ok := tcOff["thinkingBudget"].(float64)
		if !ok || int32(offBudget) != 0 {
			t.Fatalf("gemini off thinkingBudget = %v, want 0", tcOff["thinkingBudget"])
		}
		if _, hasLevel := tcOff["thinkingLevel"]; hasLevel {
			t.Fatalf("gemini off must omit thinkingLevel: %v", tcOff)
		}

		for _, tc := range []struct {
			level      EffortLevel
			wantBudget int32
		}{
			{EffortLow, 1024},
			{EffortMedium, 8192},
			{EffortHigh, 16384},
			{EffortMax, 24576},
		} {
			req := &llm.LLMRequest{
				Model:    "gemini-2.5-pro",
				Contents: []*llm.Content{{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "solve"}}}},
				Config:   &llm.GenerateContentConfig{ThinkingConfig: ThinkingConfigForEffort(tc.level, nil)},
			}
			raw, err := buildGeminiRequestWithCaps(req, true, true)
			if err != nil {
				t.Fatalf("buildGeminiRequestWithCaps(%s): %v", tc.level, err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			gen, ok := decoded["generationConfig"].(map[string]any)
			if !ok {
				t.Fatalf("gemini %s generationConfig missing: %v", tc.level, decoded)
			}
			tcMap, ok := gen["thinkingConfig"].(map[string]any)
			if !ok {
				t.Fatalf("gemini %s thinkingConfig missing: %v", tc.level, gen)
			}
			if tcMap["includeThoughts"] != true {
				t.Fatalf("gemini %s includeThoughts = %v, want true", tc.level, tcMap["includeThoughts"])
			}
			budgetVal, ok := tcMap["thinkingBudget"].(float64)
			if !ok || int32(budgetVal) != tc.wantBudget {
				t.Fatalf("gemini %s thinkingBudget = %v, want %d", tc.level, tcMap["thinkingBudget"], tc.wantBudget)
			}
			if _, hasLevel := tcMap["thinkingLevel"]; hasLevel {
				t.Fatalf("gemini %s must omit thinkingLevel when thinkingBudget is set: %v", tc.level, tcMap)
			}
		}
	})
}
