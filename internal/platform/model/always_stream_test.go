package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/anggasct/aura/internal/platform/llm"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func compactFixture(t *testing.T, name string) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, fixtureBytes(t, name)); err != nil {
		t.Fatalf("compact %s: %v", name, err)
	}
	return buf.Bytes()
}

func TestAlwaysStreamCapableModelsWhenCallerRequestsNonStreaming(t *testing.T) {
	responsesSSE := []byte(
		"data: {\"type\":\"response.output_text.delta\",\"delta\":\"Hello \"}\n\n" +
			"data: {\"type\":\"response.output_text.delta\",\"delta\":\"from Responses.\"}\n\n" +
			"data: {\"type\":\"response.completed\",\"response\":" + string(compactFixture(t, "openai_responses.json")) + "}\n\n",
	)
	cases := []struct {
		name      string
		protocol  string
		modelName string
		wantText  string
		wantIn    int32
		wantOut   int32
		sseBody   []byte
		checkReq  func(t *testing.T, r *http.Request, body []byte)
	}{
		{
			name:      "openai_chat_compat",
			protocol:  ProtocolOpenAIChatCompat,
			modelName: "gpt-4o",
			wantText:  "Hello world",
			wantIn:    3,
			wantOut:   2,
			sseBody:   fixtureBytes(t, "openai_stream.txt"),
			checkReq: func(t *testing.T, _ *http.Request, body []byte) {
				var payload struct {
					Stream     bool                 `json:"stream"`
					StreamOpts *openaiStreamOptions `json:"stream_options"`
				}
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Errorf("unmarshal request: %v", err)
					return
				}
				if !payload.Stream {
					t.Errorf("wire stream = false, want true")
				}
				if payload.StreamOpts == nil || !payload.StreamOpts.IncludeUsage {
					t.Errorf("wire stream_options.include_usage not enabled")
				}
			},
		},
		{
			name:      "anthropic_messages",
			protocol:  ProtocolAnthropicMessages,
			modelName: "claude-sonnet-4-20250514",
			wantText:  "Hello Claude",
			wantIn:    5,
			wantOut:   2,
			sseBody:   fixtureBytes(t, "anthropic_stream.txt"),
			checkReq: func(t *testing.T, _ *http.Request, body []byte) {
				var payload struct {
					Stream bool `json:"stream"`
				}
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Errorf("unmarshal request: %v", err)
					return
				}
				if !payload.Stream {
					t.Errorf("wire stream = false, want true")
				}
			},
		},
		{
			name:      "openai_responses",
			protocol:  ProtocolOpenAIResponses,
			modelName: "gpt-5",
			wantText:  "Hello from Responses.",
			wantIn:    9,
			wantOut:   4,
			sseBody:   responsesSSE,
			checkReq: func(t *testing.T, _ *http.Request, body []byte) {
				var payload struct {
					Stream bool `json:"stream"`
				}
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Errorf("unmarshal request: %v", err)
					return
				}
				if !payload.Stream {
					t.Errorf("wire stream = false, want true")
				}
			},
		},
		{
			name:      "gemini_native",
			protocol:  ProtocolGeminiNative,
			modelName: "gemini-2.5-pro",
			wantText:  "Hello world",
			wantIn:    3,
			wantOut:   5,
			sseBody:   fixtureBytes(t, "gemini_stream.txt"),
			checkReq: func(t *testing.T, r *http.Request, _ []byte) {
				if !strings.Contains(r.URL.Path, ":streamGenerateContent") || r.URL.Query().Get("alt") != "sse" {
					t.Errorf("wire URL = %s, want :streamGenerateContent?alt=sse", r.URL.String())
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read body: %v", err)
					http.Error(w, "read failed", http.StatusInternalServerError)
					return
				}
				tc.checkReq(t, r, body)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write(tc.sseBody)
			}))
			defer srv.Close()

			defs := map[string]Definition{
				"primary": {
					Protocol:     tc.protocol,
					Model:        tc.modelName,
					BaseURL:      srv.URL,
					Capabilities: defaultCaps(),
				},
			}
			router, err := BuildRouterWithRoutes(nil, Config{Definitions: defs}, map[string]ModelRoute{
				"primary": {Candidates: []string{"primary"}},
			}, nil)
			if err != nil {
				t.Fatalf("BuildRouterWithRoutes: %v", err)
			}
			adapter, err := router.For("agent")
			if err != nil {
				t.Fatalf("router.For: %v", err)
			}

			resps, err := collect(adapter.GenerateContent(t.Context(), sampleRequest("hello"), false))
			if err != nil {
				t.Fatalf("GenerateContent: %v", err)
			}
			if hits.Load() != 1 {
				t.Fatalf("server hits = %d, want 1", hits.Load())
			}
			if len(resps) != 1 {
				t.Fatalf("responses = %d, want 1 final response with zero partials", len(resps))
			}
			final := resps[0]
			if final.Partial {
				t.Errorf("final.Partial = true, want false")
			}
			if !final.TurnComplete {
				t.Errorf("final.TurnComplete = false, want true")
			}
			if got := contentText(final.Content); got != tc.wantText {
				t.Errorf("text = %q, want %q", got, tc.wantText)
			}
			if final.ModelVersion != tc.modelName {
				t.Errorf("ModelVersion = %q, want %q", final.ModelVersion, tc.modelName)
			}
			if final.UsageMetadata == nil {
				t.Fatalf("UsageMetadata = nil, want populated usage")
			}
			if final.UsageMetadata.PromptTokenCount != tc.wantIn || final.UsageMetadata.CandidatesTokenCount != tc.wantOut {
				t.Errorf("usage = (%d, %d), want (%d, %d)",
					final.UsageMetadata.PromptTokenCount, final.UsageMetadata.CandidatesTokenCount, tc.wantIn, tc.wantOut)
			}
		})
	}
}

