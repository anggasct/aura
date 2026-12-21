package model

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/anggasct/aura/internal/platform/llm"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var _ llm.LLM = (*AnthropicAdapter)(nil)

func mustAnthropicAdapter(t *testing.T, name, baseURL, apiKey string, timeout time.Duration) *AnthropicAdapter {
	t.Helper()
	a, err := NewAnthropicAdapter(name, baseURL, apiKey, timeout)
	if err != nil {
		t.Fatalf("NewAnthropicAdapter: %v", err)
	}
	return a
}

func TestAnthropic_NonStreaming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeFixture(t, w, fixtureBytes(t, "anthropic_message.json"))
	}))
	defer srv.Close()

	a := mustAnthropicAdapter(t, "claude-sonnet-4-20250514", srv.URL, "sk-ant", 0)
	resps, err := collect(a.GenerateContent(context.Background(), sampleRequest("hi"), false))
	if err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}
	if len(resps) != 1 {
		t.Fatalf("got %d responses, want 1", len(resps))
	}
	r := resps[0]
	if got := r.Content.Parts[0].Text; got != "Hello from Claude." {
		t.Errorf("text = %q", got)
	}
	if !r.TurnComplete {
		t.Error("TurnComplete = false")
	}
	if r.UsageMetadata.PromptTokenCount != 10 || r.UsageMetadata.CandidatesTokenCount != 4 {
		t.Errorf("usage = %+v", r.UsageMetadata)
	}
}

func TestAnthropic_ToolUseResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeFixture(t, w, fixtureBytes(t, "tool_call_anthropic.json"))
	}))
	defer srv.Close()

	a := mustAnthropicAdapter(t, "claude-sonnet-4-20250514", srv.URL, "sk-ant", 0)
	resps, err := collect(a.GenerateContent(context.Background(), sampleRequest("search go docs"), false))
	if err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}
	fc := resps[0].Content.Parts[0].FunctionCall
	if fc == nil {
		t.Fatal("expected FunctionCall part")
	}
	if fc.Name != "search" || fc.ID != "toolu_001" {
		t.Errorf("function call = %+v", fc)
	}
	if fc.Args["query"] != "go iter.Seq2" {
		t.Errorf("args = %+v", fc.Args)
	}
}

func TestAnthropic_Streaming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeFixture(t, w, fixtureBytes(t, "anthropic_stream.txt"))
	}))
	defer srv.Close()

	a := mustAnthropicAdapter(t, "claude-sonnet-4-20250514", srv.URL, "sk-ant", 0)
	resps, err := collect(a.GenerateContent(context.Background(), sampleRequest("hi"), true))
	if err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}

	var partialCount int
	var partialText string
	var final *llm.LLMResponse
	var partialBuf strings.Builder
	for _, r := range resps {
		if r.Partial {
			partialCount++
			for _, p := range r.Content.Parts {
				if p.Text != "" {
					partialBuf.WriteString(p.Text)
				}
			}
		} else if r.TurnComplete {
			final = r
		}
	}
	if partialCount == 0 {
		t.Fatal("expected partial responses, got 0")
	}
	if final == nil {
		t.Fatal("expected final TurnComplete response")
	}
	partialText = partialBuf.String()
	var finalBuf strings.Builder
	for _, p := range final.Content.Parts {
		if p.Text != "" {
			finalBuf.WriteString(p.Text)
		}
	}
	finalText := finalBuf.String()
	if finalText != "Hello Claude" {
		t.Errorf("final text = %q, want %q", finalText, "Hello Claude")
	}
	if partialText != "Hello Claude" {
		t.Errorf("partial text = %q, want %q", partialText, "Hello Claude")
	}
}

func TestAnthropic_AuthError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	a := mustAnthropicAdapter(t, "claude", srv.URL, "bad-key", 0)
	_, err := collect(a.GenerateContent(context.Background(), sampleRequest("hi"), false))
	if !errors.Is(err, ErrAuthFailed) {
		t.Errorf("err = %v, want ErrAuthFailed", err)
	}
}

