package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/anggasct/aura/internal/platform/llm"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

var _ llm.LLM = (*OpenAIAdapter)(nil)

func fixtureBytes(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "model", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

func writeFixture(t *testing.T, w http.ResponseWriter, b []byte) {
	t.Helper()
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json")
	}
	if _, err := w.Write(b); err != nil {
		t.Fatalf("write response: %v", err)
	}
}

func collect(seq iter.Seq2[*llm.LLMResponse, error]) ([]*llm.LLMResponse, error) {
	var resps []*llm.LLMResponse
	for r, err := range seq {
		if err != nil {
			return resps, err
		}
		resps = append(resps, r)
	}
	return resps, nil
}

func sampleRequest(text string) *llm.LLMRequest {
	return &llm.LLMRequest{
		Model: "gpt-4o",
		Contents: []*llm.Content{{
			Role:  "user",
			Parts: []*llm.Part{{Text: text}},
		}},
	}
}

func mustOpenAIAdapter(t *testing.T, name, baseURL, apiKey string, timeout time.Duration) *OpenAIAdapter {
	t.Helper()
	a, err := NewOpenAIAdapter(name, baseURL, apiKey, timeout)
	if err != nil {
		t.Fatalf("NewOpenAIAdapter: %v", err)
	}
	return a
}

func TestOpenAI_NonStreaming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeFixture(t, w, fixtureBytes(t, "openai_completion.json"))
	}))
	defer srv.Close()

	a := mustOpenAIAdapter(t, "gpt-4o", srv.URL, "sk-test", 0)
	resps, err := collect(a.GenerateContent(context.Background(), sampleRequest("hi"), false))
	if err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}
	if len(resps) != 1 {
		t.Fatalf("got %d responses, want 1", len(resps))
	}
	r := resps[0]
	if got := r.Content.Parts[0].Text; got != "Hello from the model." {
		t.Errorf("text = %q", got)
	}
	if r.UsageMetadata.PromptTokenCount != 12 || r.UsageMetadata.CandidatesTokenCount != 5 {
		t.Errorf("usage = %+v", r.UsageMetadata)
	}
	if !r.TurnComplete {
		t.Error("TurnComplete = false, want true")
	}
}

func TestOpenAI_ToolCallResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeFixture(t, w, fixtureBytes(t, "tool_call_openai.json"))
	}))
	defer srv.Close()

	a := mustOpenAIAdapter(t, "gpt-4o", srv.URL, "sk-test", 0)
	resps, err := collect(a.GenerateContent(context.Background(), sampleRequest("search"), false))
	if err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}
	fc := resps[0].Content.Parts[0].FunctionCall
	if fc == nil {
		t.Fatal("expected a FunctionCall part")
	}
	if fc.Name != "search" || fc.ID != "call_abc" {
		t.Errorf("function call = %+v", fc)
	}
	if fc.Args["query"] != "go iter.Seq2" {
		t.Errorf("args = %+v", fc.Args)
	}
}

func TestOpenAI_Streaming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeFixture(t, w, fixtureBytes(t, "openai_stream.txt"))
	}))
	defer srv.Close()

	a := mustOpenAIAdapter(t, "gpt-4o", srv.URL, "sk-test", 0)
	resps, err := collect(a.GenerateContent(context.Background(), sampleRequest("hi"), true))
	if err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}
	var textBuf strings.Builder
	var final *llm.LLMResponse
	for _, r := range resps {
		for _, p := range r.Content.Parts {
			if p.Text != "" && r.Partial {
				textBuf.WriteString(p.Text)
			}
		}
		if r.TurnComplete {
			final = r
		}
	}
	text := textBuf.String()
	if text != "Hello world" {
		t.Errorf("streamed text = %q, want %q", text, "Hello world")
	}
	if final != nil {
		var finalBuf strings.Builder
		for _, p := range final.Content.Parts {
			if p.Text != "" {
				finalBuf.WriteString(p.Text)
			}
		}
		finalText := finalBuf.String()
		if finalText != "Hello world" {
			t.Errorf("final content = %q, want accumulated %q", finalText, "Hello world")
		}
	}
	if final == nil || final.UsageMetadata.TotalTokenCount != 5 {
		t.Errorf("final usage missing/wrong: %+v", final)
	}
}

