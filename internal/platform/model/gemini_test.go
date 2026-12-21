package model

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/anggasct/aura/internal/platform/llm"
)

func TestGeminiCachedContentOmitsSystemAndTools(t *testing.T) {
	req := &llm.LLMRequest{
		Model: "gemini-2.5-pro",
		Config: &llm.GenerateContentConfig{
			CachedContent:     "cachedContents/abc123",
			SystemInstruction: llm.NewContentFromText("system prompt", llm.RoleUser),
			Tools: []*llm.Tool{{
				FunctionDeclarations: []*llm.FunctionDeclaration{{Name: "lookup", Description: "lookup"}},
			}},
		},
		Contents: []*llm.Content{{Role: "user", Parts: []*llm.Part{{Text: "hello"}}}},
	}
	raw, err := buildGeminiRequest(req)
	if err != nil {
		t.Fatalf("buildGeminiRequest: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if body["cachedContent"] != "cachedContents/abc123" {
		t.Fatalf("cachedContent = %v, want cachedContents/abc123", body["cachedContent"])
	}
	if _, hasSys := body["systemInstruction"]; hasSys {
		t.Fatalf("systemInstruction must be omitted when cachedContent is set: %s", raw)
	}
	if _, hasTools := body["tools"]; hasTools {
		t.Fatalf("tools must be omitted when cachedContent is set: %s", raw)
	}
}

func TestGeminiThoughtSignatureAndDisjointUsageRoundTrip(t *testing.T) {
	thoughtSig := []byte("gemini-thought-sig-bytes")
	callSig := []byte("gemini-call-sig-bytes")
	thoughtSigB64 := base64.StdEncoding.EncodeToString(thoughtSig)
	callSigB64 := base64.StdEncoding.EncodeToString(callSig)

	nonStreamJSON := `{
		"modelVersion":"gemini-2.5-pro",
		"candidates":[{
			"content":{
				"role":"model",
				"parts":[
					{"text":"reasoning trace","thought":true,"thoughtSignature":"` + thoughtSigB64 + `"},
					{"functionCall":{"name":"get_weather","args":{"city":"Tokyo"}},"thoughtSignature":"` + callSigB64 + `"}
				]
			},
			"finishReason":"STOP"
		}],
		"usageMetadata":{
			"promptTokenCount":1000,
			"cachedContentTokenCount":700,
			"candidatesTokenCount":80,
			"thoughtsTokenCount":120,
			"totalTokenCount":1200
		}
	}`

	resp, err := parseGeminiResponse([]byte(nonStreamJSON))
	if err != nil {
		t.Fatalf("parseGeminiResponse: %v", err)
	}
	if len(resp.Content.Parts) != 2 {
		t.Fatalf("parts = %d, want 2", len(resp.Content.Parts))
	}
	if !resp.Content.Parts[0].Thought || resp.Content.Parts[0].Text != "reasoning trace" || !bytes.Equal(resp.Content.Parts[0].ThoughtSignature, thoughtSig) {
		t.Fatalf("part[0] = %+v", resp.Content.Parts[0])
	}
	if resp.Content.Parts[1].FunctionCall == nil || !bytes.Equal(resp.Content.Parts[1].ThoughtSignature, callSig) {
		t.Fatalf("part[1] = %+v", resp.Content.Parts[1])
	}
	if resp.UsageMetadata == nil ||
		resp.UsageMetadata.PromptTokenCount != 300 ||
		resp.UsageMetadata.CachedContentTokenCount != 700 ||
		resp.UsageMetadata.CandidatesTokenCount != 80 ||
		resp.UsageMetadata.ThoughtsTokenCount != 120 ||
		resp.UsageMetadata.TotalTokenCount != 1200 {
		t.Fatalf("usage = %+v", resp.UsageMetadata)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"modelVersion\":\"gemini-2.5-pro\",\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"reasoning trace\",\"thought\":true,\"thoughtSignature\":\""+thoughtSigB64+"\"}]}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"modelVersion\":\"gemini-2.5-pro\",\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"functionCall\":{\"name\":\"get_weather\",\"args\":{\"city\":\"Tokyo\"}},\"thoughtSignature\":\""+callSigB64+"\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":1000,\"cachedContentTokenCount\":700,\"candidatesTokenCount\":80,\"thoughtsTokenCount\":120,\"totalTokenCount\":1200}}\n\n")
	}))
	defer srv.Close()

	adapter, err := NewGeminiAdapter("gemini-2.5-pro", srv.URL, "k", 0)
	if err != nil {
		t.Fatalf("NewGeminiAdapter: %v", err)
	}
	streamed, err := collect(adapter.GenerateContent(t.Context(), sampleRequest("weather"), true))
	if err != nil {
		t.Fatalf("streaming GenerateContent: %v", err)
	}
	final := streamed[len(streamed)-1]
	if len(final.Content.Parts) != 2 {
		t.Fatalf("streamed parts = %d, want 2", len(final.Content.Parts))
	}
	if !final.Content.Parts[0].Thought || !bytes.Equal(final.Content.Parts[0].ThoughtSignature, thoughtSig) {
		t.Fatalf("streamed part[0] = %+v", final.Content.Parts[0])
	}
	if final.Content.Parts[1].FunctionCall == nil || !bytes.Equal(final.Content.Parts[1].ThoughtSignature, callSig) {
		t.Fatalf("streamed part[1] = %+v", final.Content.Parts[1])
	}
	if final.UsageMetadata == nil ||
		final.UsageMetadata.PromptTokenCount != 300 ||
		final.UsageMetadata.CachedContentTokenCount != 700 ||
		final.UsageMetadata.CandidatesTokenCount != 80 ||
		final.UsageMetadata.ThoughtsTokenCount != 120 ||
		final.UsageMetadata.TotalTokenCount != 1200 {
		t.Fatalf("streamed usage = %+v", final.UsageMetadata)
	}

	nextReq := &llm.LLMRequest{
		Model: "gemini-2.5-pro",
		Contents: []*llm.Content{
			{Role: "user", Parts: []*llm.Part{{Text: "weather"}}},
			final.Content,
			{Role: "user", Parts: []*llm.Part{{FunctionResponse: &llm.FunctionResponse{Name: "get_weather", Response: map[string]any{"temp": 22}}}}},
		},
	}
	encoded, err := buildGeminiRequest(nextReq)
	if err != nil {
		t.Fatalf("buildGeminiRequest roundtrip: %v", err)
	}
	var wire geminiRequest
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatalf("unmarshal wire: %v", err)
	}
	modelParts := wire.Contents[1].Parts
	if len(modelParts) != 2 {
		t.Fatalf("wire model parts = %d, want 2", len(modelParts))
	}
	if !modelParts[0].Thought || modelParts[0].ThoughtSignature != thoughtSigB64 {
		t.Fatalf("wire part[0] = %+v", modelParts[0])
	}
	if modelParts[1].FunctionCall == nil || modelParts[1].ThoughtSignature != callSigB64 {
		t.Fatalf("wire part[1] = %+v", modelParts[1])
	}
}

