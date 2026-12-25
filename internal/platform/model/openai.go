package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
)

const openaiDefaultBaseURL = "https://api.openai.com/v1"

type openaiCodec struct {
	detail           string
	structuredOutput bool
	reasoning        bool
	promptCaching    *bool
	providerName     string
	baseURL          string
	capSet           bool
}

func (c openaiCodec) supportsStructuredOutput() bool {
	return !c.capSet || c.structuredOutput
}

func (c openaiCodec) supportsReasoning() bool {
	return !c.capSet || c.reasoning
}

func (c openaiCodec) supportsPromptCaching() bool {
	return PromptCachingEnabled(ProtocolOpenAIChatCompat, c.providerName, c.baseURL, c.promptCaching)
}

func (c openaiCodec) protocol() string { return "openai_chat_compat" }

func (openaiCodec) endpoint(baseURL string, _ *llm.LLMRequest, _ bool) string {
	return EndpointURL(baseURL, "/chat/completions")
}

func (c openaiCodec) buildRequest(_ context.Context, req *llm.LLMRequest, stream bool) ([]byte, error) {
	return buildOpenAIRequestWithCaps(req, stream, normalizeVisionDetail(c.detail), c.supportsStructuredOutput(), c.supportsReasoning(), c.supportsPromptCaching())
}

func (openaiCodec) decodeResponse(_ context.Context, body []byte) (*llm.LLMResponse, error) {
	return parseOpenAIResponse(body)
}

func (openaiCodec) setAuthHeaders(req *http.Request, apiKey string) {
	req.Header.Set("Authorization", "Bearer "+apiKey)
}

func (openaiCodec) decodeStreamEvent(_ context.Context, data []byte) ([]streamOp, bool, error) {
	if strings.TrimSpace(string(data)) == "[DONE]" {
		return []streamOp{{kind: opDone}}, true, nil
	}
	var chunk openaiStreamChunk
	if err := json.Unmarshal(data, &chunk); err != nil {
		return nil, false, fmt.Errorf("model: failed to parse openai stream chunk: %w", err)
	}
	var ops []streamOp
	if chunk.Model != "" {
		ops = append(ops, streamOp{kind: opModel, model: chunk.Model})
	}
	if chunk.Usage != nil {
		u := openaiUsageToMetadata(chunk.Usage)
		ops = append(ops, streamOp{
			kind:          opUsage,
			usageIn:       u.PromptTokenCount,
			usageOut:      u.CandidatesTokenCount,
			usageCached:   u.CachedContentTokenCount,
			usageThoughts: u.ThoughtsTokenCount,
			usageReplace:  true,
		})
	}
	if len(chunk.Choices) == 0 {
		return ops, false, nil
	}
	choice := chunk.Choices[0]
	for _, tc := range choice.Delta.ToolCalls {
		if tc.Index < 0 {
			continue
		}
		if tc.ID != "" || tc.Function.Name != "" {
			ops = append(ops, streamOp{kind: opToolStart, idx: tc.Index, toolID: tc.ID, toolName: tc.Function.Name})
		}
		if tc.Function.Arguments != "" {
			ops = append(ops, streamOp{kind: opToolArgs, idx: tc.Index, toolArgs: tc.Function.Arguments})
		}
	}
	if choice.Delta.ReasoningContent != "" {
		ops = append(ops, streamOp{kind: opThought, text: choice.Delta.ReasoningContent, protocol: ProtocolOpenAIChatCompat})
	}
	if choice.Delta.Content != "" {
		ops = append(ops, streamOp{kind: opText, text: choice.Delta.Content})
	}
	done := choice.FinishReason != "" && choice.FinishReason != "null"
	if done {
		ops = append(ops, streamOp{kind: opStop, finish: openaiFinishReason(choice.FinishReason)}, streamOp{kind: opDone})
	}
	return ops, done, nil
}

type OpenAIAdapter struct {
	core *coreClient
}

func NewOpenAIAdapter(name, baseURL, apiKey string, timeout time.Duration) (*OpenAIAdapter, error) {
	if baseURL != "" {
		if err := egress.ValidateBaseURL(baseURL); err != nil {
			return nil, fmt.Errorf("model: invalid base_url: %w", err)
		}
	}
	return newOpenAIAdapter(nil, name, baseURL, apiKey, timeout, defaultStreamingIdleTimeout), nil
}