func TestOpenAI_AuthError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	a := mustOpenAIAdapter(t, "gpt-4o", srv.URL, "bad-key", 0)
	_, err := collect(a.GenerateContent(context.Background(), sampleRequest("hi"), false))
	if !errors.Is(err, ErrAuthFailed) {
		t.Errorf("err = %v, want ErrAuthFailed", err)
	}
}

func TestOpenAI_RateLimited(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	a := mustOpenAIAdapter(t, "gpt-4o", srv.URL, "sk-test", 0)
	a.core.retry.MaxRetries = 0
	_, err := collect(a.GenerateContent(context.Background(), sampleRequest("hi"), false))
	if !errors.Is(err, ErrRateLimited) {
		t.Errorf("err = %v, want ErrRateLimited", err)
	}
}

func TestOpenAI_BaseURLAndAuth(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		writeFixture(t, w, fixtureBytes(t, "openai_completion.json"))
	}))
	defer srv.Close()

	a := mustOpenAIAdapter(t, "gpt-4o", srv.URL, "sk-test", 0)
	if _, err := collect(a.GenerateContent(context.Background(), sampleRequest("hi"), false)); err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}
	if gotPath != "/v1/chat/completions" {
		t.Errorf("path = %q", gotPath)
	}
	if gotAuth != "Bearer sk-test" {
		t.Errorf("auth = %q", gotAuth)
	}
}

func TestOpenAI_EmptyKeyOmitsAuth(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		writeFixture(t, w, fixtureBytes(t, "openai_completion.json"))
	}))
	defer srv.Close()

	a := mustOpenAIAdapter(t, "llama3", srv.URL, "", 0)
	if _, err := collect(a.GenerateContent(context.Background(), sampleRequest("hi"), false)); err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}
	if gotAuth != "" {
		t.Errorf("empty key should omit Authorization, got %q", gotAuth)
	}
}

func TestOpenAI_StreamingCancellation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, ok := w.(http.Flusher)
		if !ok {
			return
		}
		close(started)
		flusher.Flush()
		<-release
	}))
	defer srv.Close()
	defer close(release)

	a := mustOpenAIAdapter(t, "gpt-4o", srv.URL, "sk-test", 0)
	ctx, cancel := context.WithCancel(context.Background())
	seq := a.GenerateContent(ctx, sampleRequest("hi"), true)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range seq {
		}
	}()
	<-started
	cancel()

	start := time.Now()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stream did not abort after context cancellation")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("stream abort took %v, want < 1s", elapsed)
	}
}

func TestOpenAI_StreamingIdleTimeout(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()

	a := mustOpenAIAdapter(t, "gpt-4o", srv.URL, "sk-test", 0)
	a.core.idleTimeout = 25 * time.Millisecond
	seq := a.GenerateContent(context.Background(), sampleRequest("hi"), true)
	errCh := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, err := range seq {
			if err != nil {
				errCh <- err
			}
		}
	}()
	<-started

	select {
	case err := <-errCh:
		if !errors.Is(err, ErrStreamIdle) {
			t.Fatalf("err = %v, want ErrStreamIdle", err)
		}
	case <-time.After(time.Second):
		t.Fatal("stream did not abort after idle timeout")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stream iterator did not close")
	}
}

func TestOpenAI_StreamingInvalidToolCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"search\",\"arguments\":\"not-json\"}}]},\"finish_reason\":null}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	a := mustOpenAIAdapter(t, "gpt-4o", srv.URL, "sk-test", 0)
	_, err := collect(a.GenerateContent(context.Background(), sampleRequest("search"), true))
	if !errors.Is(err, ErrInvalidToolCall) {
		t.Fatalf("err = %v, want ErrInvalidToolCall", err)
	}
}

