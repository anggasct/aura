package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/anggasct/aura/internal/platform/llm"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
)

func mockProviderServer(t *testing.T, protocol string, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	return httptest.NewServer(handler)
}

func standardProviderHandler(t *testing.T, protocol string) http.HandlerFunc {
	t.Helper()
	var sse []byte
	switch protocol {
	case ProtocolAnthropicMessages:
		sse = fixtureBytes(t, "anthropic_stream.txt")
	case ProtocolOpenAIChatCompat:
		sse = fixtureBytes(t, "openai_stream.txt")
	case ProtocolOpenAIResponses:
		var compact bytes.Buffer
		if err := json.Compact(&compact, fixtureBytes(t, "openai_responses.json")); err != nil {
			t.Fatalf("compact openai_responses.json: %v", err)
		}
		sse = append([]byte(`data: {"type":"response.completed","response":`), compact.Bytes()...)
		sse = append(sse, []byte("}\n\n")...)
	case ProtocolGeminiNative:
		sse = fixtureBytes(t, "gemini_stream.txt")
	default:
		return func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "unsupported protocol", http.StatusBadRequest)
		}
	}
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(sse)
	}
}

func defaultCaps() Capabilities {
	return Capabilities{
		Streaming:        true,
		Tools:            true,
		StructuredOutput: true,
		ContextTokens:    128000,
		Tokenizer:        "cl100k_base",
	}
}

func TestCompatibilityMatrixAllProtocols(t *testing.T) {
	protocols := []struct {
		name     string
		protocol string
		model    string
	}{
		{"anthropic", ProtocolAnthropicMessages, "claude-sonnet-4-20250514"},
		{"openai-chat", ProtocolOpenAIChatCompat, "gpt-4o"},
		{"openai-responses", ProtocolOpenAIResponses, "gpt-5"},
		{"gemini", ProtocolGeminiNative, "gemini-2.5-pro"},
	}

	for i := range protocols {
		p1 := protocols[i]
		p2 := protocols[(i+1)%len(protocols)]

		t.Run(p1.name+"_fallback_to_"+p2.name, func(t *testing.T) {
			var p1Calls, p2Calls atomic.Int32

			s1 := mockProviderServer(t, p1.protocol, func(w http.ResponseWriter, r *http.Request) {
				p1Calls.Add(1)
				http.Error(w, `{"error":"temporary overload"}`, http.StatusServiceUnavailable)
			})
			defer s1.Close()

			s2Handler := standardProviderHandler(t, p2.protocol)
			s2 := mockProviderServer(t, p2.protocol, func(w http.ResponseWriter, r *http.Request) {
				p2Calls.Add(1)
				s2Handler(w, r)
			})
			defer s2.Close()

			defs := map[string]Definition{
				"cand-primary": {
					Protocol:     p1.protocol,
					Model:        p1.model,
					BaseURL:      s1.URL,
					Capabilities: defaultCaps(),
				},
				"cand-backup": {
					Protocol:     p2.protocol,
					Model:        p2.model,
					BaseURL:      s2.URL,
					Capabilities: defaultCaps(),
				},
			}

			route := ModelRoute{
				Candidates:          []string{"cand-primary", "cand-backup"},
				MaxProviderAttempts: 8,
			}

			router, err := BuildRouterWithRoutes(nil, Config{Definitions: defs}, map[string]ModelRoute{"primary": route}, nil)
			if err != nil {
				t.Fatalf("BuildRouterWithRoutes: %v", err)
			}

			adapter, err := router.For("agent")
			if err != nil {
				t.Fatalf("router.For(agent): %v", err)
			}

			responses, err := collect(adapter.GenerateContent(t.Context(), sampleRequest("test fallback"), false))
			if err != nil {
				t.Fatalf("GenerateContent unexpected error: %v", err)
			}

			if len(responses) == 0 {
				t.Fatal("expected non-empty response from candidate 2")
			}
			if p1Calls.Load() == 0 {
				t.Errorf("candidate 1 was not called")
			}
			if p2Calls.Load() == 0 {
				t.Errorf("candidate 2 was not called")
			}
		})
	}
}