func TestAnthropic_Headers(t *testing.T) {
	var gotVersion, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotVersion = r.Header.Get("anthropic-version")
		gotAuth = r.Header.Get("x-api-key")
		writeFixture(t, w, fixtureBytes(t, "anthropic_message.json"))
	}))
	defer srv.Close()

	a := mustAnthropicAdapter(t, "claude-sonnet-4-20250514", srv.URL, "sk-ant", 0)
	if _, err := collect(a.GenerateContent(context.Background(), sampleRequest("hi"), false)); err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}
	if gotVersion != anthropicVersion {
		t.Errorf("anthropic-version = %q, want %q", gotVersion, anthropicVersion)
	}
	if gotAuth != "sk-ant" {
		t.Errorf("x-api-key = %q", gotAuth)
	}
}

func TestAnthropic_RequestBuild(t *testing.T) {
	var captured anthropicRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &captured)
		writeFixture(t, w, fixtureBytes(t, "anthropic_message.json"))
	}))
	defer srv.Close()

	req := &llm.LLMRequest{
		Model: "claude-sonnet-4-20250514",
		Config: &llm.GenerateContentConfig{
			SystemInstruction: &llm.Content{Parts: []*llm.Part{{Text: "you are helpful"}}},
			MaxOutputTokens:   512,
		},
		Contents: []*llm.Content{
			{Role: "user", Parts: []*llm.Part{{Text: "find go docs"}}},
			{Role: "model", Parts: []*llm.Part{{
				FunctionCall: &llm.FunctionCall{ID: "toolu_call_1", Name: "search", Args: map[string]any{"q": "go"}},
			}}},
			{Role: "user", Parts: []*llm.Part{{
				FunctionResponse: &llm.FunctionResponse{ID: "toolu_call_1", Name: "search", Response: map[string]any{"hits": 3}},
			}}},
		},
	}
	a := mustAnthropicAdapter(t, "claude-sonnet-4-20250514", srv.URL, "sk-ant", 0)
	if _, err := collect(a.GenerateContent(context.Background(), req, false)); err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}
	sysBlocks, ok := captured.System.([]any)
	if !ok || len(sysBlocks) != 1 {
		t.Fatalf("system = %#v, want single-element block array", captured.System)
	}
	firstSys, _ := sysBlocks[0].(map[string]any)
	if firstSys["type"] != "text" || firstSys["text"] != "you are helpful" {
		t.Errorf("system[0] = %#v", firstSys)
	}
	if captured.MaxTokens != 512 {
		t.Errorf("max_tokens = %d", captured.MaxTokens)
	}
	var foundToolUse, foundToolResult bool
	for _, msg := range captured.Messages {
		for _, block := range msg.Content {
			if block.Type == "tool_use" && block.ID == "toolu_call_1" {
				foundToolUse = true
			}
			if block.Type == "tool_result" && block.ToolUseID == "toolu_call_1" {
				foundToolResult = true
			}
		}
	}
	if !foundToolUse {
		t.Error("tool_use block not serialized in request")
	}
	if !foundToolResult {
		t.Error("tool_result block not serialized in request")
	}
}

func TestAnthropic_ToolUseArgumentsMustBeObject(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"claude","content":[{"type":"tool_use","id":"toolu_1","name":"search","input":[]}] ,"usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer srv.Close()

	a := mustAnthropicAdapter(t, "claude", srv.URL, "sk-ant", 0)
	_, err := collect(a.GenerateContent(context.Background(), sampleRequest("search"), false))
	if !errors.Is(err, ErrInvalidToolCall) {
		t.Fatalf("err = %v, want ErrInvalidToolCall", err)
	}
}

func TestAnthropic_StreamingInvalidToolCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"message_start\",\"message\":{\"model\":\"claude\",\"usage\":{}}}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_1\",\"name\":\"search\"}}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"partial_json\":\"not-json\"}}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()

	a := mustAnthropicAdapter(t, "claude", srv.URL, "sk-ant", 0)
	_, err := collect(a.GenerateContent(context.Background(), sampleRequest("search"), true))
	if !errors.Is(err, ErrInvalidToolCall) {
		t.Fatalf("err = %v, want ErrInvalidToolCall", err)
	}
}

func TestAnthropic_StreamingStopsWhenCallerStops(t *testing.T) {
	serverDone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, ok := w.(http.Flusher)
		if !ok {
			return
		}
		for _, data := range []string{
			`{"type":"message_start","message":{"model":"claude","usage":{}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"text":"hello"}}`,
			`{"type":"message_stop"}`,
		} {
			_, _ = io.WriteString(w, "data: "+data+"\n\n")
			flusher.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
		close(serverDone)
	}))
	defer srv.Close()

	a := mustAnthropicAdapter(t, "claude", srv.URL, "sk-ant", 0)
	for response, err := range a.GenerateContent(context.Background(), sampleRequest("hi"), true) {
		if err != nil {
			t.Fatalf("GenerateContent: %v", err)
		}
		if response.TurnComplete {
			break
		}
	}
	select {
	case <-serverDone:
	case <-time.After(time.Second):
		t.Fatal("server did not observe iterator cancellation")
	}
}

