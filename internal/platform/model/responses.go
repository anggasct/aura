package model

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
)

const openAIResponsesDefaultBaseURL = "https://api.openai.com/v1"

type openAIResponsesCodec struct {
	detail           string
	deferredTools    bool
	structuredOutput bool
	reasoning        bool
	promptCaching    *bool
	providerName     string
	baseURL          string
	capSet           bool
}

func (c openAIResponsesCodec) supportsStructuredOutput() bool {
	return !c.capSet || c.structuredOutput
}

func (c openAIResponsesCodec) supportsReasoning() bool {
	return !c.capSet || c.reasoning
}

func (c openAIResponsesCodec) supportsPromptCaching() bool {
	return PromptCachingEnabled(ProtocolOpenAIResponses, c.providerName, c.baseURL, c.promptCaching)
}

func (c openAIResponsesCodec) protocol() string { return "openai_responses" }

func (openAIResponsesCodec) endpoint(baseURL string, _ *llm.LLMRequest, _ bool) string {
	return EndpointURL(baseURL, "/responses")
}

func (c openAIResponsesCodec) buildRequest(ctx context.Context, req *llm.LLMRequest, stream bool) ([]byte, error) {
	return buildOpenAIResponsesRequest(ctx, req, stream, c.deferredTools, c.supportsStructuredOutput(), c.supportsReasoning(), c.supportsPromptCaching())
}

func (c openAIResponsesCodec) decodeResponse(ctx context.Context, body []byte) (*llm.LLMResponse, error) {
	return parseOpenAIResponsesResponse(ctx, body, c.deferredTools)
}

func (openAIResponsesCodec) setAuthHeaders(req *http.Request, apiKey string) {
	req.Header.Set("Authorization", "Bearer "+apiKey)
}

func (c openAIResponsesCodec) decodeStreamEvent(ctx context.Context, data []byte) ([]streamOp, bool, error) {
	var event responsesStreamEvent
	if err := json.Unmarshal(data, &event); err != nil {
		return nil, false, fmt.Errorf("model: failed to parse openai responses stream event: %w", err)
	}
	switch event.Type {
	case "response.output_text.delta":
		if event.Delta == "" {
			return nil, false, nil
		}
		return []streamOp{{kind: opText, text: event.Delta}}, false, nil
	case "response.completed", "response.incomplete":
		if event.Response == nil {
			return nil, false, nil
		}
		response, err := parseOpenAIResponsesValue(ctx, *event.Response, c.deferredTools)
		if err != nil {
			return nil, false, err
		}
		return []streamOp{{kind: opDone, final: response}}, true, nil
	}
	return nil, false, nil
}

type OpenAIResponsesAdapter struct {
	core *coreClient
}

func NewOpenAIResponsesAdapter(name, baseURL, apiKey string, timeout time.Duration) (*OpenAIResponsesAdapter, error) {
	if baseURL != "" {
		if err := egress.ValidateBaseURL(baseURL); err != nil {
			return nil, fmt.Errorf("model: invalid base_url: %w", err)
		}
	}
	return newOpenAIResponsesAdapter(nil, name, baseURL, apiKey, timeout, defaultStreamingIdleTimeout), nil
}

func newOpenAIResponsesAdapter(logger *slog.Logger, name, baseURL, apiKey string, timeout, idleTimeout time.Duration, wire ...visionWiring) *OpenAIResponsesAdapter {
	if baseURL == "" {
		baseURL = openAIResponsesDefaultBaseURL
	} else {
		baseURL = NormalizeBaseURL(ProtocolOpenAIResponses, baseURL)
	}
	var vw visionWiring
	if len(wire) > 0 {
		vw = wire[0]
	}
	return &OpenAIResponsesAdapter{core: newCoreClient(logger, name, baseURL, apiKey, timeout, idleTimeout, openAIResponsesCodec{detail: vw.detail, baseURL: baseURL}).withVision(vw)}
}

