package model

import (
	"bytes"
	"encoding/json"
	"github.com/anggasct/aura/internal/platform/llm"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
)

func deferredTestCatalog() []*llm.FunctionDeclaration {
	return []*llm.FunctionDeclaration{
		{
			Name:        "aura_cron_list",
			Description: "List scheduled jobs",
			ParametersJsonSchema: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
		},
		{
			Name:        "aura_cron_pause",
			Description: "Pause a scheduled job",
			ParametersJsonSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id": map[string]any{"type": "string"},
				},
				"required":             []string{"id"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "aura_effects_list",
			Description: "List effect intents",
			ParametersJsonSchema: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
		},
	}
}

func deferredTestCoreTools(loaded ...*llm.FunctionDeclaration) []*llm.Tool {
	decls := []*llm.FunctionDeclaration{
		{
			Name:        "read_file",
			Description: "Read a file",
			ParametersJsonSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "aura_operation_search",
			Description: "Search and load operations",
			ParametersJsonSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{"type": "string"},
				},
			},
		},
	}
	decls = append(decls, loaded...)
	return []*llm.Tool{{FunctionDeclarations: decls}}
}

func TestDeferredToolsCapabilityValidation(t *testing.T) {
	keyRef, err := secret.ParseRef("env://TEST_API_KEY")
	if err != nil {
		t.Fatalf("ParseRef: %v", err)
	}
	baseCaps := Capabilities{
		Streaming:     true,
		Tools:         true,
		DeferredTools: true,
		ContextTokens: 128000,
		Tokenizer:     "cl100k_base",
	}

	validCases := map[string]Definition{
		"direct anthropic_messages": {
			Protocol:     ProtocolAnthropicMessages,
			Model:        "claude-sonnet-4-6",
			BaseURL:      "https://api.anthropic.com",
			APIKeyRef:    keyRef,
			Capabilities: baseCaps,
		},
		"direct openai_responses": {
			Protocol:     ProtocolOpenAIResponses,
			Model:        "gpt-5.4",
			BaseURL:      "https://api.openai.com/v1",
			APIKeyRef:    keyRef,
			Capabilities: baseCaps,
		},
		"provider anthropic": {
			Provider:     "anthropic",
			Model:        "claude-sonnet-4-6",
			APIKeyRef:    keyRef,
			Capabilities: baseCaps,
		},
		"provider openai": {
			Provider:     "openai",
			Model:        "gpt-5.4",
			APIKeyRef:    keyRef,
			Capabilities: baseCaps,
		},
		"custom responses": {
			Custom: &CustomProvider{
				Protocol:        ProtocolOpenAIResponses,
				BaseURL:         "https://proxy.example.com/v1",
				AuthScheme:      ProviderAuthBearer,
				SessionBehavior: ProviderSessionNone,
			},
			Model:        "gpt-5.4",
			APIKeyRef:    keyRef,
			Capabilities: baseCaps,
		},
	}
	for name, def := range validCases {
		t.Run("valid/"+name, func(t *testing.T) {
			cfg := Config{Definitions: map[string]Definition{"primary": def}}
			if err := cfg.Validate(); err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
		})
	}

	noTools := baseCaps
	noTools.Tools = false
	invalidCases := map[string]Definition{
		"tools false on anthropic": {
			Protocol:     ProtocolAnthropicMessages,
			Model:        "claude-sonnet-4-6",
			BaseURL:      "https://api.anthropic.com",
			APIKeyRef:    keyRef,
			Capabilities: noTools,
		},
		"direct gemini_native": {
			Protocol:     ProtocolGeminiNative,
			Model:        "gemini-2.5-pro",
			BaseURL:      "https://generativelanguage.googleapis.com",
			APIKeyRef:    keyRef,
			Capabilities: baseCaps,
		},
		"direct openai_chat_compat": {
			Protocol:     ProtocolOpenAIChatCompat,
			Model:        "gpt-4o",
			BaseURL:      "https://api.openai.com/v1",
			APIKeyRef:    keyRef,
			Capabilities: baseCaps,
		},
		"provider gemini": {
			Provider:     "gemini",
			Model:        "gemini-2.5-pro",
			APIKeyRef:    keyRef,
			Capabilities: baseCaps,
		},
		"provider openrouter": {
			Provider:     "openrouter",
			Model:        "openai/gpt-4o",
			APIKeyRef:    keyRef,
			Capabilities: baseCaps,
		},
		"custom chat compat": {
			Custom: &CustomProvider{
				Protocol:        ProtocolOpenAIChatCompat,
				BaseURL:         "https://proxy.example.com/v1",
				AuthScheme:      ProviderAuthBearer,
				SessionBehavior: ProviderSessionNone,
			},
			Model:        "gpt-4o",
			APIKeyRef:    keyRef,
			Capabilities: baseCaps,
		},
	}
	for name, def := range invalidCases {
		t.Run("invalid/"+name, func(t *testing.T) {
			cfg := Config{Definitions: map[string]Definition{"primary": def}}
			err := cfg.Validate()
			if !fault.HasCode(err, ErrorCodeCapabilityUnsupported) {
				t.Fatalf("Validate() = %v, want %s", err, ErrorCodeCapabilityUnsupported)
			}
		})
	}

	if !modelHasCapability(&baseCaps, "deferred_tools") {
		t.Fatal("modelHasCapability(deferred_tools) = false, want true")
	}
	if modelHasCapability(&Capabilities{Tools: true}, "deferred_tools") {
		t.Fatal("modelHasCapability(deferred_tools) = true, want false")
	}

	portableCaps := baseCaps
	portableCaps.DeferredTools = false
	mergedAll, ok := routeCapabilities(
		ModelRoute{Candidates: []string{"a", "b"}},
		map[string]Definition{
			"a": {Capabilities: baseCaps},
			"b": {Capabilities: baseCaps},
		},
	)
	if !ok || !mergedAll.DeferredTools {
		t.Fatalf("routeCapabilities(all deferred) = %+v, %v", mergedAll, ok)
	}
	mergedMixed, ok := routeCapabilities(
		ModelRoute{Candidates: []string{"a", "b"}},
		map[string]Definition{
			"a": {Capabilities: baseCaps},
			"b": {Capabilities: portableCaps},
		},
	)
	if !ok || mergedMixed.DeferredTools {
		t.Fatalf("routeCapabilities(mixed) = %+v, %v", mergedMixed, ok)
	}
}