func TestAnthropicPromptCachingBreakpoints(t *testing.T) {
	req := &llm.LLMRequest{
		Model: "claude-sonnet-4-6",
		Config: &llm.GenerateContentConfig{
			SystemInstruction: llm.NewContentFromText("You are a helpful assistant.", llm.RoleUser),
			Tools: []*llm.Tool{{
				FunctionDeclarations: []*llm.FunctionDeclaration{
					{Name: "read_file", Description: "Read file"},
					{Name: "search_ops", Description: "Search ops"},
				},
			}},
		},
		Contents: []*llm.Content{
			{Role: "user", Parts: []*llm.Part{{Text: "find logs"}}},
			{Role: "model", Parts: []*llm.Part{
				{
					Text:             "let me check",
					Thought:          true,
					ThoughtSignature: []byte("sig-1"),
					PartMetadata: map[string]any{
						"provider_protocol":   ProtocolAnthropicMessages,
						"provider_block_type": "thinking",
					},
				},
				{FunctionCall: &llm.FunctionCall{ID: "toolu_1", Name: "read_file", Args: map[string]any{"path": "a.log"}}},
			}},
			{Role: "user", Parts: []*llm.Part{
				{FunctionResponse: &llm.FunctionResponse{ID: "toolu_1", Name: "read_file", Response: map[string]any{"ok": true}}},
			}},
		},
	}

	ctx := WithDeferredTools(t.Context(), &DeferredTools{
		SearchToolName: "search_ops",
		Catalog: []*llm.FunctionDeclaration{
			{Name: "deferred_tool", Description: "Deferred"},
		},
	})

	raw, err := buildAnthropicRequest(ctx, req, false, true, true, true)
	if err != nil {
		t.Fatalf("buildAnthropicRequest: %v", err)
	}
	var payload struct {
		System   []anthropicSystemBlock `json:"system"`
		Tools    []anthropicTool        `json:"tools"`
		Messages []anthropicMessage     `json:"messages"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}

	breakpoints := 0
	if len(payload.System) != 1 || payload.System[0].CacheControl == nil || payload.System[0].CacheControl.Type != "ephemeral" {
		t.Fatalf("system = %+v, want single ephemeral cache_control block", payload.System)
	}
	breakpoints++

	if len(payload.Tools) != 3 {
		t.Fatalf("tools len = %d, want 3", len(payload.Tools))
	}
	if payload.Tools[1].CacheControl == nil || payload.Tools[1].CacheControl.Type != "ephemeral" {
		t.Fatalf("last core tool cache_control = %+v, want ephemeral", payload.Tools[1].CacheControl)
	}
	if payload.Tools[2].CacheControl != nil {
		t.Fatalf("deferred tool should not carry cache_control: %+v", payload.Tools[2].CacheControl)
	}
	breakpoints++

	lastMsg := payload.Messages[len(payload.Messages)-1]
	if lastMsg.Content[0].CacheControl == nil || lastMsg.Content[0].CacheControl.Type != "ephemeral" {
		t.Fatalf("last message cache_control = %+v, want ephemeral", lastMsg.Content[0].CacheControl)
	}
	breakpoints++
	if breakpoints > 3 {
		t.Fatalf("breakpoints = %d, want <= 3", breakpoints)
	}

	for _, msg := range payload.Messages {
		for _, block := range msg.Content {
			if (block.Type == "thinking" || block.Type == "redacted_thinking") && block.CacheControl != nil {
				t.Fatalf("thinking block %q must never carry cache_control", block.Type)
			}
		}
	}

	thinkingLastReq := &llm.LLMRequest{
		Model: "claude-sonnet-4-6",
		Contents: []*llm.Content{
			{Role: "user", Parts: []*llm.Part{{Text: "hi"}}},
			{Role: "model", Parts: []*llm.Part{
				{Text: "visible"},
				{
					Text:             "internal",
					Thought:          true,
					ThoughtSignature: []byte("sig-tail"),
					PartMetadata: map[string]any{
						"provider_protocol":   ProtocolAnthropicMessages,
						"provider_block_type": "thinking",
					},
				},
			}},
		},
	}
	rawTail, err := buildAnthropicRequest(t.Context(), thinkingLastReq, false, false, true, true)
	if err != nil {
		t.Fatalf("buildAnthropicRequest tail: %v", err)
	}
	var tailPayload struct {
		Messages []anthropicMessage `json:"messages"`
	}
	if err := json.Unmarshal(rawTail, &tailPayload); err != nil {
		t.Fatalf("unmarshal tail: %v", err)
	}
	tailBlocks := tailPayload.Messages[1].Content
	if tailBlocks[0].CacheControl == nil || tailBlocks[0].CacheControl.Type != "ephemeral" {
		t.Fatalf("expected cache_control on text block before trailing thinking block: %+v", tailBlocks)
	}
	if tailBlocks[1].CacheControl != nil {
		t.Fatalf("trailing thinking block must not have cache_control: %+v", tailBlocks[1])
	}

	disabled := false
	var capturedDisabled []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rErr error
		capturedDisabled, rErr = io.ReadAll(r.Body)
		if rErr != nil {
			t.Errorf("read body: %v", rErr)
			return
		}
		writeFixture(t, w, []byte(`{"model":"claude-sonnet-4-6","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2}}`))
	}))
	defer srv.Close()

	adapter := newAnthropicAdapter(nil, "claude-sonnet-4-6", srv.URL, "sk-ant", time.Second, time.Second).withCapabilities(&Capabilities{
		PromptCaching: &disabled,
		ContextTokens: 200000,
		Tokenizer:     "cl100k_base",
	})
	if _, err := collect(adapter.GenerateContent(t.Context(), req, false)); err != nil {
		t.Fatalf("GenerateContent disabled caching: %v", err)
	}
	if strings.Contains(string(capturedDisabled), "cache_control") {
		t.Fatalf("expected zero cache_control markers when PromptCaching=false, got: %s", capturedDisabled)
	}
}