func newOpenAIAdapter(logger *slog.Logger, name, baseURL, apiKey string, timeout, idleTimeout time.Duration, wire ...visionWiring) *OpenAIAdapter {
	if baseURL == "" {
		baseURL = openaiDefaultBaseURL
	} else {
		baseURL = NormalizeBaseURL(ProtocolOpenAIChatCompat, baseURL)
	}
	var vw visionWiring
	if len(wire) > 0 {
		vw = wire[0]
	}
	return &OpenAIAdapter{core: newCoreClient(logger, name, baseURL, apiKey, timeout, idleTimeout, openaiCodec{detail: vw.detail, baseURL: baseURL}).withVision(vw)}
}

func (a *OpenAIAdapter) Name() string { return a.core.name }

func (a *OpenAIAdapter) withProvider(resolved *ResolvedDefinition) *OpenAIAdapter {
	a.core.withProvider(resolved)
	if codec, ok := a.core.codec.(openaiCodec); ok {
		codec.providerName = resolved.ProviderName
		if resolved.BaseURL != "" {
			codec.baseURL = resolved.BaseURL
		}
		a.core.codec = codec
	}
	return a
}

func (a *OpenAIAdapter) withStreaming(supported bool) *OpenAIAdapter {
	a.core.withStreaming(supported)
	return a
}

func (a *OpenAIAdapter) withCapabilities(caps *Capabilities) *OpenAIAdapter {
	a.core.withCapabilities(caps)
	if caps != nil {
		if codec, ok := a.core.codec.(openaiCodec); ok {
			codec.structuredOutput = caps.StructuredOutput
			codec.reasoning = caps.Reasoning
			codec.promptCaching = caps.PromptCaching
			codec.capSet = true
			a.core.codec = codec
		}
	}
	return a
}

func (a *OpenAIAdapter) withLocalResolver(resolver egress.Resolver) *OpenAIAdapter {
	if a == nil || a.core == nil {
		return a
	}
	a.core.withLocalResolver(resolver)
	return a
}

func (a *OpenAIAdapter) GenerateContent(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	return a.core.GenerateContent(ctx, req, stream)
}

type openaiRequestBody struct {
	Model           string                 `json:"model"`
	Messages        []openaiRequestMessage `json:"messages"`
	Stream          bool                   `json:"stream,omitempty"`
	StreamOpts      *openaiStreamOptions   `json:"stream_options,omitempty"`
	Tools           []openaiTool           `json:"tools,omitempty"`
	MaxTokens       int32                  `json:"max_tokens,omitempty"`
	Temperature     *float32               `json:"temperature,omitempty"`
	TopP            *float32               `json:"top_p,omitempty"`
	Stop            []string               `json:"stop,omitempty"`
	ResponseFormat  any                    `json:"response_format,omitempty"`
	ReasoningEffort string                 `json:"reasoning_effort,omitempty"`
	PromptCacheKey  string                 `json:"prompt_cache_key,omitempty"`
}

type openaiStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type openaiMessage struct {
	Role             string           `json:"role"`
	Content          string           `json:"content,omitempty"`
	ReasoningContent string           `json:"reasoning_content,omitempty"`
	ToolCalls        []openaiToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string           `json:"tool_call_id,omitempty"`
}

type openaiRequestMessage struct {
	Role       string           `json:"role"`
	Content    any              `json:"content,omitempty"`
	ToolCalls  []openaiToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

type openaiContentPart struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	ImageURL *openaiImageURL `json:"image_url,omitempty"`
}

type openaiImageURL struct {
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"`
}

type openaiToolCall struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Function openaiToolFunc `json:"function"`
}

type openaiToolFunc struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type openaiTool struct {
	Type     string         `json:"type"`
	Function openaiToolDecl `json:"function"`
}

type openaiToolDecl struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type openaiResponse struct {
	Model   string         `json:"model"`
	Choices []openaiChoice `json:"choices"`
	Usage   *openaiUsage   `json:"usage,omitempty"`
}

type openaiChoice struct {
	Message      openaiMessage `json:"message"`
	FinishReason string        `json:"finish_reason"`
}

type openaiPromptTokensDetails struct {
	CachedTokens int32 `json:"cached_tokens,omitempty"`
}

type openaiCompletionTokensDetails struct {
	ReasoningTokens int32 `json:"reasoning_tokens,omitempty"`
}

type openaiUsage struct {
	PromptTokens            int32                          `json:"prompt_tokens"`
	CompletionTokens        int32                          `json:"completion_tokens"`
	TotalTokens             int32                          `json:"total_tokens"`
	PromptTokensDetails     *openaiPromptTokensDetails     `json:"prompt_tokens_details,omitempty"`
	CompletionTokensDetails *openaiCompletionTokensDetails `json:"completion_tokens_details,omitempty"`
}

