package model

import (
	"bytes"
	"context"
	"encoding/base64"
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

const (
	anthropicDefaultBaseURL      = "https://api.anthropic.com/v1"
	anthropicVersion             = "2023-06-01"
	anthropicDefaultMaxTokens    = int32(8192)
	anthropicMaxCacheBreakpoints = 4
)

type anthropicCodec struct {
	detail        string
	deferredTools bool
	reasoning     bool
	promptCaching *bool
	providerName  string
	baseURL       string
	capSet        bool
}

func (c anthropicCodec) supportsReasoning() bool {
	return !c.capSet || c.reasoning
}

func (c anthropicCodec) supportsPromptCaching() bool {
	return PromptCachingEnabled(ProtocolAnthropicMessages, c.providerName, c.baseURL, c.promptCaching)
}

func (c anthropicCodec) protocol() string { return "anthropic_messages" }

func (anthropicCodec) endpoint(baseURL string, _ *llm.LLMRequest, _ bool) string {
	return EndpointURL(baseURL, "/messages")
}

func (c anthropicCodec) buildRequest(ctx context.Context, req *llm.LLMRequest, stream bool) ([]byte, error) {
	return buildAnthropicRequest(ctx, req, stream, c.deferredTools, c.supportsReasoning(), c.supportsPromptCaching())
}

func (anthropicCodec) decodeResponse(_ context.Context, body []byte) (*llm.LLMResponse, error) {
	return parseAnthropicResponse(body)
}

func (anthropicCodec) setAuthHeaders(req *http.Request, apiKey string) {
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("anthropic-version", anthropicVersion)
}

func (anthropicCodec) decodeStreamEvent(_ context.Context, data []byte) ([]streamOp, bool, error) {
	var event anthropicStreamEvent
	if err := json.Unmarshal(data, &event); err != nil {
		return nil, false, fmt.Errorf("model: failed to parse anthropic stream event: %w", err)
	}
	var ops []streamOp
	switch event.Type {
	case "message_start":
		if event.Message != nil {
			ops = append(ops,
				streamOp{kind: opModel, model: event.Message.Model},
				streamOp{
					kind:               opUsage,
					usageIn:            max(0, event.Message.Usage.InputTokens),
					usageCached:        max(0, event.Message.Usage.CacheReadInputTokens),
					usageCacheCreation: max(0, event.Message.Usage.CacheCreationInputTokens),
				},
			)
		}
	case "content_block_start":
		if event.ContentBlock == nil {
			return nil, false, nil
		}
		switch event.ContentBlock.Type {
		case "tool_use":
			ops = append(ops, streamOp{kind: opToolStart, idx: -1, toolID: event.ContentBlock.ID, toolName: event.ContentBlock.Name})
		case blockTypeThinking:
			ops = append(ops, streamOp{kind: opThoughtStart, protocol: ProtocolAnthropicMessages})
		case blockTypeRedactedThinking:
			ops = append(ops, streamOp{kind: opRedactedThought, signature: []byte(event.ContentBlock.Data), protocol: ProtocolAnthropicMessages})
		}
	case "content_block_delta":
		if event.Delta == nil {
			return nil, false, nil
		}
		if event.Delta.Text != "" {
			ops = append(ops, streamOp{kind: opText, text: event.Delta.Text})
		}
		if event.Delta.Thinking != "" {
			ops = append(ops, streamOp{kind: opThought, text: event.Delta.Thinking, protocol: ProtocolAnthropicMessages})
		}
		if event.Delta.Signature != "" {
			ops = append(ops, streamOp{kind: opThoughtSignature, signature: []byte(event.Delta.Signature), protocol: ProtocolAnthropicMessages})
		}
		if event.Delta.PartialJSON != "" {
			ops = append(ops, streamOp{kind: opToolArgs, idx: -1, toolArgs: event.Delta.PartialJSON})
		}
	case "message_delta":
		if event.Delta != nil && event.Delta.StopReason != "" {
			ops = append(ops, streamOp{kind: opStop, finish: anthropicFinishReason(event.Delta.StopReason)})
		}
		if event.Usage != nil {
			ops = append(ops, streamOp{
				kind:               opUsage,
				usageIn:            max(0, event.Usage.InputTokens),
				usageOut:           max(0, event.Usage.OutputTokens),
				usageCached:        max(0, event.Usage.CacheReadInputTokens),
				usageCacheCreation: max(0, event.Usage.CacheCreationInputTokens),
			})
		}
	case "message_stop":
		ops = append(ops, streamOp{kind: opDone})
	}
	return ops, event.Type == "message_stop", nil
}

type AnthropicAdapter struct {
	core *coreClient
}

func NewAnthropicAdapter(name, baseURL, apiKey string, timeout time.Duration) (*AnthropicAdapter, error) {
	if baseURL != "" {
		if err := egress.ValidateBaseURL(baseURL); err != nil {
			return nil, fmt.Errorf("model: invalid base_url: %w", err)
		}
	}
	return newAnthropicAdapter(nil, name, baseURL, apiKey, timeout, defaultStreamingIdleTimeout), nil
}

func newAnthropicAdapter(logger *slog.Logger, name, baseURL, apiKey string, timeout, idleTimeout time.Duration, wire ...visionWiring) *AnthropicAdapter {
	if baseURL == "" {
		baseURL = anthropicDefaultBaseURL
	} else {
		baseURL = NormalizeBaseURL(ProtocolAnthropicMessages, baseURL)
	}
	var vw visionWiring
	if len(wire) > 0 {
		vw = wire[0]
	}
	return &AnthropicAdapter{core: newCoreClient(logger, name, baseURL, apiKey, timeout, idleTimeout, anthropicCodec{detail: vw.detail, baseURL: baseURL}).withVision(vw)}
}

func (a *AnthropicAdapter) Name() string { return a.core.name }

func (a *AnthropicAdapter) withProvider(resolved *ResolvedDefinition) *AnthropicAdapter {
	a.core.withProvider(resolved)
	if codec, ok := a.core.codec.(anthropicCodec); ok {
		codec.providerName = resolved.ProviderName
		if resolved.BaseURL != "" {
			codec.baseURL = resolved.BaseURL
		}
		a.core.codec = codec
	}
	return a
}

func (a *AnthropicAdapter) withStreaming(supported bool) *AnthropicAdapter {
	a.core.withStreaming(supported)
	return a
}

func (a *AnthropicAdapter) WithDeferredTools(enabled bool) *AnthropicAdapter {
	return a.withDeferredTools(enabled)
}

func (a *AnthropicAdapter) withDeferredTools(enabled bool) *AnthropicAdapter {
	if codec, ok := a.core.codec.(anthropicCodec); ok {
		codec.deferredTools = enabled
		a.core.codec = codec
	}
	return a
}

func (a *AnthropicAdapter) withCapabilities(caps *Capabilities) *AnthropicAdapter {
	a.core.withCapabilities(caps)
	if caps != nil {
		if codec, ok := a.core.codec.(anthropicCodec); ok {
			codec.reasoning = caps.Reasoning
			codec.promptCaching = caps.PromptCaching
			codec.capSet = true
			a.core.codec = codec
		}
	}
	return a
}

func (a *AnthropicAdapter) GenerateContent(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	return a.core.GenerateContent(ctx, req, stream)
}

type anthropicThinking struct {
	Type         string `json:"type"`
	BudgetTokens int32  `json:"budget_tokens"`
}

type anthropicCacheControl struct {
	Type string `json:"type"`
}

type anthropicSystemBlock struct {
	Type         string                 `json:"type"`
	Text         string                 `json:"text"`
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

type anthropicRequest struct {
	Model         string             `json:"model"`
	MaxTokens     int32              `json:"max_tokens"`
	System        any                `json:"system,omitempty"`
	Messages      []anthropicMessage `json:"messages"`
	Tools         []anthropicTool    `json:"tools,omitempty"`
	Stream        bool               `json:"stream,omitempty"`
	Temperature   *float32           `json:"temperature,omitempty"`
	TopP          *float32           `json:"top_p,omitempty"`
	StopSequences []string           `json:"stop_sequences,omitempty"`
	Thinking      *anthropicThinking `json:"thinking,omitempty"`
}

type anthropicMessage struct {
	Role    string                  `json:"role"`
	Content []anthropicContentBlock `json:"content"`
}

type anthropicContentBlock struct {
	Type         string                 `json:"type"`
	Text         string                 `json:"text,omitempty"`
	Thinking     *string                `json:"thinking,omitempty"`
	Signature    string                 `json:"signature,omitempty"`
	Data         string                 `json:"data,omitempty"`
	ID           string                 `json:"id,omitempty"`
	Name         string                 `json:"name,omitempty"`
	ToolName     string                 `json:"tool_name,omitempty"`
	Input        json.RawMessage        `json:"input,omitempty"`
	ToolUseID    string                 `json:"tool_use_id,omitempty"`
	Content      any                    `json:"content,omitempty"`
	Source       *anthropicImageSource  `json:"source,omitempty"`
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

type anthropicImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type anthropicTool struct {
	Name         string                 `json:"name"`
	Description  string                 `json:"description,omitempty"`
	InputSchema  json.RawMessage        `json:"input_schema"`
	DeferLoading bool                   `json:"defer_loading,omitempty"`
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
	core         bool
}

type anthropicResponse struct {
	Model      string                  `json:"model"`
	Content    []anthropicContentBlock `json:"content"`
	StopReason string                  `json:"stop_reason"`
	Usage      anthropicUsage          `json:"usage"`
}

type anthropicUsage struct {
	InputTokens              int32 `json:"input_tokens"`
	OutputTokens             int32 `json:"output_tokens"`
	CacheCreationInputTokens int32 `json:"cache_creation_input_tokens,omitempty"`
	CacheReadInputTokens     int32 `json:"cache_read_input_tokens,omitempty"`
}

type anthropicStreamEvent struct {
	Type         string                 `json:"type"`
	ContentBlock *anthropicContentBlock `json:"content_block,omitempty"`
	Delta        *anthropicDelta        `json:"delta,omitempty"`
	Index        int                    `json:"index"`
	Message      *anthropicStreamMsg    `json:"message,omitempty"`
	Usage        *anthropicUsage        `json:"usage,omitempty"`
}

type anthropicDelta struct {
	Type         string `json:"type,omitempty"`
	Text         string `json:"text,omitempty"`
	Thinking     string `json:"thinking,omitempty"`
	Signature    string `json:"signature,omitempty"`
	PartialJSON  string `json:"partial_json,omitempty"`
	StopReason   string `json:"stop_reason,omitempty"`
	StopSequence string `json:"stop_sequence,omitempty"`
}

type anthropicStreamMsg struct {
	ID    string         `json:"id"`
	Model string         `json:"model"`
	Usage anthropicUsage `json:"usage"`
}

func buildAnthropicRequest(ctx context.Context, req *llm.LLMRequest, stream, deferredEnabled bool, flags ...bool) ([]byte, error) {
	reasoning := true
	promptCaching := true
	if len(flags) > 0 {
		reasoning = flags[0]
	}
	if len(flags) > 1 {
		promptCaching = flags[1]
	}
	deferred, catalog := activeDeferredTools(ctx, req, deferredEnabled)
	body := anthropicRequest{Model: req.Model, Stream: stream, MaxTokens: anthropicDefaultMaxTokens}
	if req.Config != nil {
		if req.Config.MaxOutputTokens > 0 {
			body.MaxTokens = req.Config.MaxOutputTokens
		}
		body.Temperature = req.Config.Temperature
		body.TopP = req.Config.TopP
		body.StopSequences = req.Config.StopSequences
		if reasoning && req.Config.ThinkingConfig != nil {
			tc := req.Config.ThinkingConfig
			level := strings.ToLower(strings.TrimSpace(tc.ThinkingLevel))
			if level != string(EffortOff) {
				var budget int32
				if tc.ThinkingBudget != nil && *tc.ThinkingBudget > 0 {
					budget = *tc.ThinkingBudget
				} else if defBudget, ok := anthropicDefaultThinkingBudget(level); ok {
					budget = defBudget
				}
				if budget > 0 && (tc.IncludeThoughts || level != "") {
					body.Thinking = &anthropicThinking{
						Type:         "enabled",
						BudgetTokens: budget,
					}
					body.MaxTokens = max(body.MaxTokens, budget+2048)
					body.Temperature = nil
					body.TopP = nil
				}
			}
		}
		if req.Config.SystemInstruction != nil {
			if sysText := contentText(req.Config.SystemInstruction); sysText != "" {
				if promptCaching {
					body.System = []anthropicSystemBlock{{
						Type:         "text",
						Text:         sysText,
						CacheControl: &anthropicCacheControl{Type: "ephemeral"},
					}}
				} else {
					body.System = sysText
				}
			}
		}
		emitted := map[string]bool{}
		for _, t := range req.Config.Tools {
			if t == nil {
				continue
			}
			for _, fd := range t.FunctionDeclarations {
				if fd == nil {
					continue
				}
				if deferred != nil {
					if _, inCatalog := catalog[fd.Name]; inCatalog {
						continue
					}
				}
				params, err := toolParams(fd)
				if err != nil {
					return nil, err
				}
				if params == nil {
					params = json.RawMessage(`{"type":"object"}`)
				}
				body.Tools = append(body.Tools, anthropicTool{
					Name:        fd.Name,
					Description: fd.Description,
					InputSchema: params,
					core:        fd.Core,
				})
				emitted[fd.Name] = true
			}
		}
		if deferred != nil {
			for _, fd := range deferred.Catalog {
				if fd == nil || fd.Name == "" || emitted[fd.Name] {
					continue
				}
				params, err := toolParams(fd)
				if err != nil {
					return nil, err
				}
				if params == nil {
					params = json.RawMessage(`{"type":"object"}`)
				}
				body.Tools = append(body.Tools, anthropicTool{
					Name:         fd.Name,
					Description:  fd.Description,
					InputSchema:  params,
					DeferLoading: true,
				})
				emitted[fd.Name] = true
			}
		}
	}
	for _, c := range req.Contents {
		msgs, err := contentToAnthropicMessages(c, deferred, catalog)
		if err != nil {
			return nil, err
		}
		body.Messages = appendAnthropicMessages(body.Messages, msgs)
	}
	if promptCaching {
		applyAnthropicCacheBreakpoints(&body)
	}
	return json.Marshal(body)
}

func appendAnthropicMessages(dst, src []anthropicMessage) []anthropicMessage {
	for _, msg := range src {
		if len(msg.Content) == 0 {
			continue
		}
		if len(dst) > 0 && dst[len(dst)-1].Role == msg.Role {
			dst[len(dst)-1].Content = append(dst[len(dst)-1].Content, msg.Content...)
			continue
		}
		dst = append(dst, msg)
	}
	return dst
}

func applyAnthropicCacheBreakpoints(body *anthropicRequest) {
	used := 0
	if sysBlocks, ok := body.System.([]anthropicSystemBlock); ok {
		for i := range sysBlocks {
			if sysBlocks[i].CacheControl != nil {
				used++
			}
		}
	}
	if len(body.Tools) > 0 && used < anthropicMaxCacheBreakpoints {
		targetIdx := -1
		for i := len(body.Tools) - 1; i >= 0; i-- {
			if body.Tools[i].core && !body.Tools[i].DeferLoading {
				targetIdx = i
				break
			}
		}
		if targetIdx < 0 {
			targetIdx = len(body.Tools) - 1
			for i := len(body.Tools) - 1; i >= 0; i-- {
				if !body.Tools[i].DeferLoading {
					targetIdx = i
					break
				}
			}
		}
		body.Tools[targetIdx].CacheControl = &anthropicCacheControl{Type: "ephemeral"}
		used++
	}
	if len(body.Messages) == 0 || used >= anthropicMaxCacheBreakpoints {
		return
	}
	lastIdx := len(body.Messages) - 1
	lastMsg := &body.Messages[lastIdx]
	if len(body.Messages) < 2 && !anthropicMessageHasToolResult(lastMsg) {
		return
	}
	if markAnthropicMessageCacheBreakpoint(lastMsg) {
		used++
	}
	if used >= anthropicMaxCacheBreakpoints {
		return
	}
	historyIdx := anthropicStableHistoryIndex(body.Messages)
	for i := historyIdx; i >= 0 && i < lastIdx; i-- {
		if markAnthropicMessageCacheBreakpoint(&body.Messages[i]) {
			break
		}
	}
}

func markAnthropicMessageCacheBreakpoint(msg *anthropicMessage) bool {
	if msg == nil {
		return false
	}
	for i := len(msg.Content) - 1; i >= 0; i-- {
		t := msg.Content[i].Type
		if t == blockTypeThinking || t == blockTypeRedactedThinking {
			continue
		}
		if msg.Content[i].CacheControl != nil {
			return false
		}
		msg.Content[i].CacheControl = &anthropicCacheControl{Type: "ephemeral"}
		return true
	}
	return false
}

func anthropicStableHistoryIndex(messages []anthropicMessage) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != "user" {
			continue
		}
		if anthropicMessageHasToolResult(&messages[i]) {
			continue
		}
		return i - 1
	}
	return -1
}

func anthropicMessageHasToolResult(msg *anthropicMessage) bool {
	if msg == nil {
		return false
	}
	for i := range msg.Content {
		if msg.Content[i].Type == "tool_result" {
			return true
		}
	}
	return false
}

func contentToAnthropicMessages(c *llm.Content, deferred *DeferredTools, catalog map[string]*llm.FunctionDeclaration) ([]anthropicMessage, error) {
	if c == nil {
		return nil, nil
	}
	role := "user"
	if c.Role == "model" {
		role = "assistant"
	}
	var blocks []anthropicContentBlock
	for _, p := range c.Parts {
		if p == nil {
			continue
		}
		switch {
		case p.Thought:
			if role != "assistant" || !partMatchesProtocol(p.PartMetadata, ProtocolAnthropicMessages) || len(p.ThoughtSignature) == 0 {
				continue
			}
			if partMetaString(p.PartMetadata, partMetaProviderBlockType) == blockTypeRedactedThinking {
				blocks = append(blocks, anthropicContentBlock{
					Type: blockTypeRedactedThinking,
					Data: string(p.ThoughtSignature),
				})
				continue
			}
			thinkingText := p.Text
			blocks = append(blocks, anthropicContentBlock{
				Type:      blockTypeThinking,
				Thinking:  &thinkingText,
				Signature: string(p.ThoughtSignature),
			})
		case p.Text != "":
			blocks = append(blocks, anthropicContentBlock{Type: "text", Text: p.Text})
		case p.InlineData != nil && isSupportedVisionMIME(strings.ToLower(p.InlineData.MIMEType)):
			if len(p.InlineData.Data) == 0 {
				return nil, newError(ErrorCodeProtocolInvalid, "", "", "image content has no bytes")
			}
			blocks = append(blocks, anthropicContentBlock{
				Type: "image",
				Source: &anthropicImageSource{
					Type:      "base64",
					MediaType: strings.ToLower(p.InlineData.MIMEType),
					Data:      base64.StdEncoding.EncodeToString(p.InlineData.Data),
				},
			})
		case p.FileData != nil:
			return nil, newError(ErrorCodeProtocolInvalid, "", "", "file content reference is not supported")
		case p.FunctionCall != nil:
			tc, err := toCanonicalToolCall(p.FunctionCall)
			if err != nil {
				return nil, err
			}
			input := tc.Arguments
			if len(input) == 0 {
				input = json.RawMessage("{}")
			}
			blocks = append(blocks, anthropicContentBlock{
				Type:  "tool_use",
				ID:    tc.ID,
				Name:  tc.Name,
				Input: input,
			})
		case p.FunctionResponse != nil:
			fr := p.FunctionResponse
			resp := ""
			if len(fr.Response) > 0 {
				b, err := json.Marshal(fr.Response)
				if err != nil {
					return nil, fmt.Errorf("model: failed to marshal tool result: %w", err)
				}
				resp = string(b)
			}
			var content any = resp
			if deferred != nil {
				var refs []string
				for _, name := range deferred.LoadedByCallID[fr.ID] {
					if _, ok := catalog[name]; ok {
						refs = append(refs, name)
					}
				}
				if len(refs) > 0 {
					resultBlocks := make([]anthropicContentBlock, 0, len(refs)+1)
					if resp != "" {
						resultBlocks = append(resultBlocks, anthropicContentBlock{Type: "text", Text: resp})
					}
					for _, name := range refs {
						resultBlocks = append(resultBlocks, anthropicContentBlock{Type: "tool_reference", ToolName: name})
					}
					content = resultBlocks
				}
			}
			blocks = append(blocks, anthropicContentBlock{
				Type:      "tool_result",
				ToolUseID: fr.ID,
				Content:   content,
			})
		}
	}
	if len(blocks) == 0 {
		return nil, nil
	}
	return []anthropicMessage{{Role: role, Content: blocks}}, nil
}

func parseAnthropicResponse(body []byte) (*llm.LLMResponse, error) {
	var resp anthropicResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("model: failed to parse anthropic response: %w", err)
	}
	c, err := anthropicContentToGenai(resp.Content)
	if err != nil {
		return nil, err
	}
	return &llm.LLMResponse{
		Content:       c,
		ModelVersion:  resp.Model,
		TurnComplete:  true,
		FinishReason:  anthropicFinishReason(resp.StopReason),
		UsageMetadata: anthropicUsageToMetadata(&resp.Usage),
	}, nil
}