func (a *OpenAIResponsesAdapter) Name() string { return a.core.name }

func (a *OpenAIResponsesAdapter) withProvider(resolved *ResolvedDefinition) *OpenAIResponsesAdapter {
	a.core.withProvider(resolved)
	if codec, ok := a.core.codec.(openAIResponsesCodec); ok {
		codec.providerName = resolved.ProviderName
		if resolved.BaseURL != "" {
			codec.baseURL = resolved.BaseURL
		}
		a.core.codec = codec
	}
	return a
}

func (a *OpenAIResponsesAdapter) withStreaming(supported bool) *OpenAIResponsesAdapter {
	a.core.withStreaming(supported)
	return a
}

func (a *OpenAIResponsesAdapter) WithDeferredTools(enabled bool) *OpenAIResponsesAdapter {
	return a.withDeferredTools(enabled)
}

func (a *OpenAIResponsesAdapter) withDeferredTools(enabled bool) *OpenAIResponsesAdapter {
	if codec, ok := a.core.codec.(openAIResponsesCodec); ok {
		codec.deferredTools = enabled
		a.core.codec = codec
	}
	return a
}

func (a *OpenAIResponsesAdapter) withCapabilities(caps *Capabilities) *OpenAIResponsesAdapter {
	a.core.withCapabilities(caps)
	if caps != nil {
		if codec, ok := a.core.codec.(openAIResponsesCodec); ok {
			codec.structuredOutput = caps.StructuredOutput
			codec.reasoning = caps.Reasoning
			codec.promptCaching = caps.PromptCaching
			codec.capSet = true
			a.core.codec = codec
		}
	}
	return a
}

func (a *OpenAIResponsesAdapter) GenerateContent(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	return a.core.GenerateContent(ctx, req, stream)
}

type openAIResponsesTextFormat struct {
	Format map[string]any `json:"format,omitempty"`
}

type openAIResponsesReasoning struct {
	Effort string `json:"effort,omitempty"`
}

type openAIResponsesReasoningSummary struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type openAIResponsesRequest struct {
	Model           string                     `json:"model"`
	Instructions    string                     `json:"instructions,omitempty"`
	Input           []openAIResponsesInput     `json:"input,omitempty"`
	Stream          bool                       `json:"stream,omitempty"`
	Tools           []openAIResponsesTool      `json:"tools,omitempty"`
	MaxOutputTokens int32                      `json:"max_output_tokens,omitempty"`
	Temperature     *float32                   `json:"temperature,omitempty"`
	TopP            *float32                   `json:"top_p,omitempty"`
	Stop            []string                   `json:"stop,omitempty"`
	Text            *openAIResponsesTextFormat `json:"text,omitempty"`
	Reasoning       *openAIResponsesReasoning  `json:"reasoning,omitempty"`
	Include         []string                   `json:"include,omitempty"`
	PromptCacheKey  string                     `json:"prompt_cache_key,omitempty"`
}

type openAIResponsesInput struct {
	ID               string                             `json:"id,omitempty"`
	Type             string                             `json:"type,omitempty"`
	Role             string                             `json:"role,omitempty"`
	Content          []openAIResponsesContent           `json:"content,omitempty"`
	CallID           string                             `json:"call_id,omitempty"`
	Name             string                             `json:"name,omitempty"`
	Execution        string                             `json:"execution,omitempty"`
	Status           string                             `json:"status,omitempty"`
	Arguments        any                                `json:"arguments,omitempty"`
	Output           string                             `json:"output,omitempty"`
	Tools            *[]openAIResponsesTool             `json:"tools,omitempty"`
	EncryptedContent string                             `json:"encrypted_content,omitempty"`
	Summary          *[]openAIResponsesReasoningSummary `json:"summary,omitempty"`
}

type openAIResponsesContent struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
}