type openaiStreamChunk struct {
	Model   string               `json:"model,omitempty"`
	Choices []openaiStreamChoice `json:"choices"`
	Usage   *openaiUsage         `json:"usage,omitempty"`
}

type openaiStreamChoice struct {
	Delta        openaiStreamDelta `json:"delta"`
	FinishReason string            `json:"finish_reason"`
}

type openaiStreamDelta struct {
	Role             string                 `json:"role,omitempty"`
	Content          string                 `json:"content,omitempty"`
	ReasoningContent string                 `json:"reasoning_content,omitempty"`
	ToolCalls        []openaiStreamToolCall `json:"tool_calls,omitempty"`
}

type openaiStreamToolCall struct {
	Index    int            `json:"index"`
	ID       string         `json:"id,omitempty"`
	Type     string         `json:"type,omitempty"`
	Function openaiToolFunc `json:"function"`
}

func buildOpenAIRequest(req *llm.LLMRequest, stream bool, detail ...string) ([]byte, error) {
	imageDetail := "auto"
	if len(detail) > 0 {
		imageDetail = normalizeVisionDetail(detail[0])
	}
	return buildOpenAIRequestWithCaps(req, stream, imageDetail, true, true, false)
}

func buildOpenAIRequestWithCaps(req *llm.LLMRequest, stream bool, imageDetail string, structuredOutput, reasoning bool, promptCachingFlags ...bool) ([]byte, error) {
	promptCaching := false
	if len(promptCachingFlags) > 0 {
		promptCaching = promptCachingFlags[0]
	}
	body := openaiRequestBody{Model: req.Model, Stream: stream}
	if stream {
		body.StreamOpts = &openaiStreamOptions{IncludeUsage: true}
	}
	if req.Config != nil {
		body.MaxTokens = req.Config.MaxOutputTokens
		body.Temperature = req.Config.Temperature
		body.TopP = req.Config.TopP
		body.Stop = req.Config.StopSequences
		if promptCaching && req.Config.PromptCacheKey != "" {
			body.PromptCacheKey = req.Config.PromptCacheKey
		}
		if structuredOutput {
			if req.Config.ResponseJsonSchema != nil {
				body.ResponseFormat = map[string]any{
					"type": "json_schema",
					"json_schema": map[string]any{
						"name":   "structured_output",
						"strict": true,
						"schema": req.Config.ResponseJsonSchema,
					},
				}
			} else if strings.EqualFold(req.Config.ResponseMIMEType, "application/json") && requestMentionsJSON(req) {
				body.ResponseFormat = map[string]any{"type": "json_object"}
			}
		}
		if reasoning && req.Config.ThinkingConfig != nil {
			if effort := normalizedReasoningEffort(req.Config.ThinkingConfig); effort != "" {
				body.ReasoningEffort = effort
			}
		}
		if req.Config.SystemInstruction != nil {
			body.Messages = append(body.Messages, openaiRequestMessage{Role: "system", Content: contentText(req.Config.SystemInstruction)})
		}
		for _, t := range req.Config.Tools {
			if t == nil {
				continue
			}
			for _, fd := range t.FunctionDeclarations {
				if fd == nil {
					continue
				}
				params, err := toolParams(fd)
				if err != nil {
					return nil, err
				}
				body.Tools = append(body.Tools, openaiTool{
					Type: "function",
					Function: openaiToolDecl{
						Name:        fd.Name,
						Description: fd.Description,
						Parameters:  params,
					},
				})
			}
		}
	}
	for _, c := range req.Contents {
		msgs, err := contentToOpenAIMessages(c, imageDetail)
		if err != nil {
			return nil, err
		}
		body.Messages = append(body.Messages, msgs...)
	}
	return json.Marshal(body)
}