func anthropicContentToGenai(blocks []anthropicContentBlock) (*llm.Content, error) {
	c := &llm.Content{Role: "model"}
	for i := range blocks {
		b := &blocks[i]
		switch b.Type {
		case blockTypeThinking:
			thinkingText := ""
			if b.Thinking != nil {
				thinkingText = *b.Thinking
			}
			c.Parts = append(c.Parts, &llm.Part{
				Text:             thinkingText,
				Thought:          true,
				ThoughtSignature: []byte(b.Signature),
				PartMetadata: map[string]any{
					partMetaProviderProtocol:  ProtocolAnthropicMessages,
					partMetaProviderBlockType: blockTypeThinking,
				},
			})
		case blockTypeRedactedThinking:
			c.Parts = append(c.Parts, &llm.Part{
				Thought:          true,
				ThoughtSignature: []byte(b.Data),
				PartMetadata: map[string]any{
					partMetaProviderProtocol:  ProtocolAnthropicMessages,
					partMetaProviderBlockType: blockTypeRedactedThinking,
				},
			})
		case "text":
			c.Parts = append(c.Parts, &llm.Part{Text: b.Text})
		case "tool_use":
			input := b.Input
			if len(bytes.TrimSpace(input)) == 0 {
				input = json.RawMessage("{}")
			}
			tc := ToolCall{ID: b.ID, Name: b.Name, Arguments: input}
			fc, err := canonicalToFunctionCall(tc)
			if err != nil {
				return nil, err
			}
			c.Parts = append(c.Parts, &llm.Part{FunctionCall: fc})
		}
	}
	return c, nil
}

func anthropicUsageToMetadata(u *anthropicUsage) *llm.UsageMetadata {
	if u == nil {
		return nil
	}
	in := max(0, u.InputTokens)
	cached := max(0, u.CacheReadInputTokens)
	cacheCreation := max(0, u.CacheCreationInputTokens)
	out := max(0, u.OutputTokens)
	return &llm.UsageMetadata{
		PromptTokenCount:        in,
		CachedContentTokenCount: cached,
		CacheCreationTokenCount: cacheCreation,
		CandidatesTokenCount:    out,
		TotalTokenCount:         in + cached + cacheCreation + out,
	}
}