type openAIResponsesTool struct {
	Type         string          `json:"type"`
	Execution    string          `json:"execution,omitempty"`
	Name         string          `json:"name,omitempty"`
	Description  string          `json:"description,omitempty"`
	Parameters   json.RawMessage `json:"parameters,omitempty"`
	DeferLoading bool            `json:"defer_loading,omitempty"`
}

func buildOpenAIResponsesRequest(ctx context.Context, req *llm.LLMRequest, stream, deferredEnabled bool, capFlags ...bool) ([]byte, error) {
	structuredOutput := true
	reasoning := true
	promptCaching := false
	if len(capFlags) > 0 {
		structuredOutput = capFlags[0]
	}
	if len(capFlags) > 1 {
		reasoning = capFlags[1]
	}
	if len(capFlags) > 2 {
		promptCaching = capFlags[2]
	}
	deferred, catalog := activeDeferredTools(ctx, req, deferredEnabled)
	body := openAIResponsesRequest{Model: req.Model, Stream: stream}
	if req.Config != nil {
		body.MaxOutputTokens = req.Config.MaxOutputTokens
		body.Temperature = req.Config.Temperature
		body.TopP = req.Config.TopP
		body.Stop = req.Config.StopSequences
		if promptCaching && req.Config.PromptCacheKey != "" {
			body.PromptCacheKey = req.Config.PromptCacheKey
		}
		if structuredOutput {
			if req.Config.ResponseJsonSchema != nil {
				body.Text = &openAIResponsesTextFormat{
					Format: map[string]any{
						"type":   "json_schema",
						"name":   "structured_output",
						"strict": true,
						"schema": req.Config.ResponseJsonSchema,
					},
				}
			} else if strings.EqualFold(req.Config.ResponseMIMEType, "application/json") && requestMentionsJSON(req) {
				body.Text = &openAIResponsesTextFormat{
					Format: map[string]any{"type": "json_object"},
				}
			}
		}
		if reasoning && req.Config.ThinkingConfig != nil {
			tc := req.Config.ThinkingConfig
			if !strings.EqualFold(strings.TrimSpace(tc.ThinkingLevel), string(EffortOff)) {
				effort := normalizedReasoningEffort(tc)
				if effort == "" && !tc.IncludeThoughts && tc.ThinkingBudget != nil && *tc.ThinkingBudget == 0 {
					effort = "low"
				}
				if effort != "" {
					body.Reasoning = &openAIResponsesReasoning{Effort: effort}
					body.Include = []string{"reasoning.encrypted_content"}
				}
			}
		}
		if req.Config.SystemInstruction != nil {
			body.Instructions = contentText(req.Config.SystemInstruction)
		}
		for _, tool := range req.Config.Tools {
			if tool == nil {
				continue
			}
			for _, declaration := range tool.FunctionDeclarations {
				if declaration == nil {
					continue
				}
				if deferred != nil {
					if declaration.Name == deferred.SearchToolName {
						params, err := toolParams(declaration)
						if err != nil {
							return nil, err
						}
						body.Tools = append(body.Tools, openAIResponsesTool{
							Type:        "tool_search",
							Execution:   "client",
							Description: declaration.Description,
							Parameters:  params,
						})
						continue
					}
					if _, inCatalog := catalog[declaration.Name]; inCatalog {
						continue
					}
				}
				params, err := toolParams(declaration)
				if err != nil {
					return nil, err
				}
				body.Tools = append(body.Tools, openAIResponsesTool{
					Type:        "function",
					Name:        declaration.Name,
					Description: declaration.Description,
					Parameters:  params,
				})
			}
		}
	}
	for _, content := range req.Contents {
		inputs, err := contentToOpenAIResponsesInput(content, deferred, catalog)
		if err != nil {
			return nil, err
		}
		body.Input = append(body.Input, inputs...)
	}
	return json.Marshal(body)
}

