package model

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/llm"
)

func int32Ptr(v int32) *int32 {
	return &v
}

func TestBuildOpenAIRequestStructuredOutputAndReasoning(t *testing.T) {
	reqWithJSON := &llm.LLMRequest{
		Model: "gpt-4o",
		Config: &llm.GenerateContentConfig{
			SystemInstruction: llm.NewContentFromText("Return a JSON object.", llm.RoleUser),
			ResponseMIMEType:  "application/json",
			ThinkingConfig: &llm.ThinkingConfig{
				IncludeThoughts: false,
				ThinkingBudget:  int32Ptr(0),
			},
		},
		Contents: []*llm.Content{llm.NewContentFromText("summarize this", llm.RoleUser)},
	}

	raw, err := buildOpenAIRequestWithCaps(reqWithJSON, false, "auto", true, true)
	if err != nil {
		t.Fatalf("buildOpenAIRequestWithCaps failed: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	rf, ok := payload["response_format"].(map[string]any)
	if !ok || rf["type"] != "json_object" {
		t.Fatalf("expected json_object response_format, got %#v", payload["response_format"])
	}
	if _, exists := payload["reasoning_effort"]; exists {
		t.Fatalf("expected reasoning_effort omitted when ThinkingLevel is empty, got %#v", payload["reasoning_effort"])
	}

	reqExplicitLevel := &llm.LLMRequest{
		Model: "o3-mini",
		Config: &llm.GenerateContentConfig{
			ResponseJsonSchema: map[string]any{"type": "object"},
			ThinkingConfig: &llm.ThinkingConfig{
				IncludeThoughts: false,
				ThinkingLevel:   "low",
			},
		},
		Contents: []*llm.Content{llm.NewContentFromText("hello", llm.RoleUser)},
	}
	raw, err = buildOpenAIRequestWithCaps(reqExplicitLevel, false, "auto", true, true)
	if err != nil {
		t.Fatalf("buildOpenAIRequestWithCaps schema failed: %v", err)
	}
	payload = nil
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal schema payload: %v", err)
	}
	rf, ok = payload["response_format"].(map[string]any)
	if !ok || rf["type"] != "json_schema" {
		t.Fatalf("expected json_schema response_format, got %#v", payload["response_format"])
	}
	if payload["reasoning_effort"] != "low" {
		t.Fatalf("expected reasoning_effort=low, got %#v", payload["reasoning_effort"])
	}

	reqNoJSONWord := &llm.LLMRequest{
		Model: "gpt-4o",
		Config: &llm.GenerateContentConfig{
			ResponseMIMEType: "application/json",
			ThinkingConfig: &llm.ThinkingConfig{
				ThinkingLevel: "none",
			},
		},
		Contents: []*llm.Content{llm.NewContentFromText("summarize this", llm.RoleUser)},
	}
	raw, err = buildOpenAIRequestWithCaps(reqNoJSONWord, false, "auto", true, true)
	if err != nil {
		t.Fatalf("buildOpenAIRequestWithCaps no-json failed: %v", err)
	}
	payload = nil
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal no-json payload: %v", err)
	}
	if _, exists := payload["response_format"]; exists {
		t.Fatalf("expected response_format omitted when prompt lacks json keyword, got %#v", payload["response_format"])
	}
	if _, exists := payload["reasoning_effort"]; exists {
		t.Fatalf("expected reasoning_effort omitted for non-standard level none, got %#v", payload["reasoning_effort"])
	}

	raw, err = buildOpenAIRequestWithCaps(reqExplicitLevel, false, "auto", false, false)
	if err != nil {
		t.Fatalf("buildOpenAIRequestWithCaps caps false failed: %v", err)
	}
	payload = nil
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal caps false payload: %v", err)
	}
	if _, exists := payload["response_format"]; exists {
		t.Fatalf("expected response_format omitted when capability false")
	}
	if _, exists := payload["reasoning_effort"]; exists {
		t.Fatalf("expected reasoning_effort omitted when capability false")
	}
}