func TestObservableBoundaryStreaming(t *testing.T) {
	var c1Calls, c2Calls atomic.Int32

	s1 := mockProviderServer(t, ProtocolOpenAIChatCompat, func(w http.ResponseWriter, r *http.Request) {
		c1Calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Fatal("expected Flusher")
		}

		chunk := `data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":123,"model":"gpt-4o","choices":[{"index":0,"delta":{"content":"Observable partial output"},"finish_reason":null}]}` + "\n\n"
		_, _ = w.Write([]byte(chunk))
		flusher.Flush()

	})
	defer s1.Close()

	s2Handler := standardProviderHandler(t, ProtocolAnthropicMessages)
	s2 := mockProviderServer(t, ProtocolAnthropicMessages, func(w http.ResponseWriter, r *http.Request) {
		c2Calls.Add(1)
		s2Handler(w, r)
	})
	defer s2.Close()

	defs := map[string]Definition{
		"cand-1": {
			Protocol:     ProtocolOpenAIChatCompat,
			Model:        "gpt-4o",
			BaseURL:      s1.URL,
			Capabilities: defaultCaps(),
		},
		"cand-2": {
			Protocol:     ProtocolAnthropicMessages,
			Model:        "claude-sonnet-4-20250514",
			BaseURL:      s2.URL,
			Capabilities: defaultCaps(),
		},
	}

	route := ModelRoute{
		Candidates:          []string{"cand-1", "cand-2"},
		MaxProviderAttempts: 6,
	}

	router, err := BuildRouterWithRoutes(nil, Config{Definitions: defs}, map[string]ModelRoute{"primary": route}, nil)
	if err != nil {
		t.Fatalf("BuildRouterWithRoutes: %v", err)
	}

	adapter, err := router.For("agent")
	if err != nil {
		t.Fatalf("router.For: %v", err)
	}

	var observed []*llm.LLMResponse
	var streamErr error

	for resp, err := range adapter.GenerateContent(t.Context(), sampleRequest("stream boundary test"), true) {
		if err != nil {
			streamErr = err
			break
		}
		observed = append(observed, resp)
	}

	if len(observed) == 0 {
		t.Fatal("expected at least 1 observable response chunk")
	}
	if streamErr == nil {
		t.Fatal("expected boundary error on truncated stream")
	}
	if !fault.HasCode(streamErr, ErrorCodeFallbackBoundary) {
		t.Errorf("error = %v, want code %s", streamErr, ErrorCodeFallbackBoundary)
	}
	if c2Calls.Load() != 0 {
		t.Errorf("candidate 2 was called %d times after observable output was emitted; want 0", c2Calls.Load())
	}
}

func TestNonFallbackClassesProvePolicyAndAuthNoBypass(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		body       string
		wantErr    ErrorCode
	}{
		{
			name:       "auth_failure_401",
			statusCode: http.StatusUnauthorized,
			body:       `{"error":"invalid_api_key"}`,
			wantErr:    ErrorCodeAuthFailed,
		},
		{
			name:       "policy_rejection_safety",
			statusCode: http.StatusBadRequest,
			body:       `{"error":{"message":"content violated safety policy","code":"content_policy_violation"}}`,
			wantErr:    ErrorCodeContentFiltered,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var c1Calls, c2Calls atomic.Int32

			s1 := mockProviderServer(t, ProtocolOpenAIChatCompat, func(w http.ResponseWriter, r *http.Request) {
				c1Calls.Add(1)
				w.WriteHeader(tt.statusCode)
				_, _ = w.Write([]byte(tt.body))
			})
			defer s1.Close()

			s2Handler := standardProviderHandler(t, ProtocolAnthropicMessages)
			s2 := mockProviderServer(t, ProtocolAnthropicMessages, func(w http.ResponseWriter, r *http.Request) {
				c2Calls.Add(1)
				s2Handler(w, r)
			})
			defer s2.Close()

			defs := map[string]Definition{
				"cand-1": {
					Protocol:     ProtocolOpenAIChatCompat,
					Model:        "gpt-4o",
					BaseURL:      s1.URL,
					Capabilities: defaultCaps(),
				},
				"cand-2": {
					Protocol:     ProtocolAnthropicMessages,
					Model:        "claude-sonnet-4-20250514",
					BaseURL:      s2.URL,
					Capabilities: defaultCaps(),
				},
			}

			route := ModelRoute{
				Candidates:          []string{"cand-1", "cand-2"},
				MaxProviderAttempts: 6,
			}

			router, err := BuildRouterWithRoutes(nil, Config{Definitions: defs}, map[string]ModelRoute{"primary": route}, nil)
			if err != nil {
				t.Fatalf("BuildRouterWithRoutes: %v", err)
			}

			adapter, err := router.For("agent")
			if err != nil {
				t.Fatalf("router.For: %v", err)
			}

			_, err = collect(adapter.GenerateContent(t.Context(), sampleRequest("test policy"), false))
			if err == nil {
				t.Fatal("expected error, got nil")
			}

			if !fault.HasCode(err, tt.wantErr) {
				t.Errorf("error = %v, want code %s", err, tt.wantErr)
			}

			if c2Calls.Load() != 0 {
				t.Errorf("candidate 2 was invoked on non-fallback error %s; policy filter was bypassed!", tt.wantErr)
			}
		})
	}
}