func TestAnthropicThinkingRedactedAndCacheUsageRoundTrip(t *testing.T) {
	nonStreamBody := `{
		"model":"claude-sonnet-4-6",
		"content":[
			{"type":"thinking","thinking":"plan step 1","signature":"sig-abc"},
			{"type":"redacted_thinking","data":"opaque-blob"},
			{"type":"tool_use","id":"toolu_9","name":"lookup","input":{"q":"x"}}
		],
		"stop_reason":"tool_use",
		"usage":{"input_tokens":100,"cache_read_input_tokens":400,"cache_creation_input_tokens":50,"output_tokens":60}
	}`
	resp, err := parseAnthropicResponse([]byte(nonStreamBody))
	if err != nil {
		t.Fatalf("parseAnthropicResponse: %v", err)
	}
	if len(resp.Content.Parts) != 3 {
		t.Fatalf("parts = %d, want 3", len(resp.Content.Parts))
	}
	if !resp.Content.Parts[0].Thought || resp.Content.Parts[0].Text != "plan step 1" || string(resp.Content.Parts[0].ThoughtSignature) != "sig-abc" {
		t.Fatalf("part[0] = %+v", resp.Content.Parts[0])
	}
	if !resp.Content.Parts[1].Thought || string(resp.Content.Parts[1].ThoughtSignature) != "opaque-blob" || resp.Content.Parts[1].PartMetadata["provider_block_type"] != "redacted_thinking" {
		t.Fatalf("part[1] = %+v", resp.Content.Parts[1])
	}
	if resp.Content.Parts[2].FunctionCall == nil || resp.Content.Parts[2].FunctionCall.ID != "toolu_9" {
		t.Fatalf("part[2] = %+v", resp.Content.Parts[2])
	}
	if resp.UsageMetadata == nil ||
		resp.UsageMetadata.PromptTokenCount != 100 ||
		resp.UsageMetadata.CachedContentTokenCount != 400 ||
		resp.UsageMetadata.CacheCreationTokenCount != 50 ||
		resp.UsageMetadata.CandidatesTokenCount != 60 ||
		resp.UsageMetadata.TotalTokenCount != 610 {
		t.Fatalf("usage = %+v", resp.UsageMetadata)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, ev := range []string{
			`{"type":"message_start","message":{"model":"claude-sonnet-4-6","usage":{"input_tokens":100,"cache_read_input_tokens":400,"cache_creation_input_tokens":50}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"plan "}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"step 1"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"abc"}}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"opaque-blob"}}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_9","name":"lookup"}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"q\":\"x\"}"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":60}}`,
			`{"type":"message_stop"}`,
		} {
			_, _ = io.WriteString(w, "data: "+ev+"\n\n")
		}
	}))
	defer srv.Close()

	a := mustAnthropicAdapter(t, "claude-sonnet-4-6", srv.URL, "sk-ant", 0)
	streamed, err := collect(a.GenerateContent(t.Context(), sampleRequest("go"), true))
	if err != nil {
		t.Fatalf("streaming GenerateContent: %v", err)
	}
	final := streamed[len(streamed)-1]
	if len(final.Content.Parts) != 3 {
		t.Fatalf("streamed parts = %d, want 3", len(final.Content.Parts))
	}
	if !final.Content.Parts[0].Thought || final.Content.Parts[0].Text != "plan step 1" || string(final.Content.Parts[0].ThoughtSignature) != "sig-abc" {
		t.Fatalf("streamed part[0] = %+v", final.Content.Parts[0])
	}
	if !final.Content.Parts[1].Thought || string(final.Content.Parts[1].ThoughtSignature) != "opaque-blob" || final.Content.Parts[1].PartMetadata["provider_block_type"] != "redacted_thinking" {
		t.Fatalf("streamed part[1] = %+v", final.Content.Parts[1])
	}
	if final.UsageMetadata == nil ||
		final.UsageMetadata.PromptTokenCount != 100 ||
		final.UsageMetadata.CachedContentTokenCount != 400 ||
		final.UsageMetadata.CacheCreationTokenCount != 50 ||
		final.UsageMetadata.CandidatesTokenCount != 60 ||
		final.UsageMetadata.TotalTokenCount != 610 {
		t.Fatalf("streamed usage = %+v", final.UsageMetadata)
	}

	nextParts := append([]*llm.Part{}, final.Content.Parts...)
	nextParts = append(nextParts,
		&llm.Part{Text: "unsigned thought", Thought: true},
		&llm.Part{Text: "foreign thought", Thought: true, ThoughtSignature: []byte("gem-sig"), PartMetadata: map[string]any{"provider_protocol": ProtocolGeminiNative}},
	)
	msgs, err := contentToAnthropicMessages(&llm.Content{Role: "model", Parts: nextParts}, nil, nil)
	if err != nil {
		t.Fatalf("contentToAnthropicMessages: %v", err)
	}
	if len(msgs) != 1 || len(msgs[0].Content) != 3 {
		t.Fatalf("encoded blocks = %+v, want exactly 3 (thinking, redacted_thinking, tool_use)", msgs)
	}
	if msgs[0].Content[0].Type != "thinking" || msgs[0].Content[0].Thinking == nil || *msgs[0].Content[0].Thinking != "plan step 1" || msgs[0].Content[0].Signature != "sig-abc" {
		t.Fatalf("encoded[0] = %+v", msgs[0].Content[0])
	}
	if msgs[0].Content[1].Type != "redacted_thinking" || msgs[0].Content[1].Data != "opaque-blob" {
		t.Fatalf("encoded[1] = %+v", msgs[0].Content[1])
	}
	if msgs[0].Content[2].Type != "tool_use" {
		t.Fatalf("encoded[2] = %+v", msgs[0].Content[2])
	}

	emptyThinkingMsgs, err := contentToAnthropicMessages(&llm.Content{
		Role: "model",
		Parts: []*llm.Part{{
			Text:             "",
			Thought:          true,
			ThoughtSignature: []byte("sig-empty"),
			PartMetadata: map[string]any{
				"provider_protocol":   ProtocolAnthropicMessages,
				"provider_block_type": "thinking",
			},
		}},
	}, nil, nil)
	if err != nil {
		t.Fatalf("contentToAnthropicMessages empty thinking: %v", err)
	}
	rawEmptyThinking, err := json.Marshal(emptyThinkingMsgs)
	if err != nil {
		t.Fatalf("marshal empty thinking: %v", err)
	}
	if !strings.Contains(string(rawEmptyThinking), `"thinking":""`) {
		t.Fatalf("expected explicit empty thinking field in JSON, got: %s", rawEmptyThinking)
	}
	clamped := anthropicUsageToMetadata(&anthropicUsage{
		InputTokens:              -5,
		OutputTokens:             -3,
		CacheReadInputTokens:     -2,
		CacheCreationInputTokens: -1,
	})
	if clamped.PromptTokenCount != 0 || clamped.CandidatesTokenCount != 0 || clamped.CachedContentTokenCount != 0 || clamped.CacheCreationTokenCount != 0 || clamped.TotalTokenCount != 0 {
		t.Fatalf("negative anthropic usage was not clamped: %+v", clamped)
	}
}