func TestBuildOpenAIResponsesRequestStructuredOutputAndReasoning(t *testing.T) {
	req := &llm.LLMRequest{
		Model: "o3-mini",
		Config: &llm.GenerateContentConfig{
			SystemInstruction: llm.NewContentFromText("Output JSON only.", llm.RoleUser),
			ResponseMIMEType:  "application/json",
			ThinkingConfig: &llm.ThinkingConfig{
				IncludeThoughts: false,
				ThinkingBudget:  int32Ptr(0),
			},
		},
		Contents: []*llm.Content{llm.NewContentFromText("summarize", llm.RoleUser)},
	}
	raw, err := buildOpenAIResponsesRequest(context.Background(), req, false, false, true, true)
	if err != nil {
		t.Fatalf("buildOpenAIResponsesRequest failed: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal responses payload: %v", err)
	}
	textObj, ok := payload["text"].(map[string]any)
	if !ok {
		t.Fatalf("expected text object, got %#v", payload["text"])
	}
	formatObj, ok := textObj["format"].(map[string]any)
	if !ok || formatObj["type"] != "json_object" {
		t.Fatalf("expected text.format.type=json_object, got %#v", textObj["format"])
	}
	reasoningObj, ok := payload["reasoning"].(map[string]any)
	if !ok || reasoningObj["effort"] != "low" {
		t.Fatalf("expected reasoning.effort=low, got %#v", payload["reasoning"])
	}

	raw, err = buildOpenAIResponsesRequest(context.Background(), req, false, false, false, false)
	if err != nil {
		t.Fatalf("buildOpenAIResponsesRequest caps false failed: %v", err)
	}
	payload = nil
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal responses caps false payload: %v", err)
	}
	if _, exists := payload["text"]; exists {
		t.Fatalf("expected text omitted when structured output capability false")
	}
	if _, exists := payload["reasoning"]; exists {
		t.Fatalf("expected reasoning omitted when reasoning capability false")
	}
}

func TestBuildAnthropicRequestThinkingBehavior(t *testing.T) {
	suppressed := &llm.LLMRequest{
		Model: "claude-sonnet-4",
		Config: &llm.GenerateContentConfig{
			ThinkingConfig: &llm.ThinkingConfig{
				IncludeThoughts: false,
				ThinkingBudget:  int32Ptr(0),
			},
		},
		Contents: []*llm.Content{llm.NewContentFromText("summarize", llm.RoleUser)},
	}
	raw, err := buildAnthropicRequest(context.Background(), suppressed, false, false, true)
	if err != nil {
		t.Fatalf("buildAnthropicRequest suppressed failed: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal anthropic suppressed payload: %v", err)
	}
	if _, exists := payload["thinking"]; exists {
		t.Fatalf("expected thinking omitted when suppressed, got %#v", payload["thinking"])
	}

	enabled := &llm.LLMRequest{
		Model: "claude-sonnet-4",
		Config: &llm.GenerateContentConfig{
			ThinkingConfig: &llm.ThinkingConfig{
				IncludeThoughts: true,
				ThinkingBudget:  int32Ptr(1024),
			},
		},
		Contents: []*llm.Content{llm.NewContentFromText("reason", llm.RoleUser)},
	}
	raw, err = buildAnthropicRequest(context.Background(), enabled, false, false, true)
	if err != nil {
		t.Fatalf("buildAnthropicRequest enabled failed: %v", err)
	}
	payload = nil
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal anthropic enabled payload: %v", err)
	}
	thinking, ok := payload["thinking"].(map[string]any)
	if !ok || thinking["type"] != "enabled" || thinking["budget_tokens"] != float64(1024) {
		t.Fatalf("expected thinking enabled budget 1024, got %#v", payload["thinking"])
	}
}