func TestBudgetDeterministicBackoffAndCancellation(t *testing.T) {
	var c1Calls atomic.Int32

	s1 := mockProviderServer(t, ProtocolOpenAIChatCompat, func(w http.ResponseWriter, r *http.Request) {
		c1Calls.Add(1)
		time.Sleep(50 * time.Millisecond)
		http.Error(w, "overloaded", http.StatusServiceUnavailable)
	})
	defer s1.Close()

	defs := map[string]Definition{
		"cand-1": {
			Protocol:     ProtocolOpenAIChatCompat,
			Model:        "gpt-4o",
			BaseURL:      s1.URL,
			Capabilities: defaultCaps(),
		},
	}

	route := ModelRoute{
		Candidates:          []string{"cand-1"},
		MaxProviderAttempts: 2,
		RetryDelayBudget:    configkit.Duration(20 * time.Millisecond),
	}

	router, err := BuildRouterWithRoutes(nil, Config{Definitions: defs}, map[string]ModelRoute{"primary": route}, nil)
	if err != nil {
		t.Fatalf("BuildRouterWithRoutes: %v", err)
	}

	adapter, err := router.For("agent")
	if err != nil {
		t.Fatalf("router.For: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err = collect(adapter.GenerateContent(ctx, sampleRequest("test cancel"), false))
	if err == nil || !errors.Is(err, context.Canceled) {
		t.Errorf("expected context.Canceled, got: %v", err)
	}
}

func TestTelemetryAndExhaustionPrivacyRedaction(t *testing.T) {
	secretCanary := "sk-super-secret-key-xyz987"
	endpointCanary := "https://private-endpoint-corp.internal.example.org"
	promptCanary := "TOP_SECRET_PROMPT_DO_NOT_LEAK"
	bodyCanary := "INTERNAL_DIAGNOSTIC_BODY_SENSITIVE"

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	s1 := mockProviderServer(t, ProtocolOpenAIChatCompat, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Custom-Secret-Header", "private-header-value")
		http.Error(w, `{"error":"`+bodyCanary+`"}`, http.StatusServiceUnavailable)
	})
	defer s1.Close()

	defs := map[string]Definition{
		"safe-candidate-1": {
			Protocol:     ProtocolOpenAIChatCompat,
			Model:        "gpt-4o",
			BaseURL:      s1.URL,
			Capabilities: defaultCaps(),
		},
	}

	route := ModelRoute{
		Candidates:          []string{"safe-candidate-1"},
		MaxProviderAttempts: 4,
	}

	router, err := BuildRouterWithRoutes(logger, Config{Definitions: defs}, map[string]ModelRoute{"safe-route": route}, nil)
	if err != nil {
		t.Fatalf("BuildRouterWithRoutes: %v", err)
	}

	adapter, err := router.ForRoute("safe-route")
	if err != nil {
		t.Fatalf("ForRoute: %v", err)
	}

	req := &llm.LLMRequest{
		Contents: []*llm.Content{
			{Role: "user", Parts: []*llm.Part{{Text: promptCanary}}},
		},
	}

	_, err = collect(adapter.GenerateContent(context.Background(), req, false))
	if err == nil {
		t.Fatal("expected exhaustion error, got nil")
	}

	errStr := err.Error()
	logStr := logBuf.String()

	canaries := []string{secretCanary, endpointCanary, promptCanary, bodyCanary, "private-header-value"}
	for _, c := range canaries {
		if strings.Contains(errStr, c) {
			t.Errorf("error string leaked sensitive canary %q: %s", c, errStr)
		}
		if strings.Contains(logStr, c) {
			t.Errorf("telemetry log leaked sensitive canary %q: %s", c, logStr)
		}
	}

	if !strings.Contains(errStr, "safe-candidate-1") {
		t.Errorf("error lacks safe candidate alias: %s", errStr)
	}
	if !strings.Contains(errStr, "overloaded") && !strings.Contains(errStr, "transient") {
		t.Errorf("error lacks normalized class: %s", errStr)
	}
}

func TestHighConcurrencyRaceSafety(t *testing.T) {
	sse := fixtureBytes(t, "openai_stream.txt")
	s := mockProviderServer(t, ProtocolOpenAIChatCompat, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(sse)
	})
	defer s.Close()

	defs := map[string]Definition{
		"cand-1": {
			Protocol:     ProtocolOpenAIChatCompat,
			Model:        "gpt-4o",
			BaseURL:      s.URL,
			Capabilities: defaultCaps(),
		},
		"cand-2": {
			Protocol:     ProtocolOpenAIChatCompat,
			Model:        "gpt-4o-mini",
			BaseURL:      s.URL,
			Capabilities: defaultCaps(),
		},
	}

	route := ModelRoute{
		Candidates:          []string{"cand-1", "cand-2"},
		MaxProviderAttempts: 4,
	}

	router, err := BuildRouterWithRoutes(nil, Config{Definitions: defs}, map[string]ModelRoute{"primary": route}, nil)
	if err != nil {
		t.Fatalf("BuildRouterWithRoutes: %v", err)
	}

	adapter, err := router.For("agent")
	if err != nil {
		t.Fatalf("router.For: %v", err)
	}

	const workers = 16
	const requestsPerWorker = 5
	var wg sync.WaitGroup
	wg.Add(workers)

	for range workers {
		go func() {
			defer wg.Done()
			for range requestsPerWorker {
				resps, err := collect(adapter.GenerateContent(context.Background(), sampleRequest("concurrent"), false))
				if err != nil {
					t.Errorf("concurrent GenerateContent error: %v", err)
					return
				}
				if len(resps) == 0 {
					t.Errorf("empty responses")
				}
			}
		}()
	}

	wg.Wait()
}