func contentToOpenAIMessages(c *llm.Content, detail string) ([]openaiRequestMessage, error) {
	if c == nil {
		return nil, nil
	}
	role := "user"
	if c.Role == "model" {
		role = "assistant"
	}
	var texts []string
	var segments []openaiContentPart
	var toolCalls []openaiToolCall
	var toolResults []openaiRequestMessage
	for _, p := range c.Parts {
		if p == nil {
			continue
		}
		switch {
		case p.Thought:
			continue
		case p.Text != "":
			texts = append(texts, p.Text)
			segments = append(segments, openaiContentPart{Type: "text", Text: p.Text})
		case p.FunctionCall != nil:
			tc, err := toCanonicalToolCall(p.FunctionCall)
			if err != nil {
				return nil, err
			}
			toolCalls = append(toolCalls, canonicalToOpenAIToolCall(tc))
		case p.FunctionResponse != nil:
			m, err := functionResponseToToolMessage(p.FunctionResponse)
			if err != nil {
				return nil, err
			}
			toolResults = append(toolResults, m)
		case p.InlineData != nil && isSupportedVisionMIME(strings.ToLower(p.InlineData.MIMEType)):
			if len(p.InlineData.Data) == 0 {
				return nil, newError(ErrorCodeProtocolInvalid, "", "", "image content has no bytes")
			}
			segments = append(segments, openaiContentPart{
				Type:     "image_url",
				ImageURL: &openaiImageURL{URL: visionDataURI(strings.ToLower(p.InlineData.MIMEType), p.InlineData.Data), Detail: detail},
			})
		case p.FileData != nil:
			return nil, newError(ErrorCodeProtocolInvalid, "", "", "file content reference is not supported")
		}
	}
	msgs := append([]openaiRequestMessage{}, toolResults...)
	content := strings.Join(texts, "")
	if role == "assistant" && hasImageSegment(segments) {
		return nil, newError(ErrorCodeProtocolInvalid, "", "", "image content is not supported in assistant messages")
	}
	switch {
	case role == "assistant":
		if content != "" || len(toolCalls) > 0 {
			m := openaiRequestMessage{Role: "assistant"}
			if content != "" {
				m.Content = content
			}
			m.ToolCalls = toolCalls
			msgs = append(msgs, m)
		}
	case hasImageSegment(segments):
		msgs = append(msgs, openaiRequestMessage{Role: role, Content: segments})
	case content != "":
		msgs = append(msgs, openaiRequestMessage{Role: role, Content: content})
	}
	return msgs, nil
}

func hasImageSegment(segments []openaiContentPart) bool {
	for _, s := range segments {
		if s.Type == "image_url" {
			return true
		}
	}
	return false
}

func functionResponseToToolMessage(fr *llm.FunctionResponse) (openaiRequestMessage, error) {
	resp := []byte("{}")
	if len(fr.Response) > 0 {
		b, err := json.Marshal(fr.Response)
		if err != nil {
			return openaiRequestMessage{}, fmt.Errorf("model: failed to marshal tool result: %w", err)
		}
		resp = b
	}
	return openaiRequestMessage{Role: "tool", ToolCallID: fr.ID, Content: string(resp)}, nil
}

func parseOpenAIResponse(body []byte) (*llm.LLMResponse, error) {
	var resp openaiResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("model: failed to parse openai response: %w", err)
	}
	if len(resp.Choices) == 0 {
		return nil, codedError(ErrorCodeProtocolInvalid, nil, "model: openai response had no choices")
	}
	msg := resp.Choices[0].Message
	c := &llm.Content{Role: "model"}
	if msg.ReasoningContent != "" {
		c.Parts = append(c.Parts, &llm.Part{
			Text:    msg.ReasoningContent,
			Thought: true,
			PartMetadata: map[string]any{
				partMetaProviderProtocol: ProtocolOpenAIChatCompat,
			},
		})
	}
	if msg.Content != "" {
		c.Parts = append(c.Parts, &llm.Part{Text: msg.Content})
	}
	for _, tc := range msg.ToolCalls {
		ct, err := fromOpenAIToolCall(tc)
		if err != nil {
			return nil, err
		}
		fc, err := canonicalToFunctionCall(ct)
		if err != nil {
			return nil, err
		}
		c.Parts = append(c.Parts, &llm.Part{FunctionCall: fc})
	}
	return &llm.LLMResponse{
		Content:       c,
		UsageMetadata: openaiUsageToMetadata(resp.Usage),
		ModelVersion:  resp.Model,
		TurnComplete:  true,
		FinishReason:  openaiFinishReason(resp.Choices[0].FinishReason),
	}, nil
}

func openaiUsageToMetadata(u *openaiUsage) *llm.UsageMetadata {
	if u == nil {
		return nil
	}
	var cached, reasoning int32
	if u.PromptTokensDetails != nil {
		cached = max(0, u.PromptTokensDetails.CachedTokens)
	}
	if u.CompletionTokensDetails != nil {
		reasoning = max(0, u.CompletionTokensDetails.ReasoningTokens)
	}
	uncachedIn := max(0, u.PromptTokens-cached)
	nonReasoningOut := max(0, u.CompletionTokens-reasoning)
	total := u.TotalTokens
	if total == 0 {
		total = uncachedIn + cached + nonReasoningOut + reasoning
	}
	return &llm.UsageMetadata{
		PromptTokenCount:        uncachedIn,
		CachedContentTokenCount: cached,
		CandidatesTokenCount:    nonReasoningOut,
		ThoughtsTokenCount:      reasoning,
		TotalTokenCount:         total,
	}
}