func TestGeminiStructuredOutputAndThoughtSeparation(t *testing.T) {
	var capturedBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		capturedBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		if strings.Contains(r.URL.Path, "streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"modelVersion\":\"gemini-2.5-flash\",\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"internal thinking\",\"thought\":true}]}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"modelVersion\":\"gemini-2.5-flash\",\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"{\\\"goals\\\":[\\\"ship\\\"]}\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":12,\"candidatesTokenCount\":8,\"totalTokenCount\":20}}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"modelVersion":"gemini-2.5-flash","candidates":[{"content":{"role":"model","parts":[{"text":"hidden chain","thought":true},{"text":"{\"goals\":[\"ship\"]}"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":8,"totalTokenCount":20}}`)
	}))
	defer server.Close()

	req := &llm.LLMRequest{
		Model: "gemini-2.5-flash",
		Config: &llm.GenerateContentConfig{
			ResponseMIMEType: "application/json",
			ThinkingConfig: &llm.ThinkingConfig{
				IncludeThoughts: false,
				ThinkingBudget:  int32Ptr(0),
			},
		},
		Contents: []*llm.Content{llm.NewContentFromText("return json", llm.RoleUser)},
	}

	nonStreamAdapter := newGeminiAdapter(nil, "gemini-2.5-flash", server.URL, "k", time.Second, time.Second).withCapabilities(&Capabilities{
		StructuredOutput: true,
		Reasoning:        true,
	})
	var nonStreamResp *llm.LLMResponse
	for resp, err := range nonStreamAdapter.GenerateContent(context.Background(), req, false) {
		if err != nil {
			t.Fatalf("non-stream GenerateContent error: %v", err)
		}
		nonStreamResp = resp
	}
	if nonStreamResp == nil || nonStreamResp.Content == nil || len(nonStreamResp.Content.Parts) != 2 {
		t.Fatalf("expected 2 parts in non-stream response, got %#v", nonStreamResp)
	}
	if !nonStreamResp.Content.Parts[0].Thought || nonStreamResp.Content.Parts[0].Text != "hidden chain" {
		t.Fatalf("expected first part to be thought, got %#v", nonStreamResp.Content.Parts[0])
	}
	if nonStreamResp.Content.Parts[1].Thought || nonStreamResp.Content.Parts[1].Text != `{"goals":["ship"]}` {
		t.Fatalf("expected second part to be answer text, got %#v", nonStreamResp.Content.Parts[1])
	}

	var sent map[string]any
	if err := json.Unmarshal(capturedBody, &sent); err != nil {
		t.Fatalf("unmarshal gemini request: %v", err)
	}
	genCfg, ok := sent["generationConfig"].(map[string]any)
	if !ok {
		t.Fatalf("expected generationConfig in request, got %#v", sent)
	}
	if genCfg["responseMimeType"] != "application/json" {
		t.Fatalf("expected responseMimeType=application/json, got %#v", genCfg["responseMimeType"])
	}
	thinkingCfg, ok := genCfg["thinkingConfig"].(map[string]any)
	if !ok || thinkingCfg["thinkingBudget"] != float64(0) {
		t.Fatalf("expected thinkingBudget=0, got %#v", genCfg["thinkingConfig"])
	}

	streamAdapter := newGeminiAdapter(nil, "gemini-2.5-flash", server.URL, "k", time.Second, time.Second).withStreaming(true).withCapabilities(&Capabilities{
		Streaming:        true,
		StructuredOutput: true,
		Reasoning:        true,
	})
	var partials []*llm.LLMResponse
	var finalResp *llm.LLMResponse
	for resp, err := range streamAdapter.GenerateContent(context.Background(), req, true) {
		if err != nil {
			t.Fatalf("stream GenerateContent error: %v", err)
		}
		if resp.Partial {
			partials = append(partials, resp)
		} else {
			finalResp = resp
		}
	}
	for _, p := range partials {
		for _, part := range p.Content.Parts {
			if strings.Contains(part.Text, "internal thinking") {
				t.Fatalf("thought text leaked into partial chunk: %q", part.Text)
			}
		}
	}
	if finalResp == nil || finalResp.Content == nil || len(finalResp.Content.Parts) != 2 {
		t.Fatalf("expected 2 parts in final streamed response, got %#v", finalResp)
	}
	if !finalResp.Content.Parts[0].Thought || finalResp.Content.Parts[0].Text != "internal thinking" {
		t.Fatalf("expected streamed thought part first, got %#v", finalResp.Content.Parts[0])
	}
	if finalResp.Content.Parts[1].Thought || finalResp.Content.Parts[1].Text != `{"goals":["ship"]}` {
		t.Fatalf("expected streamed answer text second without thought leakage, got %#v", finalResp.Content.Parts[1])
	}
}