func TestOpenAI_ToolCallArgumentsMustBeObject(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"gpt-4o","choices":[{"message":{"tool_calls":[{"id":"call_1","type":"function","function":{"name":"search","arguments":"[]"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer srv.Close()

	a := mustOpenAIAdapter(t, "gpt-4o", srv.URL, "sk-test", 0)
	_, err := collect(a.GenerateContent(context.Background(), sampleRequest("search"), false))
	if !errors.Is(err, ErrInvalidToolCall) {
		t.Fatalf("err = %v, want ErrInvalidToolCall", err)
	}
}

func TestOpenAI_RequestSerializesToolCall(t *testing.T) {
	var captured openaiRequestBody
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &captured)
		writeFixture(t, w, fixtureBytes(t, "openai_completion.json"))
	}))
	defer srv.Close()

	req := &llm.LLMRequest{
		Model: "gpt-4o",
		Contents: []*llm.Content{
			{Role: "user", Parts: []*llm.Part{{Text: "find go docs"}}},
			{Role: "model", Parts: []*llm.Part{{
				FunctionCall: &llm.FunctionCall{ID: "call_1", Name: "search", Args: map[string]any{"q": "go"}},
			}}},
			{Role: "user", Parts: []*llm.Part{{
				FunctionResponse: &llm.FunctionResponse{ID: "call_1", Name: "search", Response: map[string]any{"hits": 3}},
			}}},
		},
	}
	a := mustOpenAIAdapter(t, "gpt-4o", srv.URL, "sk-test", 0)
	if _, err := collect(a.GenerateContent(context.Background(), req, false)); err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}

	var assistantMsg, toolMsg *openaiRequestMessage
	for i := range captured.Messages {
		m := &captured.Messages[i]
		if m.Role == "assistant" && len(m.ToolCalls) > 0 {
			assistantMsg = m
		}
		if m.Role == "tool" {
			toolMsg = m
		}
	}
	if assistantMsg == nil || assistantMsg.ToolCalls[0].ID != "call_1" || assistantMsg.ToolCalls[0].Function.Name != "search" {
		t.Errorf("assistant tool_calls not serialized: %+v", assistantMsg)
	}
	if toolMsg == nil || toolMsg.ToolCallID != "call_1" {
		t.Errorf("tool result message not serialized: %+v", toolMsg)
	}
}

func TestOpenAI_EmptyResponseTyped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeFixture(t, w, []byte(`{"choices":[]}`))
	}))
	defer srv.Close()

	a := mustOpenAIAdapter(t, "gpt-4o", srv.URL, "sk-test", 0)
	_, err := collect(a.GenerateContent(context.Background(), sampleRequest("hi"), false))
	if !fault.HasCode(err, ErrorCodeProtocolInvalid) {
		t.Fatalf("error = %v, want code %s", err, ErrorCodeProtocolInvalid)
	}
}

func TestGemini_EmptyResponseTyped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeFixture(t, w, []byte(`{"candidates":[]}`))
	}))
	defer srv.Close()

	adapter, err := NewGeminiAdapter("gemini-2.5-pro", srv.URL, "key", 0)
	if err != nil {
		t.Fatalf("NewGeminiAdapter: %v", err)
	}
	_, err = collect(adapter.GenerateContent(context.Background(), sampleRequest("hi"), false))
	if !fault.HasCode(err, ErrorCodeProtocolInvalid) {
		t.Fatalf("error = %v, want code %s", err, ErrorCodeProtocolInvalid)
	}
}

func TestResponses_EmptyOutputTyped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeFixture(t, w, []byte(`{"output":[]}`))
	}))
	defer srv.Close()

	adapter, err := NewOpenAIResponsesAdapter("gpt-5", srv.URL, "key", 0)
	if err != nil {
		t.Fatalf("NewOpenAIResponsesAdapter: %v", err)
	}
	_, err = collect(adapter.GenerateContent(context.Background(), sampleRequest("hi"), false))
	if !fault.HasCode(err, ErrorCodeProtocolInvalid) {
		t.Fatalf("error = %v, want code %s", err, ErrorCodeProtocolInvalid)
	}
}