func TestAlwaysStreamSurvivesBeyondRequestTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Errorf("expected http.Flusher")
			return
		}
		chunks := []string{
			`data: {"id":"c1","model":"agent","choices":[{"index":0,"delta":{"reasoning_content":"thinking..."}}]}` + "\n\n",
			`data: {"id":"c1","model":"agent","choices":[{"index":0,"delta":{"content":"slow "}}]}` + "\n\n",
			`data: {"id":"c1","model":"agent","choices":[{"index":0,"delta":{"content":"answer"}}]}` + "\n\n",
			`data: {"id":"c1","model":"agent","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n",
			`data: {"id":"c1","model":"agent","choices":[],"usage":{"prompt_tokens":90000,"completion_tokens":42}}` + "\n\n",
			"data: [DONE]\n\n",
		}
		for _, chunk := range chunks {
			_, _ = w.Write([]byte(chunk))
			flusher.Flush()
			timer := time.NewTimer(35 * time.Millisecond)
			select {
			case <-r.Context().Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}))
	defer srv.Close()

	adapter := newOpenAIAdapter(nil, "agent", srv.URL, "", 80*time.Millisecond, time.Second).withStreaming(true)
	resps, err := collect(adapter.GenerateContent(t.Context(), sampleRequest("slow turn"), false))
	if err != nil {
		t.Fatalf("GenerateContent failed despite active streaming chunks: %v", err)
	}
	if len(resps) != 1 {
		t.Fatalf("responses = %d, want 1 final response", len(resps))
	}
	if resps[0].Partial {
		t.Errorf("final.Partial = true, want false")
	}
	if got := contentText(resps[0].Content); got != "slow answer" {
		t.Errorf("text = %q, want %q", got, "slow answer")
	}
	if resps[0].UsageMetadata == nil || resps[0].UsageMetadata.PromptTokenCount != 90000 || resps[0].UsageMetadata.CandidatesTokenCount != 42 {
		t.Errorf("usage = %+v, want (90000, 42)", resps[0].UsageMetadata)
	}
}

func TestAlwaysStreamStillEnforcesIdleTimeout(t *testing.T) {
	unblock := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, ok := w.(http.Flusher)
		if !ok {
			return
		}
		_, _ = w.Write([]byte(`data: {"id":"c1","choices":[{"index":0,"delta":{"content":"partial"}}]}` + "\n\n"))
		flusher.Flush()
		select {
		case <-r.Context().Done():
		case <-unblock:
		}
	}))
	defer srv.Close()
	defer close(unblock)

	adapter := newOpenAIAdapter(nil, "agent", srv.URL, "", 5*time.Second, 80*time.Millisecond).withStreaming(true)
	resps, err := collect(adapter.GenerateContent(t.Context(), sampleRequest("stalled turn"), false))
	if !errors.Is(err, ErrStreamIdle) {
		t.Fatalf("err = %v, want ErrStreamIdle", err)
	}
	if len(resps) != 0 {
		t.Errorf("responses = %d, want 0 when stream idles with emitPartials=false", len(resps))
	}
}

func TestAlwaysStreamBoundsStalledResponseHeaders(t *testing.T) {
	unblock := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-unblock:
		}
	}))
	defer srv.Close()
	defer close(unblock)

	adapter := newOpenAIAdapter(nil, "agent", srv.URL, "", 80*time.Millisecond, 80*time.Millisecond).withStreaming(true)
	adapter.core.retry = RetryConfig{MaxRetries: 0}
	start := time.Now()
	resps, err := collect(adapter.GenerateContent(context.Background(), sampleRequest("stalled headers"), false))
	if err == nil {
		t.Fatalf("expected timeout error on stalled response headers, got %+v", resps)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("stalled header wait took %v, expected prompt timeout", elapsed)
	}
}

func TestAlwaysStreamOpenAIDoneWithoutFinishReason(t *testing.T) {
	sse := []byte(
		`data: {"id":"c1","model":"agent","choices":[{"index":0,"delta":{"content":"proxy "}}]}` + "\n\n" +
			`data: {"id":"c1","model":"agent","choices":[{"index":0,"delta":{"content":"reply"}}]}` + "\n\n" +
			`data: {"id":"c1","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":4}}` + "\n\n" +
			"data: [DONE]\n\n",
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(sse)
	}))
	defer srv.Close()

	adapter := newOpenAIAdapter(nil, "agent", srv.URL, "", time.Second, time.Second).withStreaming(true)
	resps, err := collect(adapter.GenerateContent(t.Context(), sampleRequest("proxy done"), false))
	if err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}
	if len(resps) != 1 {
		t.Fatalf("responses = %d, want 1", len(resps))
	}
	if got := contentText(resps[0].Content); got != "proxy reply" {
		t.Errorf("text = %q, want %q", got, "proxy reply")
	}
	if resps[0].ModelVersion != "agent" {
		t.Errorf("ModelVersion = %q, want %q", resps[0].ModelVersion, "agent")
	}
	if resps[0].UsageMetadata == nil || resps[0].UsageMetadata.PromptTokenCount != 10 || resps[0].UsageMetadata.CandidatesTokenCount != 4 {
		t.Errorf("usage = %+v, want (10, 4)", resps[0].UsageMetadata)
	}
}

func TestAlwaysStreamFallbackOnMidStreamFailureWhenPartialsSuppressed(t *testing.T) {
	backupSSE := fixtureBytes(t, "anthropic_stream.txt")
	var c1Hits, c2Hits atomic.Int32

	s1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		c1Hits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`data: {"id":"c1","choices":[{"index":0,"delta":{"content":"truncated"}}]}` + "\n\n"))
	}))
	defer s1.Close()

	s2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		c2Hits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(backupSSE)
	}))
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
	router, err := BuildRouterWithRoutes(nil, Config{Definitions: defs}, map[string]ModelRoute{
		"primary": {Candidates: []string{"cand-1", "cand-2"}, MaxProviderAttempts: 6},
	}, nil)
	if err != nil {
		t.Fatalf("BuildRouterWithRoutes: %v", err)
	}
	adapter, err := router.For("agent")
	if err != nil {
		t.Fatalf("router.For: %v", err)
	}

	resps, err := collect(adapter.GenerateContent(t.Context(), sampleRequest("failover"), false))
	if err != nil {
		t.Fatalf("expected clean failover when partials are suppressed, got: %v", err)
	}
	if c1Hits.Load() == 0 || c2Hits.Load() == 0 {
		t.Fatalf("hits = (c1=%d, c2=%d), want both > 0", c1Hits.Load(), c2Hits.Load())
	}
	if len(resps) != 1 || resps[0].Partial {
		t.Fatalf("responses = %+v, want 1 non-partial response from backup", resps)
	}
	if got := contentText(resps[0].Content); got != "Hello Claude" {
		t.Errorf("text = %q, want %q", got, "Hello Claude")
	}
}

func TestAlwaysStreamToolCallWithoutPartials(t *testing.T) {
	sse := []byte(
		`data: {"id":"c1","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":"}}]}}]}` + "\n\n" +
			`data: {"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"README.md\"}"}}]}}]}` + "\n\n" +
			`data: {"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":120,"completion_tokens":18}}` + "\n\n" +
			"data: [DONE]\n\n",
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(sse)
	}))
	defer srv.Close()

	adapter := newOpenAIAdapter(nil, "agent", srv.URL, "", time.Second, time.Second).withStreaming(true)
	resps, err := collect(adapter.GenerateContent(t.Context(), sampleRequest("call tool"), false))
	if err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}
	if len(resps) != 1 {
		t.Fatalf("responses = %d, want 1", len(resps))
	}
	if resps[0].Partial {
		t.Errorf("final.Partial = true, want false")
	}
	if resps[0].Content == nil || len(resps[0].Content.Parts) != 1 || resps[0].Content.Parts[0].FunctionCall == nil {
		t.Fatalf("expected 1 FunctionCall part, got %+v", resps[0].Content)
	}
	fc := resps[0].Content.Parts[0].FunctionCall
	if fc.ID != "call_1" || fc.Name != "read_file" || fc.Args["path"] != "README.md" {
		t.Errorf("FunctionCall = %+v, want call_1/read_file/README.md", fc)
	}
}