func toCanonicalToolCall(fc *llm.FunctionCall) (ToolCall, error) {
	args := json.RawMessage("{}")
	if len(fc.Args) > 0 {
		b, err := json.Marshal(fc.Args)
		if err != nil {
			return ToolCall{}, fmt.Errorf("model: failed to marshal tool call args: %w", err)
		}
		args = b
	}
	return ToolCall{ID: fc.ID, Name: fc.Name, Arguments: args}, nil
}

func canonicalToFunctionCall(tc ToolCall) (*llm.FunctionCall, error) {
	args := map[string]any{}
	if len(bytes.TrimSpace(tc.Arguments)) > 0 {
		if err := json.Unmarshal(tc.Arguments, &args); err != nil || args == nil {
			return nil, fmt.Errorf("model: invalid tool call %q: %w", tc.Name, ErrInvalidToolCall)
		}
	}
	return &llm.FunctionCall{ID: tc.ID, Name: tc.Name, Args: args}, nil
}

func canonicalToOpenAIToolCall(tc ToolCall) openaiToolCall {
	return openaiToolCall{ID: tc.ID, Type: "function", Function: openaiToolFunc{Name: tc.Name, Arguments: string(tc.Arguments)}}
}

func fromOpenAIToolCall(tc openaiToolCall) (ToolCall, error) {
	raw := json.RawMessage(tc.Function.Arguments)
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = json.RawMessage("{}")
	}
	if !json.Valid(raw) {
		return ToolCall{}, fmt.Errorf("openai tool_call %q: %w", tc.Function.Name, ErrInvalidToolCall)
	}
	return ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: raw}, nil
}

func toolParams(fd *llm.FunctionDeclaration) (json.RawMessage, error) {
	if fd.ParametersJsonSchema != nil {
		return json.Marshal(fd.ParametersJsonSchema)
	}
	if fd.Parameters != nil {
		return json.Marshal(fd.Parameters)
	}
	return nil, nil
}

func contentText(c *llm.Content) string {
	if c == nil {
		return ""
	}
	var parts []string
	for _, p := range c.Parts {
		if p != nil && !p.Thought && p.Text != "" {
			parts = append(parts, p.Text)
		}
	}
	return strings.Join(parts, "")
}

func classifyHTTPStatusWithProviderError(status int, provider string, pe *ProviderError) error {
	if pe == nil {
		pe = &ProviderError{Status: status}
	}
	switch {
	case status < http.StatusBadRequest:
		return nil
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return codedError(ErrorCodeAuthFailed, errors.Join(ErrAuthFailed, pe), fmt.Sprintf("%s: http %d", provider, status))
	case status == http.StatusPaymentRequired || status == http.StatusRequestTimeout || status == http.StatusTooEarly:
		return codedError(ErrorCodeOverloaded, errors.Join(ErrOverloaded, pe), fmt.Sprintf("%s: http %d", provider, status))
	case status == http.StatusNotFound:
		return codedError(ErrorCodeNotFound, errors.Join(ErrModelNotFound, pe), fmt.Sprintf("%s: http %d", provider, status))
	case status == http.StatusRequestEntityTooLarge:
		return codedError(ErrorCodeContextTooLong, errors.Join(ErrContextTooLong, pe), fmt.Sprintf("%s: http %d", provider, status))
	case status == http.StatusTooManyRequests:
		return codedError(ErrorCodeRateLimited, errors.Join(ErrRateLimited, pe), fmt.Sprintf("%s: http %d", provider, status))
	case status >= http.StatusInternalServerError:
		return codedError(ErrorCodeOverloaded, errors.Join(ErrOverloaded, pe), fmt.Sprintf("%s: http %d", provider, status))
	default:
		return fmt.Errorf("%s: %w", provider, pe)
	}
}

func classifyRequestError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if fault.HasCode(err, ErrorCodePrivacyLocalRedirectBlock) ||
		fault.HasCode(err, ErrorCodeLocalModelUnavailable) ||
		fault.HasCode(err, egress.ErrorCodeEgressDenied) {
		return err
	}
	return fmt.Errorf("%w: %w", codedError(ErrorCodeConnectionFailed, ErrConnectionFailed, "request failed"), err)
}