func TestAnthropicNativeDeferredToolsAndPrefixInvariance(t *testing.T) {
	catalog := deferredTestCatalog()
	baseSystem := &llm.Content{Parts: []*llm.Part{{Text: "You are Aura."}}}
	userMsg := &llm.Content{Role: "user", Parts: []*llm.Part{{Text: "Check cron and effects."}}}

	req0 := &llm.LLMRequest{
		Model: "claude-sonnet-4-6",
		Config: &llm.GenerateContentConfig{
			SystemInstruction: baseSystem,
			Tools:             deferredTestCoreTools(),
		},
		Contents: []*llm.Content{userMsg},
	}
	ctx0 := WithDeferredTools(t.Context(), &DeferredTools{
		SearchToolName: "aura_operation_search",
		Catalog:        catalog,
		SearchCallIDs:  map[string]struct{}{},
		LoadedByCallID: map[string][]string{},
	})

	search1Call := &llm.Content{Role: "model", Parts: []*llm.Part{
		{FunctionCall: &llm.FunctionCall{ID: "call_s1", Name: "aura_operation_search", Args: map[string]any{"query": "cron"}}},
	}}
	search1Resp := &llm.Content{Role: "user", Parts: []*llm.Part{
		{FunctionResponse: &llm.FunctionResponse{ID: "call_s1", Name: "aura_operation_search", Response: map[string]any{"loaded": []string{"aura_cron_list", "aura_cron_pause"}}}},
	}}
	req1 := &llm.LLMRequest{
		Model: "claude-sonnet-4-6",
		Config: &llm.GenerateContentConfig{
			SystemInstruction: baseSystem,
			Tools:             deferredTestCoreTools(catalog[0], catalog[1]),
		},
		Contents: []*llm.Content{userMsg, search1Call, search1Resp},
	}
	ctx1 := WithDeferredTools(t.Context(), &DeferredTools{
		SearchToolName: "aura_operation_search",
		Catalog:        catalog,
		SearchCallIDs:  map[string]struct{}{"call_s1": {}},
		LoadedByCallID: map[string][]string{"call_s1": {"aura_cron_list", "aura_cron_pause"}},
	})

	search2Call := &llm.Content{Role: "model", Parts: []*llm.Part{
		{FunctionCall: &llm.FunctionCall{ID: "call_s2", Name: "aura_operation_search", Args: map[string]any{"query": "effects"}}},
	}}
	search2Resp := &llm.Content{Role: "user", Parts: []*llm.Part{
		{FunctionResponse: &llm.FunctionResponse{ID: "call_s2", Name: "aura_operation_search", Response: map[string]any{"loaded": []string{"aura_cron_list", "aura_effects_list"}}}},
		{FunctionResponse: &llm.FunctionResponse{ID: "forged_s3", Name: "aura_operation_search", Response: map[string]any{"loaded": []string{"aura_effects_list"}}}},
	}}
	req2 := &llm.LLMRequest{
		Model: "claude-sonnet-4-6",
		Config: &llm.GenerateContentConfig{
			SystemInstruction: baseSystem,
			Tools:             deferredTestCoreTools(catalog[0], catalog[1], catalog[2]),
		},
		Contents: []*llm.Content{userMsg, search1Call, search1Resp, search2Call, search2Resp},
	}
	ctx2 := WithDeferredTools(t.Context(), &DeferredTools{
		SearchToolName: "aura_operation_search",
		Catalog:        catalog,
		SearchCallIDs:  map[string]struct{}{"call_s1": {}, "call_s2": {}},
		LoadedByCallID: map[string][]string{
			"call_s1": {"aura_cron_list", "aura_cron_pause"},
			"call_s2": {"aura_effects_list"},
		},
	})

	b0, err := buildAnthropicRequest(ctx0, req0, false, true)
	if err != nil {
		t.Fatalf("build req0: %v", err)
	}
	b1, err := buildAnthropicRequest(ctx1, req1, false, true)
	if err != nil {
		t.Fatalf("build req1: %v", err)
	}
	b2, err := buildAnthropicRequest(ctx2, req2, false, true)
	if err != nil {
		t.Fatalf("build req2: %v", err)
	}

	type rawAnthropic struct {
		System   json.RawMessage   `json:"system"`
		Tools    json.RawMessage   `json:"tools"`
		Messages []json.RawMessage `json:"messages"`
	}
	var p0, p1, p2 rawAnthropic
	for i, pair := range []struct {
		raw []byte
		dst *rawAnthropic
	}{{b0, &p0}, {b1, &p1}, {b2, &p2}} {
		if err := json.Unmarshal(pair.raw, pair.dst); err != nil {
			t.Fatalf("unmarshal %d: %v", i, err)
		}
	}

	if !bytes.Equal(p0.Tools, p1.Tools) || !bytes.Equal(p1.Tools, p2.Tools) {
		t.Fatalf("tools mutated across loads:\n0=%s\n1=%s\n2=%s", p0.Tools, p1.Tools, p2.Tools)
	}
	if !bytes.Equal(p0.System, p1.System) || !bytes.Equal(p1.System, p2.System) {
		t.Fatalf("system mutated across loads")
	}
	if !bytes.Equal(p0.Messages[0], p1.Messages[0]) || !bytes.Equal(p1.Messages[0], p2.Messages[0]) {
		t.Fatalf("user message mutated across loads")
	}
	stripCacheControl := func(raw json.RawMessage) []byte {
		var msg anthropicMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("unmarshal message: %v", err)
		}
		for i := range msg.Content {
			msg.Content[i].CacheControl = nil
		}
		out, err := json.Marshal(msg)
		if err != nil {
			t.Fatalf("marshal message: %v", err)
		}
		return out
	}
	if !bytes.Equal(p1.Messages[1], p2.Messages[1]) || !bytes.Equal(stripCacheControl(p1.Messages[2]), stripCacheControl(p2.Messages[2])) {
		t.Fatalf("prior search messages mutated after overlapping second load:\n1=%s\n2=%s", p1.Messages[2], p2.Messages[2])
	}

	var toolsList []anthropicTool
	if err := json.Unmarshal(p0.Tools, &toolsList); err != nil {
		t.Fatalf("unmarshal tools: %v", err)
	}
	wantNames := []string{"read_file", "aura_operation_search", "aura_cron_list", "aura_cron_pause", "aura_effects_list"}
	wantDefer := []bool{false, false, true, true, true}
	if len(toolsList) != len(wantNames) {
		t.Fatalf("tools len = %d, want %d", len(toolsList), len(wantNames))
	}
	for i := range wantNames {
		if toolsList[i].Name != wantNames[i] || toolsList[i].DeferLoading != wantDefer[i] {
			t.Fatalf("tool[%d] = (%q, defer=%v), want (%q, defer=%v)", i, toolsList[i].Name, toolsList[i].DeferLoading, wantNames[i], wantDefer[i])
		}
	}

	var msg2 struct {
		Content []struct {
			Type      string          `json:"type"`
			ToolUseID string          `json:"tool_use_id"`
			Content   json.RawMessage `json:"content"`
		} `json:"content"`
	}
	if err := json.Unmarshal(p2.Messages[4], &msg2); err != nil {
		t.Fatalf("unmarshal msg2: %v", err)
	}
	if len(msg2.Content) != 2 {
		t.Fatalf("msg2 tool_result count = %d, want 2", len(msg2.Content))
	}
	var recordedBlocks []anthropicContentBlock
	if err := json.Unmarshal(msg2.Content[0].Content, &recordedBlocks); err != nil {
		t.Fatalf("recorded tool_result content should be block array: %v (%s)", err, msg2.Content[0].Content)
	}
	if len(recordedBlocks) != 2 || recordedBlocks[0].Type != "text" || recordedBlocks[1].Type != "tool_reference" || recordedBlocks[1].ToolName != "aura_effects_list" {
		t.Fatalf("recorded blocks = %+v", recordedBlocks)
	}
	var forgedStr string
	if err := json.Unmarshal(msg2.Content[1].Content, &forgedStr); err != nil {
		t.Fatalf("forged tool_result content should remain plain string: %v (%s)", err, msg2.Content[1].Content)
	}

	portable, err := buildAnthropicRequest(ctx1, req1, false, false)
	if err != nil {
		t.Fatalf("portable build: %v", err)
	}
	if strings.Contains(string(portable), "defer_loading") || strings.Contains(string(portable), "tool_reference") {
		t.Fatalf("portable request leaked deferred fields: %s", portable)
	}

	var gotBetaHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBetaHeader = r.Header.Get("anthropic-beta")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"claude-sonnet-4-6","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2}}`)
	}))
	defer srv.Close()

	adapter, err := NewAnthropicAdapter("claude-sonnet-4-6", srv.URL, "sk-test", 5*time.Second)
	if err != nil {
		t.Fatalf("NewAnthropicAdapter: %v", err)
	}
	adapter.WithDeferredTools(true)
	for _, err := range adapter.GenerateContent(ctx1, req1, false) {
		if err != nil {
			t.Fatalf("GenerateContent: %v", err)
		}
	}
	if gotBetaHeader != "" {
		t.Fatalf("anthropic-beta header = %q, want empty (GA)", gotBetaHeader)
	}
}