func TestBuildAnthropicRequestThinkingLevelsAndInvariants(t *testing.T) {
	temp := float32(0.7)
	topP := float32(0.9)

	cases := []struct {
		level      string
		wantBudget int32
	}{
		{"low", 2048},
		{"medium", 8192},
		{"high", 16384},
		{"max", 32768},
	}
	for _, tc := range cases {
		t.Run("level_"+tc.level, func(t *testing.T) {
			req := &llm.LLMRequest{
				Model: "claude-sonnet-4-6",
				Contents: []*llm.Content{
					{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "think deeply"}}},
				},
				Config: &llm.GenerateContentConfig{
					MaxOutputTokens: 1024,
					Temperature:     &temp,
					TopP:            &topP,
					ThinkingConfig:  ThinkingConfigForEffort(EffortLevel(tc.level), nil),
				},
			}
			raw, err := buildAnthropicRequest(t.Context(), req, false, false, true, true)
			if err != nil {
				t.Fatalf("buildAnthropicRequest: %v", err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			thinking, ok := decoded["thinking"].(map[string]any)
			if !ok {
				t.Fatalf("thinking missing: %v", decoded)
			}
			budgetVal, ok := thinking["budget_tokens"].(float64)
			if !ok || thinking["type"] != "enabled" || int32(budgetVal) != tc.wantBudget {
				t.Fatalf("thinking = %+v, want enabled/%d", thinking, tc.wantBudget)
			}
			maxVal, ok := decoded["max_tokens"].(float64)
			if !ok {
				t.Fatalf("max_tokens missing or not numeric: %v", decoded["max_tokens"])
			}
			maxTokens := int32(maxVal)
			if maxTokens < tc.wantBudget+2048 {
				t.Fatalf("max_tokens = %d, want >= %d", maxTokens, tc.wantBudget+2048)
			}
			if _, hasTemp := decoded["temperature"]; hasTemp {
				t.Fatalf("temperature must be stripped when thinking enabled: %v", decoded["temperature"])
			}
			if _, hasTopP := decoded["top_p"]; hasTopP {
				t.Fatalf("top_p must be stripped when thinking enabled: %v", decoded["top_p"])
			}
		})
	}

	t.Run("off omits thinking and keeps sampling params", func(t *testing.T) {
		req := &llm.LLMRequest{
			Model: "claude-sonnet-4-6",
			Contents: []*llm.Content{
				{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "quick"}}},
			},
			Config: &llm.GenerateContentConfig{
				MaxOutputTokens: 1024,
				Temperature:     &temp,
				TopP:            &topP,
				ThinkingConfig:  ThinkingConfigForEffort(EffortOff, nil),
			},
		}
		raw, err := buildAnthropicRequest(t.Context(), req, false, false, true, true)
		if err != nil {
			t.Fatalf("buildAnthropicRequest: %v", err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if _, hasThinking := decoded["thinking"]; hasThinking {
			t.Fatalf("thinking must be omitted on off: %v", decoded["thinking"])
		}
		if _, hasTemp := decoded["temperature"]; !hasTemp {
			t.Fatal("temperature should be preserved when thinking is off")
		}
		if _, hasTopP := decoded["top_p"]; !hasTopP {
			t.Fatal("top_p should be preserved when thinking is off")
		}
	})
}