func TestRequestBuild_MarshalErrorsPropagated(t *testing.T) {
	bad := map[string]any{"unserializable": make(chan int)}
	req := &llm.LLMRequest{
		Model: "gpt-4o",
		Contents: []*llm.Content{{
			Role:  "user",
			Parts: []*llm.Part{{FunctionResponse: &llm.FunctionResponse{ID: "t1", Name: "tool", Response: bad}}},
		}},
	}
	for _, build := range []struct {
		name string
		fn   func() ([]byte, error)
	}{
		{name: "openai", fn: func() ([]byte, error) { return buildOpenAIRequest(req, false) }},
		{name: "anthropic", fn: func() ([]byte, error) { return buildAnthropicRequest(t.Context(), req, false, false) }},
		{name: "responses", fn: func() ([]byte, error) { return buildOpenAIResponsesRequest(t.Context(), req, false, false) }},
	} {
		t.Run(build.name, func(t *testing.T) {
			if _, err := build.fn(); err == nil {
				t.Fatal("expected marshal error, got nil")
			}
		})
	}
	if _, err := toCanonicalToolCall(&llm.FunctionCall{ID: "c1", Name: "f", Args: bad}); err == nil {
		t.Fatal("expected marshal error from toCanonicalToolCall, got nil")
	}
}