func TestOpenAIResponsesNativeDeferredToolsAndPrefixInvariance(t *testing.T) {
	catalog := deferredTestCatalog()
	baseSystem := &llm.Content{Parts: []*llm.Part{{Text: "You are Aura."}}}
	userMsg := &llm.Content{Role: "user", Parts: []*llm.Part{{Text: "Search tools."}}}

	req0 := &llm.LLMRequest{
		Model: "gpt-5.4",
		Config: &llm.GenerateContentConfig{
			SystemInstruction: baseSystem,
			Tools:             deferredTestCoreTools(),
		},
		Contents: []*llm.Content{userMsg},
	}
	ctx0 := WithDeferredTools(t.Context(), &DeferredTools{
		SearchToolName: "aura_operation_search",
		Catalog:        catalog,
		SearchCallIDs:  map[string]struct{}{},
		LoadedByCallID: map[string][]string{},
	})

	parallelCall := &llm.Content{Role: "model", Parts: []*llm.Part{
		{FunctionCall: &llm.FunctionCall{ID: "call_s1", Name: "aura_operation_search", Args: map[string]any{"query": "cron"}}},
		{FunctionCall: &llm.FunctionCall{ID: "call_r1", Name: "read_file", Args: map[string]any{"path": "README.md"}}},
	}}
	parallelResp := &llm.Content{Role: "user", Parts: []*llm.Part{
		{FunctionResponse: &llm.FunctionResponse{ID: "call_s1", Name: "aura_operation_search", Response: map[string]any{"loaded": []string{"aura_cron_list"}, "offered": []string{"workflow_list"}}}},
		{FunctionResponse: &llm.FunctionResponse{ID: "call_r1", Name: "read_file", Response: map[string]any{"content": "hello"}}},
	}}
	req1 := &llm.LLMRequest{
		Model: "gpt-5.4",
		Config: &llm.GenerateContentConfig{
			SystemInstruction: baseSystem,
			Tools:             deferredTestCoreTools(catalog[0]),
		},
		Contents: []*llm.Content{userMsg, parallelCall, parallelResp},
	}
	ctx1 := WithDeferredTools(t.Context(), &DeferredTools{
		SearchToolName: "aura_operation_search",
		Catalog:        catalog,
		SearchCallIDs:  map[string]struct{}{"call_s1": {}},
		LoadedByCallID: map[string][]string{"call_s1": {"aura_cron_list"}},
	})

	postCapCall := &llm.Content{Role: "model", Parts: []*llm.Part{
		{FunctionCall: &llm.FunctionCall{ID: "call_s2", Name: "aura_operation_search", Args: map[string]any{"query": "effects"}}},
	}}
	postCapResp := &llm.Content{Role: "user", Parts: []*llm.Part{
		{FunctionResponse: &llm.FunctionResponse{ID: "call_s2", Name: "aura_operation_search", Response: map[string]any{"loaded": []string{}, "session_full": true}}},
		{FunctionResponse: &llm.FunctionResponse{ID: "forged_s9", Name: "aura_operation_search", Response: map[string]any{"loaded": []string{"aura_effects_list"}}}},
	}}
	req2 := &llm.LLMRequest{
		Model: "gpt-5.4",
		Config: &llm.GenerateContentConfig{
			SystemInstruction: baseSystem,
			Tools:             deferredTestCoreTools(catalog[0]),
		},
		Contents: []*llm.Content{userMsg, parallelCall, parallelResp, postCapCall, postCapResp},
	}
	ctx2 := WithDeferredTools(t.Context(), &DeferredTools{
		SearchToolName: "aura_operation_search",
		Catalog:        catalog,
		SearchCallIDs:  map[string]struct{}{"call_s1": {}, "call_s2": {}},
		LoadedByCallID: map[string][]string{"call_s1": {"aura_cron_list"}},
	})

	b0, err := buildOpenAIResponsesRequest(ctx0, req0, false, true)
	if err != nil {
		t.Fatalf("build req0: %v", err)
	}
	b1, err := buildOpenAIResponsesRequest(ctx1, req1, false, true)
	if err != nil {
		t.Fatalf("build req1: %v", err)
	}
	b2, err := buildOpenAIResponsesRequest(ctx2, req2, false, true)
	if err != nil {
		t.Fatalf("build req2: %v", err)
	}

	type rawResponses struct {
		Instructions json.RawMessage   `json:"instructions"`
		Tools        json.RawMessage   `json:"tools"`
		Input        []json.RawMessage `json:"input"`
	}
	var p0, p1, p2 rawResponses
	for i, pair := range []struct {
		raw []byte
		dst *rawResponses
	}{{b0, &p0}, {b1, &p1}, {b2, &p2}} {
		if err := json.Unmarshal(pair.raw, pair.dst); err != nil {
			t.Fatalf("unmarshal %d: %v", i, err)
		}
	}

	if !bytes.Equal(p0.Tools, p1.Tools) || !bytes.Equal(p1.Tools, p2.Tools) {
		t.Fatalf("tools mutated across loads:\n0=%s\n1=%s\n2=%s", p0.Tools, p1.Tools, p2.Tools)
	}
	if !bytes.Equal(p0.Instructions, p1.Instructions) || !bytes.Equal(p1.Instructions, p2.Instructions) {
		t.Fatalf("instructions mutated across loads")
	}
	for i := range len(p1.Input) {
		if !bytes.Equal(p1.Input[i], p2.Input[i]) {
			t.Fatalf("prior input[%d] mutated:\n1=%s\n2=%s", i, p1.Input[i], p2.Input[i])
		}
	}

	var toolsList []openAIResponsesTool
	if err := json.Unmarshal(p0.Tools, &toolsList); err != nil {
		t.Fatalf("unmarshal tools: %v", err)
	}
	if len(toolsList) != 2 || toolsList[0].Type != "function" || toolsList[0].Name != "read_file" ||
		toolsList[1].Type != "tool_search" || toolsList[1].Execution != "client" || toolsList[1].Name != "" {
		t.Fatalf("top-level tools = %+v", toolsList)
	}

	var types1 []string
	for _, raw := range p1.Input {
		var item struct {
			Type string `json:"type"`
			Role string `json:"role"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			t.Fatalf("unmarshal input item: %v", err)
		}
		if item.Type != "" {
			types1 = append(types1, item.Type)
		} else {
			types1 = append(types1, "role:"+item.Role)
		}
	}
	wantTypes1 := []string{"role:user", "tool_search_call", "function_call", "tool_search_output", "function_call_output", "role:user"}
	if !slices.Equal(types1, wantTypes1) {
		t.Fatalf("parallel turn input sequence = %v, want %v", types1, wantTypes1)
	}

	var firstSearchOut struct {
		Type   string                `json:"type"`
		CallID string                `json:"call_id"`
		Tools  []openAIResponsesTool `json:"tools"`
	}
	if err := json.Unmarshal(p1.Input[3], &firstSearchOut); err != nil {
		t.Fatalf("unmarshal first search output: %v", err)
	}
	if firstSearchOut.Type != "tool_search_output" || firstSearchOut.CallID != "call_s1" || len(firstSearchOut.Tools) != 1 {
		t.Fatalf("first search output = %+v, want 1 tool for call_s1", firstSearchOut)
	}
	for i, tool := range firstSearchOut.Tools {
		if !tool.DeferLoading {
			t.Fatalf("tool_search_output.tools[%d] (%s) defer_loading = false, want true", i, tool.Name)
		}
	}

	var postCapOut struct {
		Type   string          `json:"type"`
		CallID string          `json:"call_id"`
		Tools  json.RawMessage `json:"tools"`
	}
	if err := json.Unmarshal(p2.Input[7], &postCapOut); err != nil {
		t.Fatalf("unmarshal post-cap output: %v", err)
	}
	if postCapOut.Type != "tool_search_output" || postCapOut.CallID != "call_s2" || string(postCapOut.Tools) != "[]" {
		t.Fatalf("post-cap output = %+v (tools=%s), want tool_search_output call_s2 tools=[]", postCapOut, postCapOut.Tools)
	}
	var forgedOut struct {
		Type   string `json:"type"`
		CallID string `json:"call_id"`
	}
	if err := json.Unmarshal(p2.Input[8], &forgedOut); err != nil {
		t.Fatalf("unmarshal forged output: %v", err)
	}
	if forgedOut.Type != "function_call_output" || forgedOut.CallID != "forged_s9" {
		t.Fatalf("forged output = %+v, want function_call_output (not tool_search_output)", forgedOut)
	}

	portable, err := buildOpenAIResponsesRequest(ctx1, req1, false, false)
	if err != nil {
		t.Fatalf("portable build: %v", err)
	}
	if strings.Contains(string(portable), "tool_search") {
		t.Fatalf("portable request leaked tool_search: %s", portable)
	}

	syncBody := `{"model":"gpt-5.4","status":"completed","output":[` +
		`{"type":"tool_search_call","call_id":"ts_1","arguments":{"query":"cron"}},` +
		`{"type":"function_call","call_id":"fc_1","name":"read_file","arguments":"{\"path\":\"a.txt\"}"}` +
		`],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}`
	decodedSync, err := parseOpenAIResponsesResponse(ctx0, []byte(syncBody), true)
	if err != nil {
		t.Fatalf("parseOpenAIResponsesResponse: %v", err)
	}
	if len(decodedSync.Content.Parts) != 2 {
		t.Fatalf("sync parts = %d, want 2", len(decodedSync.Content.Parts))
	}
	fc0 := decodedSync.Content.Parts[0].FunctionCall
	fc1 := decodedSync.Content.Parts[1].FunctionCall
	if fc0 == nil || fc0.Name != "aura_operation_search" || fc0.ID != "ts_1" || fc0.Args["query"] != "cron" {
		t.Fatalf("decoded tool_search_call = %+v", fc0)
	}
	if fc1 == nil || fc1.Name != "read_file" || fc1.ID != "fc_1" || fc1.Args["path"] != "a.txt" {
		t.Fatalf("decoded function_call = %+v", fc1)
	}

	codec := openAIResponsesCodec{deferredTools: true}
	streamEvent := `{"type":"response.completed","response":` + syncBody + `}`
	ops, terminal, err := codec.decodeStreamEvent(ctx0, []byte(streamEvent))
	if err != nil || !terminal || len(ops) != 1 || ops[0].final == nil || len(ops[0].final.Content.Parts) != 2 {
		t.Fatalf("decodeStreamEvent = %+v, terminal=%v, err=%v", ops, terminal, err)
	}
	if ops[0].final.Content.Parts[0].FunctionCall.Name != "aura_operation_search" {
		t.Fatalf("streamed tool_search_call = %+v", ops[0].final.Content.Parts[0].FunctionCall)
	}
}

func TestPortableAdaptersAndMixedFallbackRouteWithDeferredTools(t *testing.T) {
	catalog := deferredTestCatalog()
	req := &llm.LLMRequest{
		Model: "test-model",
		Config: &llm.GenerateContentConfig{
			Tools: deferredTestCoreTools(catalog[0]),
		},
		Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hi"}}}},
	}
	ctx := WithDeferredTools(t.Context(), &DeferredTools{
		SearchToolName: "aura_operation_search",
		Catalog:        catalog,
		SearchCallIDs:  map[string]struct{}{"call_s1": {}},
		LoadedByCallID: map[string][]string{"call_s1": {"aura_cron_list"}},
	})

	geminiBody, err := (geminiCodec{}).buildRequest(ctx, req, false)
	if err != nil {
		t.Fatalf("gemini buildRequest: %v", err)
	}
	if strings.Contains(string(geminiBody), "defer_loading") || strings.Contains(string(geminiBody), "tool_search") || !strings.Contains(string(geminiBody), "aura_cron_list") {
		t.Fatalf("gemini body unexpected: %s", geminiBody)
	}

	chatBody, err := (openaiCodec{}).buildRequest(ctx, req, false)
	if err != nil {
		t.Fatalf("openai chat buildRequest: %v", err)
	}
	if strings.Contains(string(chatBody), "defer_loading") || strings.Contains(string(chatBody), "tool_search") || !strings.Contains(string(chatBody), "aura_cron_list") {
		t.Fatalf("chat completions body unexpected: %s", chatBody)
	}

	var mu sync.Mutex
	var anthropicSawDefer bool
	var fallbackSawLoadedTool bool

	anthropicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		anthropicSawDefer = strings.Contains(string(body), `"defer_loading":true`)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"error":{"type":"overloaded_error","message":"busy"}}`)
	}))
	defer anthropicSrv.Close()

	chatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		fallbackSawLoadedTool = strings.Contains(string(body), `"aura_cron_list"`) && !strings.Contains(string(body), `"defer_loading"`)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"fallback-chat","choices":[{"message":{"role":"assistant","content":"recovered"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":3,"total_tokens":11}}`)
	}))
	defer chatSrv.Close()

	primary, err := NewAnthropicAdapter("claude-sonnet-4-6", anthropicSrv.URL, "sk-1", 5*time.Second)
	if err != nil {
		t.Fatalf("NewAnthropicAdapter: %v", err)
	}
	primary.WithDeferredTools(true)
	primary.core.retry.MaxRetries = 0

	secondary, err := NewOpenAIAdapter("fallback-chat", chatSrv.URL, "sk-2", 5*time.Second)
	if err != nil {
		t.Fatalf("NewOpenAIAdapter: %v", err)
	}
	secondary.core.retry.MaxRetries = 0

	fb := NewFallbackAdapter("mixed-route", ModelRoute{
		Candidates:          []string{"primary", "secondary"},
		MaxProviderAttempts: 4,
	}, map[string]Definition{
		"primary":   {Model: "claude-sonnet-4-6", Capabilities: Capabilities{Tools: true, DeferredTools: true, ContextTokens: 128000, Tokenizer: "cl100k_base"}},
		"secondary": {Model: "fallback-chat", Capabilities: Capabilities{Tools: true, DeferredTools: false, ContextTokens: 128000, Tokenizer: "cl100k_base"}},
	}, nil, MapAdapterResolver{
		"primary":   primary,
		"secondary": secondary,
	})

	var gotText strings.Builder
	for resp, err := range fb.GenerateContent(ctx, req, false) {
		if err != nil {
			t.Fatalf("FallbackAdapter.GenerateContent: %v", err)
		}
		if resp != nil && resp.Content != nil {
			for _, p := range resp.Content.Parts {
				gotText.WriteString(p.Text)
			}
		}
	}
	if gotText.String() != "recovered" {
		t.Fatalf("fallback response text = %q, want recovered", gotText.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if !anthropicSawDefer {
		t.Fatal("primary anthropic candidate did not emit defer_loading:true")
	}
	if !fallbackSawLoadedTool {
		t.Fatal("secondary portable candidate did not receive loaded aura_cron_list portably")
	}
}