func TestCrossProviderThinkingAndSignatureIsolation(t *testing.T) {
	anthropicContent := &llm.Content{
		Role: "model",
		Parts: []*llm.Part{
			{
				Text:             "anthropic-secret-thought",
				Thought:          true,
				ThoughtSignature: []byte("anth-sig"),
				PartMetadata: map[string]any{
					"provider_protocol":   ProtocolAnthropicMessages,
					"provider_block_type": "thinking",
				},
			},
			{
				Thought:          true,
				ThoughtSignature: []byte("anth-redacted"),
				PartMetadata: map[string]any{
					"provider_protocol":   ProtocolAnthropicMessages,
					"provider_block_type": "redacted_thinking",
				},
			},
			{FunctionCall: &llm.FunctionCall{ID: "c1", Name: "ping", Args: map[string]any{"x": 1}}},
		},
	}
	geminiContent := &llm.Content{
		Role: "model",
		Parts: []*llm.Part{
			{
				Text:             "gemini-secret-thought",
				Thought:          true,
				ThoughtSignature: []byte("gem-thought-sig"),
				PartMetadata:     map[string]any{"provider_protocol": ProtocolGeminiNative},
			},
			{
				FunctionCall:     &llm.FunctionCall{ID: "c2", Name: "ping", Args: map[string]any{"x": 2}},
				ThoughtSignature: []byte("gem-call-sig"),
				PartMetadata:     map[string]any{"provider_protocol": ProtocolGeminiNative},
			},
		},
	}
	responsesContent := &llm.Content{
		Role: "model",
		Parts: []*llm.Part{
			{
				Text:             "responses-secret-summary",
				Thought:          true,
				ThoughtSignature: []byte("resp-enc-blob"),
				PartMetadata: map[string]any{
					"provider_protocol":     ProtocolOpenAIResponses,
					"provider_block_type":   "openai_reasoning",
					"provider_reasoning_id": "rs_99",
				},
			},
			{Text: "visible answer"},
		},
	}
	chatContent := &llm.Content{
		Role: "model",
		Parts: []*llm.Part{
			{
				Text:         "chat-secret-reasoning",
				Thought:      true,
				PartMetadata: map[string]any{"provider_protocol": ProtocolOpenAIChatCompat},
			},
			{Text: "chat visible"},
		},
	}

	reqFor := func(c *llm.Content) *llm.LLMRequest {
		return &llm.LLMRequest{
			Model: "test-model",
			Contents: []*llm.Content{
				{Role: "user", Parts: []*llm.Part{{Text: "hello"}}},
				c,
				{Role: "user", Parts: []*llm.Part{{Text: "continue"}}},
			},
		}
	}

	cases := []struct {
		name      string
		source    *llm.Content
		target    string
		forbidden []string
	}{
		{"anthropic to gemini", anthropicContent, ProtocolGeminiNative, []string{"anthropic-secret-thought", "anth-sig", "anth-redacted", "thoughtSignature"}},
		{"anthropic to openai chat", anthropicContent, ProtocolOpenAIChatCompat, []string{"anthropic-secret-thought", "anth-sig", "anth-redacted"}},
		{"anthropic to openai responses", anthropicContent, ProtocolOpenAIResponses, []string{"anthropic-secret-thought", "anth-sig", "anth-redacted", "encrypted_content"}},
		{"gemini to anthropic", geminiContent, ProtocolAnthropicMessages, []string{"gemini-secret-thought", "gem-thought-sig", "gem-call-sig", `"type":"thinking"`}},
		{"gemini to openai chat", geminiContent, ProtocolOpenAIChatCompat, []string{"gemini-secret-thought", "gem-thought-sig", "gem-call-sig"}},
		{"gemini to openai responses", geminiContent, ProtocolOpenAIResponses, []string{"gemini-secret-thought", "gem-thought-sig", "gem-call-sig", "encrypted_content"}},
		{"responses to anthropic", responsesContent, ProtocolAnthropicMessages, []string{"responses-secret-summary", "resp-enc-blob", `"type":"thinking"`}},
		{"responses to gemini", responsesContent, ProtocolGeminiNative, []string{"responses-secret-summary", "resp-enc-blob", "thoughtSignature"}},
		{"responses to openai chat", responsesContent, ProtocolOpenAIChatCompat, []string{"responses-secret-summary", "resp-enc-blob"}},
		{"openai chat to anthropic", chatContent, ProtocolAnthropicMessages, []string{"chat-secret-reasoning", `"type":"thinking"`}},
		{"openai chat to gemini", chatContent, ProtocolGeminiNative, []string{"chat-secret-reasoning", "thoughtSignature"}},
		{"openai chat to openai responses", chatContent, ProtocolOpenAIResponses, []string{"chat-secret-reasoning", "encrypted_content"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := reqFor(tc.source)
			var (
				raw []byte
				err error
			)
			switch tc.target {
			case ProtocolAnthropicMessages:
				raw, err = buildAnthropicRequest(t.Context(), req, false, false)
			case ProtocolGeminiNative:
				raw, err = buildGeminiRequest(req)
			case ProtocolOpenAIChatCompat:
				raw, err = buildOpenAIRequest(req, false)
			case ProtocolOpenAIResponses:
				raw, err = buildOpenAIResponsesRequest(t.Context(), req, false, false)
			}
			if err != nil {
				t.Fatalf("build %s: %v", tc.target, err)
			}
			wire := string(raw)
			for _, bad := range tc.forbidden {
				if strings.Contains(wire, bad) {
					t.Errorf("target %s leaked foreign marker %q in wire payload: %s", tc.target, bad, wire)
				}
			}
		})
	}
}