func TestOpenAIChatPromptCacheKeyAndDisjointUsageAndReasoning(t *testing.T) {
	req := &llm.LLMRequest{
		Model: "gpt-4o",
		Config: &llm.GenerateContentConfig{
			PromptCacheKey: "aura-v1-abc123",
		},
		Contents: []*llm.Content{
			{Role: "user", Parts: []*llm.Part{{Text: "hi"}}},
			{Role: "model", Parts: []*llm.Part{
				{Text: "hidden reasoning", Thought: true},
				{Text: "visible reply"},
			}},
		},
	}

	rawDefault, err := buildOpenAIRequest(req, false)
	if err != nil {
		t.Fatalf("buildOpenAIRequest: %v", err)
	}
	var bodyDefault map[string]any
	if err := json.Unmarshal(rawDefault, &bodyDefault); err != nil {
		t.Fatalf("unmarshal default: %v", err)
	}
	if _, hasKey := bodyDefault["prompt_cache_key"]; hasKey {
		t.Fatalf("generic openai compat request must not emit prompt_cache_key by default: %s", rawDefault)
	}
	if strings.Contains(string(rawDefault), "hidden reasoning") {
		t.Fatalf("thought text must never leak into openai chat request: %s", rawDefault)
	}

	rawCached, err := buildOpenAIRequestWithCaps(req, false, "auto", true, true, true)
	if err != nil {
		t.Fatalf("buildOpenAIRequestWithCaps: %v", err)
	}
	var bodyCached map[string]any
	if err := json.Unmarshal(rawCached, &bodyCached); err != nil {
		t.Fatalf("unmarshal cached: %v", err)
	}
	if bodyCached["prompt_cache_key"] != "aura-v1-abc123" {
		t.Fatalf("prompt_cache_key = %v, want aura-v1-abc123", bodyCached["prompt_cache_key"])
	}

	if !PromptCachingEnabled(ProtocolOpenAIChatCompat, "openai", "https://custom.local/v1", nil) {
		t.Fatal("expected PromptCachingEnabled=true for openai provider")
	}
	if !PromptCachingEnabled(ProtocolOpenAIChatCompat, "", "https://api.openai.com/v1", nil) {
		t.Fatal("expected PromptCachingEnabled=true for api.openai.com host")
	}
	if PromptCachingEnabled(ProtocolOpenAIChatCompat, "openrouter", "https://openrouter.ai/api/v1", nil) {
		t.Fatal("expected PromptCachingEnabled=false for openrouter by default")
	}

	nonStream := `{
		"model":"gpt-4o",
		"choices":[{"message":{"role":"assistant","reasoning_content":"step by step","content":"done"},"finish_reason":"stop"}],
		"usage":{
			"prompt_tokens":500,
			"completion_tokens":120,
			"total_tokens":620,
			"prompt_tokens_details":{"cached_tokens":350},
			"completion_tokens_details":{"reasoning_tokens":70}
		}
	}`
	resp, err := parseOpenAIResponse([]byte(nonStream))
	if err != nil {
		t.Fatalf("parseOpenAIResponse: %v", err)
	}
	if len(resp.Content.Parts) != 2 || !resp.Content.Parts[0].Thought || resp.Content.Parts[0].Text != "step by step" || resp.Content.Parts[1].Text != "done" {
		t.Fatalf("parts = %+v", resp.Content.Parts)
	}
	if resp.UsageMetadata == nil ||
		resp.UsageMetadata.PromptTokenCount != 150 ||
		resp.UsageMetadata.CachedContentTokenCount != 350 ||
		resp.UsageMetadata.CandidatesTokenCount != 50 ||
		resp.UsageMetadata.ThoughtsTokenCount != 70 ||
		resp.UsageMetadata.TotalTokenCount != 620 {
		t.Fatalf("usage = %+v", resp.UsageMetadata)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"model\":\"gpt-4o\",\"choices\":[{\"delta\":{\"reasoning_content\":\"step by step\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"model\":\"gpt-4o\",\"choices\":[{\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"model\":\"gpt-4o\",\"choices\":[],\"usage\":{\"prompt_tokens\":500,\"completion_tokens\":120,\"total_tokens\":620,\"prompt_tokens_details\":{\"cached_tokens\":350},\"completion_tokens_details\":{\"reasoning_tokens\":70}}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	adapter := mustOpenAIAdapter(t, "gpt-4o", srv.URL, "k", 0)
	streamed, err := collect(adapter.GenerateContent(t.Context(), sampleRequest("go"), true))
	if err != nil {
		t.Fatalf("streaming GenerateContent: %v", err)
	}
	final := streamed[len(streamed)-1]
	for _, r := range streamed[:len(streamed)-1] {
		if r.Partial && r.Content != nil {
			for _, p := range r.Content.Parts {
				if strings.Contains(p.Text, "step by step") {
					t.Fatalf("partial chunk leaked reasoning_content: %+v", p)
				}
			}
		}
	}
	if len(final.Content.Parts) != 2 || !final.Content.Parts[0].Thought || final.Content.Parts[0].Text != "step by step" || final.Content.Parts[1].Text != "done" {
		t.Fatalf("streamed parts = %+v, want thought + visible text", final.Content.Parts)
	}
	if final.UsageMetadata == nil ||
		final.UsageMetadata.PromptTokenCount != 150 ||
		final.UsageMetadata.CachedContentTokenCount != 350 ||
		final.UsageMetadata.CandidatesTokenCount != 50 ||
		final.UsageMetadata.ThoughtsTokenCount != 70 ||
		final.UsageMetadata.TotalTokenCount != 620 {
		t.Fatalf("streamed usage = %+v", final.UsageMetadata)
	}
}

func TestOpenAIResponsesPromptCacheKeyReasoningAndDisjointUsage(t *testing.T) {
	req := &llm.LLMRequest{
		Model: "gpt-5",
		Config: &llm.GenerateContentConfig{
			PromptCacheKey: "aura-v1-resp-key",
			ThinkingConfig: &llm.ThinkingConfig{ThinkingLevel: "high"},
		},
		Contents: []*llm.Content{
			{Role: "user", Parts: []*llm.Part{{Text: "analyze"}}},
		},
	}

	rawOff, err := buildOpenAIResponsesRequest(t.Context(), req, false, false, true, true, false)
	if err != nil {
		t.Fatalf("buildOpenAIResponsesRequest off: %v", err)
	}
	var mapOff map[string]any
	if err := json.Unmarshal(rawOff, &mapOff); err != nil {
		t.Fatalf("unmarshal off: %v", err)
	}
	if _, hasKey := mapOff["prompt_cache_key"]; hasKey {
		t.Fatalf("expected no prompt_cache_key when disabled: %s", rawOff)
	}
	inc, _ := mapOff["include"].([]any)
	if len(inc) != 1 || inc[0] != "reasoning.encrypted_content" {
		t.Fatalf("include = %v, want [reasoning.encrypted_content]", mapOff["include"])
	}

	rawOn, err := buildOpenAIResponsesRequest(t.Context(), req, false, false, true, true, true)
	if err != nil {
		t.Fatalf("buildOpenAIResponsesRequest on: %v", err)
	}
	var mapOn map[string]any
	if err := json.Unmarshal(rawOn, &mapOn); err != nil {
		t.Fatalf("unmarshal on: %v", err)
	}
	if mapOn["prompt_cache_key"] != "aura-v1-resp-key" {
		t.Fatalf("prompt_cache_key = %v, want aura-v1-resp-key", mapOn["prompt_cache_key"])
	}

	respJSON := `{
		"model":"gpt-5",
		"status":"completed",
		"output":[
			{"id":"rs_1","type":"reasoning","encrypted_content":"enc-blob-123","summary":[{"type":"summary_text","text":"checked options"}]},
			{"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{\"k\":\"v\"}"}
		],
		"usage":{
			"input_tokens":800,
			"output_tokens":200,
			"total_tokens":1000,
			"input_tokens_details":{"cached_tokens":600},
			"output_tokens_details":{"reasoning_tokens":140}
		}
	}`
	parsed, err := parseOpenAIResponsesResponse(t.Context(), []byte(respJSON), false)
	if err != nil {
		t.Fatalf("parseOpenAIResponsesResponse: %v", err)
	}
	if len(parsed.Content.Parts) != 2 {
		t.Fatalf("parts = %d, want 2", len(parsed.Content.Parts))
	}
	if !parsed.Content.Parts[0].Thought || string(parsed.Content.Parts[0].ThoughtSignature) != "enc-blob-123" || parsed.Content.Parts[0].Text != "checked options" {
		t.Fatalf("reasoning part = %+v", parsed.Content.Parts[0])
	}
	if parsed.UsageMetadata == nil ||
		parsed.UsageMetadata.PromptTokenCount != 200 ||
		parsed.UsageMetadata.CachedContentTokenCount != 600 ||
		parsed.UsageMetadata.CandidatesTokenCount != 60 ||
		parsed.UsageMetadata.ThoughtsTokenCount != 140 ||
		parsed.UsageMetadata.TotalTokenCount != 1000 {
		t.Fatalf("usage = %+v", parsed.UsageMetadata)
	}

	nextParts := append([]*llm.Part{}, parsed.Content.Parts...)
	nextParts = append(nextParts, &llm.Part{
		Text:             "foreign anthropic thought",
		Thought:          true,
		ThoughtSignature: []byte("sig-foreign"),
		PartMetadata: map[string]any{
			"provider_protocol":   ProtocolAnthropicMessages,
			"provider_block_type": "thinking",
		},
	})
	inputs, err := contentToOpenAIResponsesInput(&llm.Content{Role: "model", Parts: nextParts}, nil, nil)
	if err != nil {
		t.Fatalf("contentToOpenAIResponsesInput: %v", err)
	}
	if len(inputs) != 2 {
		t.Fatalf("inputs = %+v, want 2 (reasoning + function_call)", inputs)
	}
	if inputs[0].Type != "reasoning" || inputs[0].ID != "rs_1" || inputs[0].EncryptedContent != "enc-blob-123" {
		t.Fatalf("inputs[0] = %+v", inputs[0])
	}
	if inputs[1].Type != "function_call" || inputs[1].CallID != "call_1" {
		t.Fatalf("inputs[1] = %+v", inputs[1])
	}

	emptySummaryInputs, err := contentToOpenAIResponsesInput(&llm.Content{
		Role: "model",
		Parts: []*llm.Part{
			{
				Thought:          true,
				ThoughtSignature: []byte("enc-1"),
				PartMetadata: map[string]any{
					"provider_protocol":     ProtocolOpenAIResponses,
					"provider_block_type":   "openai_reasoning",
					"provider_reasoning_id": "rs_empty_1",
				},
			},
			{FunctionCall: &llm.FunctionCall{ID: "call_a", Name: "fn_a", Args: map[string]any{}}},
			{
				Thought:          true,
				ThoughtSignature: []byte("enc-2"),
				PartMetadata: map[string]any{
					"provider_protocol":     ProtocolOpenAIResponses,
					"provider_block_type":   "openai_reasoning",
					"provider_reasoning_id": "rs_empty_2",
				},
			},
			{FunctionCall: &llm.FunctionCall{ID: "call_b", Name: "fn_b", Args: map[string]any{}}},
		},
	}, nil, nil)
	if err != nil {
		t.Fatalf("contentToOpenAIResponsesInput interleaved: %v", err)
	}
	if len(emptySummaryInputs) != 4 ||
		emptySummaryInputs[0].Type != "reasoning" ||
		emptySummaryInputs[1].Type != "function_call" ||
		emptySummaryInputs[2].Type != "reasoning" ||
		emptySummaryInputs[3].Type != "function_call" {
		t.Fatalf("interleaved order not preserved: %+v", emptySummaryInputs)
	}
	encodedEmptySummary, err := json.Marshal(emptySummaryInputs[0])
	if err != nil {
		t.Fatalf("marshal empty summary reasoning: %v", err)
	}
	if !strings.Contains(string(encodedEmptySummary), `"summary":[]`) {
		t.Fatalf("expected required empty summary array in reasoning wire JSON, got: %s", encodedEmptySummary)
	}

	var compactResp bytes.Buffer
	if err := json.Compact(&compactResp, []byte(respJSON)); err != nil {
		t.Fatalf("compact respJSON: %v", err)
	}
	streamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":"+compactResp.String()+"}\n\n")
	}))
	defer streamSrv.Close()

	respAdapter, err := NewOpenAIResponsesAdapter("gpt-5", streamSrv.URL, "k", 0)
	if err != nil {
		t.Fatalf("NewOpenAIResponsesAdapter: %v", err)
	}
	streamedResp, err := collect(respAdapter.GenerateContent(t.Context(), sampleRequest("analyze"), true))
	if err != nil {
		t.Fatalf("responses streaming GenerateContent: %v", err)
	}
	finalStreamed := streamedResp[len(streamedResp)-1]
	if len(finalStreamed.Content.Parts) != 2 || !finalStreamed.Content.Parts[0].Thought || string(finalStreamed.Content.Parts[0].ThoughtSignature) != "enc-blob-123" {
		t.Fatalf("streamed responses parts = %+v", finalStreamed.Content.Parts)
	}
	if finalStreamed.UsageMetadata == nil ||
		finalStreamed.UsageMetadata.PromptTokenCount != 200 ||
		finalStreamed.UsageMetadata.CachedContentTokenCount != 600 ||
		finalStreamed.UsageMetadata.CandidatesTokenCount != 60 ||
		finalStreamed.UsageMetadata.ThoughtsTokenCount != 140 ||
		finalStreamed.UsageMetadata.TotalTokenCount != 1000 {
		t.Fatalf("streamed responses usage = %+v", finalStreamed.UsageMetadata)
	}
}