func TestAnthropic_DefaultMaxTokensAndHeadroom(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		cfg           *llm.GenerateContentConfig
		wantMinTokens int32
		wantExact     int32
	}{
		{
			name:          "nil config defaults well above 1024",
			cfg:           nil,
			wantMinTokens: anthropicDefaultMaxTokens,
			wantExact:     anthropicDefaultMaxTokens,
		},
		{
			name:          "zero max output tokens defaults well above 1024",
			cfg:           &llm.GenerateContentConfig{},
			wantMinTokens: anthropicDefaultMaxTokens,
			wantExact:     anthropicDefaultMaxTokens,
		},
		{
			name:          "explicit max output tokens preserved",
			cfg:           &llm.GenerateContentConfig{MaxOutputTokens: 2048},
			wantMinTokens: 2048,
			wantExact:     2048,
		},
		{
			name: "thinking budget preserves headroom above default",
			cfg: &llm.GenerateContentConfig{
				ThinkingConfig: ThinkingConfigForEffort(EffortHigh, nil),
			},
			wantMinTokens: 16384 + 2048,
			wantExact:     16384 + 2048,
		},
		{
			name: "thinking budget preserves headroom over explicit small max",
			cfg: &llm.GenerateContentConfig{
				MaxOutputTokens: 512,
				ThinkingConfig:  ThinkingConfigForEffort(EffortLow, nil),
			},
			wantMinTokens: 2048 + 2048,
			wantExact:     2048 + 2048,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := &llm.LLMRequest{
				Model:    "claude-sonnet-4-6",
				Config:   tc.cfg,
				Contents: []*llm.Content{llm.NewContentFromText("hello", llm.RoleUser)},
			}
			raw, err := buildAnthropicRequest(t.Context(), req, false, false, true, true)
			if err != nil {
				t.Fatalf("buildAnthropicRequest: %v", err)
			}
			var decoded anthropicRequest
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if decoded.MaxTokens < tc.wantMinTokens || decoded.MaxTokens != tc.wantExact {
				t.Fatalf("max_tokens = %d, want %d (>= %d)", decoded.MaxTokens, tc.wantExact, tc.wantMinTokens)
			}
		})
	}
}