func contentToOpenAIResponsesInput(content *llm.Content, deferred *DeferredTools, catalog map[string]*llm.FunctionDeclaration) ([]openAIResponsesInput, error) {
	if content == nil {
		return nil, nil
	}
	role := "user"
	if content.Role == "model" {
		role = "assistant"
	}
	var text []openAIResponsesContent
	var items []openAIResponsesInput
	var companionParts []openAIResponsesContent
	hasToolOutput := false
	flushAssistantText := func() {
		if role == "assistant" && len(text) > 0 {
			items = append(items, openAIResponsesInput{Role: role, Content: text})
			text = nil
		}
	}
	for _, part := range content.Parts {
		if part == nil {
			continue
		}
		switch {
		case part.Thought:
			if role != "assistant" {
				continue
			}
			if partMetaString(part.PartMetadata, partMetaProviderProtocol) != ProtocolOpenAIResponses ||
				partMetaString(part.PartMetadata, partMetaProviderBlockType) != blockTypeOpenAIReasoning ||
				len(part.ThoughtSignature) == 0 {
				continue
			}
			flushAssistantText()
			summary := []openAIResponsesReasoningSummary{}
			if part.Text != "" {
				summary = append(summary, openAIResponsesReasoningSummary{Type: "summary_text", Text: part.Text})
			}
			items = append(items, openAIResponsesInput{
				ID:               partMetaString(part.PartMetadata, partMetaReasoningID),
				Type:             "reasoning",
				EncryptedContent: string(part.ThoughtSignature),
				Summary:          &summary,
			})
		case part.Text != "":
			contentType := "input_text"
			if role == "assistant" {
				contentType = "output_text"
			}
			text = append(text, openAIResponsesContent{Type: contentType, Text: part.Text})
		case part.InlineData != nil && isSupportedVisionMIME(strings.ToLower(part.InlineData.MIMEType)):
			if len(part.InlineData.Data) == 0 {
				return nil, newError(ErrorCodeProtocolInvalid, "", "", "image content has no bytes")
			}
			text = append(text, openAIResponsesContent{
				Type:     "input_image",
				ImageURL: visionDataURI(strings.ToLower(part.InlineData.MIMEType), part.InlineData.Data),
			})
		case part.FileData != nil:
			return nil, newError(ErrorCodeProtocolInvalid, "", "", "file content reference is not supported")
		case part.FunctionCall != nil:
			flushAssistantText()
			tc, err := toCanonicalToolCall(part.FunctionCall)
			if err != nil {
				return nil, err
			}
			if deferred != nil && tc.Name == deferred.SearchToolName {
				if _, recorded := deferred.SearchCallIDs[tc.ID]; recorded {
					args := tc.Arguments
					if len(bytes.TrimSpace(args)) == 0 {
						args = json.RawMessage("{}")
					}
					items = append(items, openAIResponsesInput{
						Type:      "tool_search_call",
						CallID:    tc.ID,
						Execution: "client",
						Arguments: args,
					})
					continue
				}
			}
			items = append(items, openAIResponsesInput{Type: "function_call", CallID: tc.ID, Name: tc.Name, Arguments: string(tc.Arguments)})
		case part.FunctionResponse != nil:
			fr := part.FunctionResponse
			if deferred != nil && fr.Name == deferred.SearchToolName {
				if _, recorded := deferred.SearchCallIDs[fr.ID]; recorded {
					loadedNames := deferred.LoadedByCallID[fr.ID]
					loadedTools := make([]openAIResponsesTool, 0, len(loadedNames))
					for _, name := range loadedNames {
						fd, ok := catalog[name]
						if !ok {
							continue
						}
						params, err := toolParams(fd)
						if err != nil {
							return nil, err
						}
						loadedTools = append(loadedTools, openAIResponsesTool{
							Type:         "function",
							Name:         fd.Name,
							Description:  fd.Description,
							Parameters:   params,
							DeferLoading: true,
						})
					}
					items = append(items, openAIResponsesInput{
						Type:      "tool_search_output",
						CallID:    fr.ID,
						Execution: "client",
						Status:    "completed",
						Tools:     &loadedTools,
					})
					if len(fr.Response) > 0 {
						encoded, err := json.Marshal(fr.Response)
						if err != nil {
							return nil, fmt.Errorf("model: failed to marshal tool result: %w", err)
						}
						tag := deferred.SearchToolName + "_result"
						companionParts = append(companionParts, openAIResponsesContent{
							Type: "input_text",
							Text: "<" + tag + " call_id=\"" + fr.ID + "\">" + string(encoded) + "</" + tag + ">",
						})
					}
					continue
				}
			}
			result := "{}"
			if len(fr.Response) > 0 {
				encoded, err := json.Marshal(fr.Response)
				if err != nil {
					return nil, fmt.Errorf("model: failed to marshal tool result: %w", err)
				}
				result = string(encoded)
			}
			items = append(items, openAIResponsesInput{Type: "function_call_output", CallID: fr.ID, Output: result})
			hasToolOutput = true
		}
	}
	if len(text) > 0 {
		if role == "assistant" || hasToolOutput {
			items = append(items, openAIResponsesInput{Role: role, Content: text})
		} else {
			items = append([]openAIResponsesInput{{Role: role, Content: text}}, items...)
		}
	}
	if len(companionParts) > 0 {
		items = append(items, openAIResponsesInput{Role: "user", Content: companionParts})
	}
	return items, nil
}