func TestGeminiStreamingFullCacheHitReplacesSnapshotUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"modelVersion\":\"gemini-2.5-pro\",\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hel\"}]}}],\"usageMetadata\":{\"promptTokenCount\":1000,\"cachedContentTokenCount\":0,\"candidatesTokenCount\":10,\"totalTokenCount\":1010}}\n\n")
		_, _ = io.WriteString(w, "data: {\"modelVersion\":\"gemini-2.5-pro\",\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"lo\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":1000,\"cachedContentTokenCount\":1000,\"candidatesTokenCount\":40,\"totalTokenCount\":1040}}\n\n")
	}))
	defer srv.Close()

	adapter, err := NewGeminiAdapter("gemini-2.5-pro", srv.URL, "k", 0)
	if err != nil {
		t.Fatalf("NewGeminiAdapter: %v", err)
	}
	streamed, err := collect(adapter.GenerateContent(t.Context(), sampleRequest("cached"), true))
	if err != nil {
		t.Fatalf("GenerateContent: %v", err)
	}
	final := streamed[len(streamed)-1]
	if final.UsageMetadata == nil ||
		final.UsageMetadata.PromptTokenCount != 0 ||
		final.UsageMetadata.CachedContentTokenCount != 1000 ||
		final.UsageMetadata.CandidatesTokenCount != 40 ||
		final.UsageMetadata.TotalTokenCount != 1040 {
		t.Fatalf("usage = %+v, want uncached=0 cached=1000 candidates=40 total=1040", final.UsageMetadata)
	}
}

func TestGemini_CoalescesConsecutiveSameRoleContents(t *testing.T) {
	t.Parallel()

	req := &llm.LLMRequest{
		Model: "gemini-2.5-pro",
		Contents: []*llm.Content{
			llm.NewContentFromText("turn 1", llm.RoleUser),
			llm.NewContentFromText("reply part 1", llm.RoleModel),
			llm.NewContentFromText("reply part 2", llm.RoleModel),
			llm.NewContentFromText("ephemeral recall", llm.RoleUser),
			llm.NewContentFromText("budget notice", llm.RoleUser),
			llm.NewContentFromText("turn 2", llm.RoleUser),
			{Role: llm.RoleModel, Parts: []*llm.Part{{FunctionCall: &llm.FunctionCall{Name: "lookup", Args: map[string]any{"q": "x"}}}}},
			{Role: llm.RoleUser, Parts: []*llm.Part{{FunctionResponse: &llm.FunctionResponse{Name: "lookup", Response: map[string]any{"ok": true}}}}},
			llm.NewContentFromText("steer instruction", llm.RoleUser),
		},
	}

	raw, err := buildGeminiRequest(req)
	if err != nil {
		t.Fatalf("buildGeminiRequest: %v", err)
	}
	var wire geminiRequest
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if len(wire.Contents) != 5 {
		t.Fatalf("contents len = %d, want 5 alternating entries: %+v", len(wire.Contents), wire.Contents)
	}
	wantRoles := []string{"user", "model", "user", "model", "user"}
	for i, wantRole := range wantRoles {
		if wire.Contents[i].Role != wantRole {
			t.Fatalf("contents[%d].Role = %q, want %q", i, wire.Contents[i].Role, wantRole)
		}
	}
	if len(wire.Contents[1].Parts) != 2 || wire.Contents[1].Parts[0].Text != "reply part 1" || wire.Contents[1].Parts[1].Text != "reply part 2" {
		t.Fatalf("merged model parts = %+v", wire.Contents[1].Parts)
	}
	if len(wire.Contents[2].Parts) != 3 || wire.Contents[2].Parts[0].Text != "ephemeral recall" || wire.Contents[2].Parts[1].Text != "budget notice" || wire.Contents[2].Parts[2].Text != "turn 2" {
		t.Fatalf("merged user parts = %+v", wire.Contents[2].Parts)
	}
	if len(wire.Contents[4].Parts) != 2 || wire.Contents[4].Parts[0].FunctionResponse == nil || wire.Contents[4].Parts[1].Text != "steer instruction" {
		t.Fatalf("merged tool_result + steer parts = %+v", wire.Contents[4].Parts)
	}
}