func TestAnthropic_FourthCacheBreakpointMultiTurnAndCoalescing(t *testing.T) {
	t.Parallel()

	countBreakpoints := func(t *testing.T, raw []byte) (int, anthropicRequest) {
		t.Helper()
		var parsed anthropicRequest
		if err := json.Unmarshal(raw, &parsed); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		total := 0
		if sysSlice, ok := parsed.System.([]any); ok {
			for _, item := range sysSlice {
				if m, ok := item.(map[string]any); ok && m["cache_control"] != nil {
					total++
				}
			}
		}
		for _, tool := range parsed.Tools {
			if tool.CacheControl != nil {
				total++
			}
		}
		for _, msg := range parsed.Messages {
			for _, block := range msg.Content {
				if block.CacheControl != nil {
					if block.Type == blockTypeThinking || block.Type == blockTypeRedactedThinking {
						t.Fatalf("thinking block %q must never carry cache_control", block.Type)
					}
					total++
				}
			}
		}
		if total > anthropicMaxCacheBreakpoints {
			t.Fatalf("breakpoints = %d, exceeds anthropic limit %d", total, anthropicMaxCacheBreakpoints)
		}
		return total, parsed
	}

	t.Run("multi-turn with ephemeral and budget blocks gets 4th breakpoint on persisted history and coalesces user blocks", func(t *testing.T) {
		t.Parallel()
		req := &llm.LLMRequest{
			Model: "claude-sonnet-4-6",
			Config: &llm.GenerateContentConfig{
				SystemInstruction: llm.NewContentFromText("system instructions", llm.RoleUser),
				Tools: []*llm.Tool{{
					FunctionDeclarations: []*llm.FunctionDeclaration{
						{Name: "read_file", Description: "read", Core: true},
					},
				}},
			},
			Contents: []*llm.Content{
				llm.NewContentFromText("turn 1 prompt", llm.RoleUser),
				llm.NewContentFromText("turn 1 reply", llm.RoleModel),
				llm.NewContentFromText("ephemeral recall block", llm.RoleUser),
				llm.NewContentFromText("budget notice block", llm.RoleUser),
				llm.NewContentFromText("turn 2 prompt", llm.RoleUser),
			},
		}
		raw, err := buildAnthropicRequest(t.Context(), req, false, false, true, true)
		if err != nil {
			t.Fatalf("buildAnthropicRequest: %v", err)
		}
		total, parsed := countBreakpoints(t, raw)
		if total != 4 {
			t.Fatalf("breakpoints = %d, want 4", total)
		}
		if len(parsed.Messages) != 3 {
			t.Fatalf("messages len = %d, want 3 alternating messages", len(parsed.Messages))
		}
		if parsed.Messages[0].Role != "user" || parsed.Messages[1].Role != "assistant" || parsed.Messages[2].Role != "user" {
			t.Fatalf("roles = [%s %s %s], want [user assistant user]", parsed.Messages[0].Role, parsed.Messages[1].Role, parsed.Messages[2].Role)
		}
		if len(parsed.Messages[2].Content) != 3 {
			t.Fatalf("coalesced user content blocks = %d, want 3", len(parsed.Messages[2].Content))
		}
		if parsed.Messages[1].Content[0].CacheControl == nil || parsed.Messages[1].Content[0].CacheControl.Type != "ephemeral" {
			t.Fatalf("persisted history message missing cache_control: %+v", parsed.Messages[1])
		}
		if parsed.Messages[2].Content[2].CacheControl == nil || parsed.Messages[2].Content[2].CacheControl.Type != "ephemeral" {
			t.Fatalf("tail user message missing cache_control: %+v", parsed.Messages[2])
		}
		if parsed.Messages[2].Content[0].CacheControl != nil || parsed.Messages[2].Content[1].CacheControl != nil {
			t.Fatalf("ephemeral prefix blocks must not carry extra cache_control: %+v", parsed.Messages[2].Content)
		}
	})

	t.Run("multi-turn tool loop pins 4th breakpoint to persisted history before ephemeral blocks", func(t *testing.T) {
		t.Parallel()
		req := &llm.LLMRequest{
			Model: "claude-sonnet-4-6",
			Config: &llm.GenerateContentConfig{
				SystemInstruction: llm.NewContentFromText("system instructions", llm.RoleUser),
				Tools: []*llm.Tool{{
					FunctionDeclarations: []*llm.FunctionDeclaration{
						{Name: "read_file", Description: "read", Core: true},
					},
				}},
			},
			Contents: []*llm.Content{
				llm.NewContentFromText("turn 1 prompt", llm.RoleUser),
				llm.NewContentFromText("turn 1 reply", llm.RoleModel),
				llm.NewContentFromText("ephemeral recall", llm.RoleUser),
				llm.NewContentFromText("turn 2 prompt", llm.RoleUser),
				{Role: llm.RoleModel, Parts: []*llm.Part{{FunctionCall: &llm.FunctionCall{ID: "toolu_1", Name: "read_file", Args: map[string]any{"path": "a.go"}}}}},
				{Role: llm.RoleUser, Parts: []*llm.Part{{FunctionResponse: &llm.FunctionResponse{ID: "toolu_1", Name: "read_file", Response: map[string]any{"ok": true}}}}},
			},
		}
		raw, err := buildAnthropicRequest(t.Context(), req, false, false, true, true)
		if err != nil {
			t.Fatalf("buildAnthropicRequest: %v", err)
		}
		total, parsed := countBreakpoints(t, raw)
		if total != 4 {
			t.Fatalf("breakpoints = %d, want 4", total)
		}
		if len(parsed.Messages) != 5 {
			t.Fatalf("messages len = %d, want 5", len(parsed.Messages))
		}
		if parsed.Messages[1].Content[0].CacheControl == nil {
			t.Fatalf("expected persisted history message[1] to carry cache_control: %+v", parsed.Messages[1])
		}
		if parsed.Messages[4].Content[0].CacheControl == nil {
			t.Fatalf("expected final tool_result message[4] to carry cache_control: %+v", parsed.Messages[4])
		}
	})

	t.Run("consecutive assistant messages coalesce cleanly", func(t *testing.T) {
		t.Parallel()
		req := &llm.LLMRequest{
			Model: "claude-sonnet-4-6",
			Contents: []*llm.Content{
				llm.NewContentFromText("hi", llm.RoleUser),
				llm.NewContentFromText("part 1", llm.RoleModel),
				llm.NewContentFromText("part 2", llm.RoleModel),
				llm.NewContentFromText("next", llm.RoleUser),
			},
		}
		raw, err := buildAnthropicRequest(t.Context(), req, false, false, true, true)
		if err != nil {
			t.Fatalf("buildAnthropicRequest: %v", err)
		}
		_, parsed := countBreakpoints(t, raw)
		if len(parsed.Messages) != 3 {
			t.Fatalf("messages len = %d, want 3", len(parsed.Messages))
		}
		if parsed.Messages[1].Role != "assistant" || len(parsed.Messages[1].Content) != 2 {
			t.Fatalf("assistant message = %+v, want 2 coalesced text blocks", parsed.Messages[1])
		}
		if parsed.Messages[1].Content[0].Text != "part 1" || parsed.Messages[1].Content[1].Text != "part 2" {
			t.Fatalf("assistant blocks = %+v", parsed.Messages[1].Content)
		}
	})
}