type openAIResponsesResponse struct {
	Model             string                     `json:"model"`
	Status            string                     `json:"status,omitempty"`
	IncompleteDetails *openAIResponsesIncomplete `json:"incomplete_details,omitempty"`
	Output            []openAIResponsesOutput    `json:"output"`
	Usage             *openAIResponsesUsage      `json:"usage,omitempty"`
}

type openAIResponsesIncomplete struct {
	Reason string `json:"reason"`
}

type openAIResponsesOutput struct {
	ID               string                            `json:"id,omitempty"`
	Type             string                            `json:"type"`
	Role             string                            `json:"role,omitempty"`
	Content          []openAIResponsesContent          `json:"content,omitempty"`
	CallID           string                            `json:"call_id,omitempty"`
	Name             string                            `json:"name,omitempty"`
	Arguments        json.RawMessage                   `json:"arguments,omitempty"`
	EncryptedContent string                            `json:"encrypted_content,omitempty"`
	Summary          []openAIResponsesReasoningSummary `json:"summary,omitempty"`
}

type openAIResponsesInputTokensDetails struct {
	CachedTokens int32 `json:"cached_tokens,omitempty"`
}

type openAIResponsesOutputTokensDetails struct {
	ReasoningTokens int32 `json:"reasoning_tokens,omitempty"`
}

type openAIResponsesUsage struct {
	InputTokens         int32                               `json:"input_tokens"`
	OutputTokens        int32                               `json:"output_tokens"`
	TotalTokens         int32                               `json:"total_tokens"`
	InputTokensDetails  *openAIResponsesInputTokensDetails  `json:"input_tokens_details,omitempty"`
	OutputTokensDetails *openAIResponsesOutputTokensDetails `json:"output_tokens_details,omitempty"`
}

type responsesStreamEvent struct {
	Type     string                   `json:"type"`
	Delta    string                   `json:"delta,omitempty"`
	Response *openAIResponsesResponse `json:"response,omitempty"`
}

func parseOpenAIResponsesResponse(ctx context.Context, body []byte, deferredEnabled bool) (*llm.LLMResponse, error) {
	var response openAIResponsesResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("model: failed to parse openai responses response: %w", err)
	}
	return parseOpenAIResponsesValue(ctx, response, deferredEnabled)
}