func TestPredicateForRequestThoughtSuppression(t *testing.T) {
	suppressed := &llm.LLMRequest{
		Config: &llm.GenerateContentConfig{
			ThinkingConfig: &llm.ThinkingConfig{
				IncludeThoughts: false,
				ThinkingBudget:  int32Ptr(0),
			},
		},
	}
	pred := PredicateForRequest(suppressed)
	if pred.Reasoning {
		t.Fatalf("expected Reasoning=false when ThinkingConfig suppresses thoughts")
	}

	enabled := &llm.LLMRequest{
		Config: &llm.GenerateContentConfig{
			ThinkingConfig: &llm.ThinkingConfig{
				IncludeThoughts: true,
				ThinkingBudget:  int32Ptr(512),
			},
		},
	}
	pred = PredicateForRequest(enabled)
	if !pred.Reasoning {
		t.Fatalf("expected Reasoning=true when ThinkingConfig enables thoughts")
	}

	budgetOnly := &llm.LLMRequest{
		Config: &llm.GenerateContentConfig{
			ThinkingConfig: &llm.ThinkingConfig{
				ThinkingBudget: int32Ptr(256),
			},
		},
	}
	pred = PredicateForRequest(budgetOnly)
	if !pred.Reasoning {
		t.Fatalf("expected Reasoning=true when ThinkingBudget > 0")
	}

	levelOnly := &llm.LLMRequest{
		Config: &llm.GenerateContentConfig{
			ThinkingConfig: &llm.ThinkingConfig{
				ThinkingLevel: "high",
			},
		},
	}
	pred = PredicateForRequest(levelOnly)
	if !pred.Reasoning {
		t.Fatalf("expected Reasoning=true when ThinkingLevel is explicit")
	}
}

func TestFallbackAdapterFallsBackToNonStructuredCandidateWhenNotRequired(t *testing.T) {
	failingPrimary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"upstream unavailable"}}`, http.StatusServiceUnavailable)
	}))
	defer failingPrimary.Close()

	var fallbackBody []byte
	healthyFallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		fallbackBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read fallback body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"fallback-plain","choices":[{"message":{"role":"assistant","content":"{\"ok\":true}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":4,"total_tokens":9}}`)
	}))
	defer healthyFallback.Close()

	primaryAdapter := newOpenAIAdapter(nil, "primary-json", failingPrimary.URL, "k", time.Second, time.Second).withCapabilities(&Capabilities{
		StructuredOutput: true,
		Reasoning:        true,
	})
	primaryAdapter.core.retry.MaxRetries = 0
	fallbackAdapter := newOpenAIAdapter(nil, "fallback-plain", healthyFallback.URL, "k", time.Second, time.Second).withCapabilities(&Capabilities{
		StructuredOutput: false,
		Reasoning:        false,
	})
	fallbackAdapter.core.retry.MaxRetries = 0

	route := ModelRoute{
		Candidates:          []string{"primary-json", "fallback-plain"},
		MaxProviderAttempts: 2,
	}
	defs := map[string]Definition{
		"primary-json":   {Model: "primary-json", Capabilities: Capabilities{ContextTokens: 128000, Tokenizer: "cl100k_base", StructuredOutput: true, Reasoning: true}},
		"fallback-plain": {Model: "fallback-plain", Capabilities: Capabilities{ContextTokens: 128000, Tokenizer: "cl100k_base", StructuredOutput: false, Reasoning: false}},
	}
	candidates := MapAdapterResolver{
		"primary-json":   primaryAdapter,
		"fallback-plain": fallbackAdapter,
	}
	fb := NewFallbackAdapter("auxiliary", route, defs, NewCircuitManager(time.Now, nil), candidates)

	req := &llm.LLMRequest{
		Config: &llm.GenerateContentConfig{
			SystemInstruction: llm.NewContentFromText("Return JSON.", llm.RoleUser),
			ThinkingConfig: &llm.ThinkingConfig{
				IncludeThoughts: false,
				ThinkingBudget:  int32Ptr(0),
			},
		},
		Contents: []*llm.Content{llm.NewContentFromText("summarize", llm.RoleUser)},
	}
	var got *llm.LLMResponse
	for resp, err := range fb.GenerateContent(context.Background(), req, false) {
		if err != nil {
			t.Fatalf("fallback GenerateContent failed: %v", err)
		}
		got = resp
	}
	if got == nil || got.Content == nil || len(got.Content.Parts) == 0 || got.Content.Parts[0].Text != `{"ok":true}` {
		t.Fatalf("unexpected fallback response: %#v", got)
	}
	var parsed map[string]any
	if err := json.Unmarshal(fallbackBody, &parsed); err != nil {
		t.Fatalf("unmarshal fallback body: %v", err)
	}
	if _, exists := parsed["response_format"]; exists {
		t.Fatalf("expected fallback candidate without StructuredOutput to omit response_format")
	}
	if _, exists := parsed["reasoning_effort"]; exists {
		t.Fatalf("expected fallback candidate without Reasoning to omit reasoning_effort")
	}
}