func TestAlwaysStreamCallerRequestsPartialsStillEmitsPartials(t *testing.T) {
	sse := fixtureBytes(t, "openai_stream.txt")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(sse)
	}))
	defer srv.Close()

	adapter := newOpenAIAdapter(nil, "agent", srv.URL, "", time.Second, time.Second).withStreaming(true)
	resps, err := collect(adapter.GenerateContent(t.Context(), sampleRequest("stream partials"), true))
	if err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}
	if len(resps) < 2 {
		t.Fatalf("responses = %d, want partial chunks plus final response", len(resps))
	}
	var partials int
	for _, r := range resps[:len(resps)-1] {
		if r.Partial {
			partials++
		}
	}
	if partials == 0 {
		t.Errorf("expected at least one Partial=true response before final")
	}
	last := resps[len(resps)-1]
	if last.Partial || !last.TurnComplete {
		t.Errorf("last response Partial=%v TurnComplete=%v, want false/true", last.Partial, last.TurnComplete)
	}
	if got := contentText(last.Content); got != "Hello world" {
		t.Errorf("final text = %q, want %q", got, "Hello world")
	}
}

func TestNonStreamingCapableModelUsesJSON(t *testing.T) {
	cases := []struct {
		name      string
		protocol  string
		modelName string
		jsonBody  []byte
		checkReq  func(t *testing.T, r *http.Request, body []byte)
	}{
		{
			name:      "openai_chat_compat",
			protocol:  ProtocolOpenAIChatCompat,
			modelName: "gpt-4o",
			jsonBody:  fixtureBytes(t, "openai_completion.json"),
			checkReq: func(t *testing.T, _ *http.Request, body []byte) {
				var payload struct {
					Stream bool `json:"stream"`
				}
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Errorf("unmarshal body: %v", err)
					return
				}
				if payload.Stream {
					t.Errorf("wire request set stream=true for non-streaming model")
				}
			},
		},
		{
			name:      "anthropic_messages",
			protocol:  ProtocolAnthropicMessages,
			modelName: "claude-sonnet-4-20250514",
			jsonBody:  fixtureBytes(t, "anthropic_message.json"),
			checkReq: func(t *testing.T, _ *http.Request, body []byte) {
				var payload struct {
					Stream bool `json:"stream"`
				}
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Errorf("unmarshal body: %v", err)
					return
				}
				if payload.Stream {
					t.Errorf("wire request set stream=true for non-streaming model")
				}
			},
		},
		{
			name:      "openai_responses",
			protocol:  ProtocolOpenAIResponses,
			modelName: "gpt-5",
			jsonBody:  fixtureBytes(t, "openai_responses.json"),
			checkReq: func(t *testing.T, _ *http.Request, body []byte) {
				var payload struct {
					Stream bool `json:"stream"`
				}
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Errorf("unmarshal body: %v", err)
					return
				}
				if payload.Stream {
					t.Errorf("wire request set stream=true for non-streaming model")
				}
			},
		},
		{
			name:      "gemini_native",
			protocol:  ProtocolGeminiNative,
			modelName: "gemini-2.5-pro",
			jsonBody:  fixtureBytes(t, "gemini_response.json"),
			checkReq: func(t *testing.T, r *http.Request, _ []byte) {
				if !strings.Contains(r.URL.Path, ":generateContent") || strings.Contains(r.URL.Path, ":streamGenerateContent") {
					t.Errorf("wire URL = %s, want :generateContent", r.URL.String())
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read body: %v", err)
					http.Error(w, "read failed", http.StatusInternalServerError)
					return
				}
				tc.checkReq(t, r, body)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(tc.jsonBody)
			}))
			defer srv.Close()

			caps := defaultCaps()
			caps.Streaming = false
			defs := map[string]Definition{
				"nonstream": {
					Protocol:     tc.protocol,
					Model:        tc.modelName,
					BaseURL:      srv.URL,
					Capabilities: caps,
				},
			}
			router, err := BuildRouterWithRoutes(nil, Config{Definitions: defs}, map[string]ModelRoute{
				"primary": {Candidates: []string{"nonstream"}},
			}, nil)
			if err != nil {
				t.Fatalf("BuildRouterWithRoutes: %v", err)
			}
			adapter, err := router.For("agent")
			if err != nil {
				t.Fatalf("router.For: %v", err)
			}

			resps, err := collect(adapter.GenerateContent(t.Context(), &llm.LLMRequest{
				Model:    tc.modelName,
				Contents: sampleRequest("json only").Contents,
			}, false))
			if err != nil {
				t.Fatalf("GenerateContent: %v", err)
			}
			if len(resps) != 1 || resps[0].Partial {
				t.Fatalf("responses = %+v, want 1 non-partial response", resps)
			}
		})
	}
}