func decodeOpenAIArguments(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return json.RawMessage("{}")
	}
	var unquoted string
	if err := json.Unmarshal(trimmed, &unquoted); err == nil {
		inner := bytes.TrimSpace([]byte(unquoted))
		if len(inner) == 0 {
			return json.RawMessage("{}")
		}
		return json.RawMessage(inner)
	}
	return trimmed
}

func parseOpenAIResponsesValue(ctx context.Context, response openAIResponsesResponse, deferredEnabled bool) (*llm.LLMResponse, error) {
	deferred := DeferredToolsFromContext(ctx)
	content := &llm.Content{Role: "model"}
	for i := range response.Output {
		item := &response.Output[i]
		switch item.Type {
		case "reasoning":
			var summaryParts []string
			for _, s := range item.Summary {
				if s.Text != "" {
					summaryParts = append(summaryParts, s.Text)
				}
			}
			summaryText := strings.Join(summaryParts, "\n")
			if item.EncryptedContent == "" && summaryText == "" {
				continue
			}
			meta := map[string]any{
				partMetaProviderProtocol:  ProtocolOpenAIResponses,
				partMetaProviderBlockType: blockTypeOpenAIReasoning,
			}
			if item.ID != "" {
				meta[partMetaReasoningID] = item.ID
			}
			var sig []byte
			if item.EncryptedContent != "" {
				sig = []byte(item.EncryptedContent)
			}
			content.Parts = append(content.Parts, &llm.Part{
				Text:             summaryText,
				Thought:          true,
				ThoughtSignature: sig,
				PartMetadata:     meta,
			})
		case "message":
			for _, part := range item.Content {
				if part.Text != "" {
					content.Parts = append(content.Parts, &llm.Part{Text: part.Text})
				}
			}
		case "function_call":
			args := decodeOpenAIArguments(item.Arguments)
			fc, err := canonicalToFunctionCall(ToolCall{ID: item.CallID, Name: item.Name, Arguments: args})
			if err != nil {
				return nil, err
			}
			content.Parts = append(content.Parts, &llm.Part{FunctionCall: fc})
		case "tool_search_call":
			if !deferredEnabled || deferred == nil || deferred.SearchToolName == "" {
				continue
			}
			args := decodeOpenAIArguments(item.Arguments)
			fc, err := canonicalToFunctionCall(ToolCall{ID: item.CallID, Name: deferred.SearchToolName, Arguments: args})
			if err != nil {
				return nil, err
			}
			content.Parts = append(content.Parts, &llm.Part{FunctionCall: fc})
		}
	}
	if len(content.Parts) == 0 {
		return nil, codedError(ErrorCodeProtocolInvalid, nil, "model: openai responses output was empty")
	}
	var usage *llm.UsageMetadata
	if response.Usage != nil {
		var cached, reasoning int32
		if response.Usage.InputTokensDetails != nil {
			cached = max(0, response.Usage.InputTokensDetails.CachedTokens)
		}
		if response.Usage.OutputTokensDetails != nil {
			reasoning = max(0, response.Usage.OutputTokensDetails.ReasoningTokens)
		}
		uncachedIn := max(0, response.Usage.InputTokens-cached)
		nonReasoningOut := max(0, response.Usage.OutputTokens-reasoning)
		total := response.Usage.TotalTokens
		if total == 0 {
			total = uncachedIn + cached + nonReasoningOut + reasoning
		}
		usage = &llm.UsageMetadata{
			PromptTokenCount:        uncachedIn,
			CachedContentTokenCount: cached,
			CandidatesTokenCount:    nonReasoningOut,
			ThoughtsTokenCount:      reasoning,
			TotalTokenCount:         total,
		}
	}
	incompleteReason := ""
	if response.IncompleteDetails != nil {
		incompleteReason = response.IncompleteDetails.Reason
	}
	return &llm.LLMResponse{
		Content:       content,
		ModelVersion:  response.Model,
		UsageMetadata: usage,
		TurnComplete:  true,
		FinishReason:  responsesFinishReason(response.Status, incompleteReason),
	}, nil
}