func TestBuildOpenAIRequestEffortLevels(t *testing.T) {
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
		t.Run("effort_"+string(tc.level), func(t *testing.T) {
			req := &llm.LLMRequest{
				Model: "o3-mini",
				Contents: []*llm.Content{
					{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "solve"}}},
				},
				Config: &llm.GenerateContentConfig{
					ThinkingConfig: ThinkingConfigForEffort(tc.level, nil),
				},
			}
			raw, err := buildOpenAIRequestWithCaps(req, false, "auto", true, true, false)
			if err != nil {
				t.Fatalf("buildOpenAIRequestWithCaps: %v", err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			got, present := decoded["reasoning_effort"]
			if tc.wantEffort == "" {
				if present {
					t.Fatalf("reasoning_effort = %v, want omitted", got)
				}
				return
			}
			if got != tc.wantEffort {
				t.Fatalf("reasoning_effort = %v, want %q", got, tc.wantEffort)
			}
		})
	}
}

func TestOpenAI_StreamingSplitToolCallDeltas(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		chunks    []string
		wantCalls []struct {
			id   string
			name string
			argK string
			argV string
		}
	}{
		{
			name: "split id then name across chunks",
			chunks: []string{
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_split_1","type":"function","function":{"name":""}}]},"finish_reason":null}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"search","arguments":"{\"q\":"}}]},"finish_reason":null}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"aura\"}"}}]},"finish_reason":null}]}`,
				`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
				`[DONE]`,
			},
			wantCalls: []struct {
				id   string
				name string
				argK string
				argV string
			}{
				{id: "call_split_1", name: "search", argK: "q", argV: "aura"},
			},
		},
		{
			name: "repeated id with empty name preserves existing name",
			chunks: []string{
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_rep_1","type":"function","function":{"name":"read_file","arguments":""}}]},"finish_reason":null}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_rep_1","function":{"name":"","arguments":"{\"path\":\"go.mod\"}"}}]},"finish_reason":null}]}`,
				`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
				`[DONE]`,
			},
			wantCalls: []struct {
				id   string
				name string
				argK string
				argV string
			}{
				{id: "call_rep_1", name: "read_file", argK: "path", argV: "go.mod"},
			},
		},
		{
			name: "interleaved multi-index split tool calls",
			chunks: []string{
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":""}},{"index":1,"id":"call_b","function":{"name":""}}]},"finish_reason":null}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"first","arguments":"{\"k\":\"v1\"}"}},{"index":1,"function":{"name":"second","arguments":"{\"k\":\"v2\"}"}}]},"finish_reason":null}]}`,
				`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
				`[DONE]`,
			},
			wantCalls: []struct {
				id   string
				name string
				argK string
				argV string
			}{
				{id: "call_a", name: "first", argK: "k", argV: "v1"},
				{id: "call_b", name: "second", argK: "k", argV: "v2"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				for _, chunk := range tc.chunks {
					_, _ = io.WriteString(w, "data: "+chunk+"\n\n")
				}
			}))
			defer srv.Close()

			a := mustOpenAIAdapter(t, "gpt-4o", srv.URL, "sk-test", 0)
			resps, err := collect(a.GenerateContent(t.Context(), sampleRequest("run tools"), true))
			if err != nil {
				t.Fatalf("GenerateContent: %v", err)
			}
			if len(resps) == 0 {
				t.Fatal("expected final response")
			}
			final := resps[len(resps)-1]
			if len(final.Content.Parts) != len(tc.wantCalls) {
				t.Fatalf("parts = %d, want %d", len(final.Content.Parts), len(tc.wantCalls))
			}
			for i, want := range tc.wantCalls {
				fc := final.Content.Parts[i].FunctionCall
				if fc == nil {
					t.Fatalf("part[%d] missing FunctionCall", i)
				}
				if fc.ID != want.id || fc.Name != want.name {
					t.Fatalf("part[%d] call = (%q, %q), want (%q, %q)", i, fc.ID, fc.Name, want.id, want.name)
				}
				if fc.Args[want.argK] != want.argV {
					t.Fatalf("part[%d] args[%q] = %v, want %q", i, want.argK, fc.Args[want.argK], want.argV)
				}
			}
		})
	}
}
