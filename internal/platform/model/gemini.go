package model

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
)

const geminiDefaultBaseURL = "https://generativelanguage.googleapis.com/v1beta"

type geminiCodec struct {
	detail           string
	structuredOutput bool
	reasoning        bool
	capSet           bool
}

func (c geminiCodec) supportsStructuredOutput() bool {
	return !c.capSet || c.structuredOutput
}

func (c geminiCodec) supportsReasoning() bool {
	return !c.capSet || c.reasoning
}

func (c geminiCodec) protocol() string { return "gemini_native" }

func (geminiCodec) endpoint(baseURL string, req *llm.LLMRequest, stream bool) string {
	action := "generateContent"
	query := ""
	if stream {
		action = "streamGenerateContent"
		query = "?alt=sse"
	}
	return EndpointURL(baseURL, "/models/"+url.PathEscape(req.Model)+":"+action+query)
}

func (c geminiCodec) buildRequest(_ context.Context, req *llm.LLMRequest, stream bool) ([]byte, error) {
	return buildGeminiRequestWithCaps(req, c.supportsStructuredOutput(), c.supportsReasoning())
}

func (geminiCodec) decodeResponse(_ context.Context, body []byte) (*llm.LLMResponse, error) {
	return parseGeminiResponse(body)
}

func (geminiCodec) setAuthHeaders(req *http.Request, apiKey string) {
	req.Header.Set("x-goog-api-key", apiKey)
}

func (geminiCodec) decodeStreamEvent(_ context.Context, data []byte) ([]streamOp, bool, error) {
	response, err := parseGeminiResponse(data)
	if err != nil {
		return nil, false, err
	}
	ops := []streamOp{
		{kind: opModel, model: response.ModelVersion},
	}
	if response.UsageMetadata != nil {
		ops = append(ops, streamOp{
			kind:          opUsage,
			usageIn:       usageIn(response),
			usageOut:      usageOut(response),
			usageCached:   usageCached(response),
			usageThoughts: usageThoughts(response),
			usageReplace:  true,
		})
	}
	for _, part := range response.Content.Parts {
		switch {
		case part.Thought:
			if part.Text != "" || len(part.ThoughtSignature) > 0 {
				ops = append(ops, streamOp{
					kind:      opThought,
					text:      part.Text,
					signature: part.ThoughtSignature,
					protocol:  ProtocolGeminiNative,
				})
			}
		case part.FunctionCall != nil:
			args, err := json.Marshal(part.FunctionCall.Args)
			if err != nil {
				return nil, false, fmt.Errorf("model: failed to marshal gemini tool call args: %w", err)
			}
			ops = append(ops,
				streamOp{
					kind:      opToolStart,
					idx:       -1,
					toolID:    part.FunctionCall.ID,
					toolName:  part.FunctionCall.Name,
					signature: part.ThoughtSignature,
					protocol:  ProtocolGeminiNative,
				},
				streamOp{kind: opToolArgs, idx: -1, toolArgs: string(args)},
			)
		case part.Text != "" || len(part.ThoughtSignature) > 0:
			ops = append(ops, streamOp{
				kind:      opText,
				text:      part.Text,
				signature: part.ThoughtSignature,
				protocol:  ProtocolGeminiNative,
			})
		}
	}
	if response.TurnComplete {
		ops = append(ops, streamOp{kind: opStop, finish: response.FinishReason}, streamOp{kind: opDone})
	}
	return ops, response.TurnComplete, nil
}

func usageIn(response *llm.LLMResponse) int32 {
	if response.UsageMetadata == nil {
		return 0
	}
	return response.UsageMetadata.PromptTokenCount
}

func usageOut(response *llm.LLMResponse) int32 {
	if response.UsageMetadata == nil {
		return 0
	}
	return response.UsageMetadata.CandidatesTokenCount
}

func usageCached(response *llm.LLMResponse) int32 {
	if response.UsageMetadata == nil {
		return 0
	}
	return response.UsageMetadata.CachedContentTokenCount
}

func usageThoughts(response *llm.LLMResponse) int32 {
	if response.UsageMetadata == nil {
		return 0
	}
	return response.UsageMetadata.ThoughtsTokenCount
}

type GeminiAdapter struct {
	core *coreClient
}

func NewGeminiAdapter(name, baseURL, apiKey string, timeout time.Duration) (*GeminiAdapter, error) {
	if baseURL != "" {
		if err := egress.ValidateBaseURL(baseURL); err != nil {
			return nil, fmt.Errorf("model: invalid base_url: %w", err)
		}
	}
	return newGeminiAdapter(nil, name, baseURL, apiKey, timeout, defaultStreamingIdleTimeout), nil
}

func newGeminiAdapter(logger *slog.Logger, name, baseURL, apiKey string, timeout, idleTimeout time.Duration, wire ...visionWiring) *GeminiAdapter {
	if baseURL == "" {
		baseURL = geminiDefaultBaseURL
	} else {
		baseURL = NormalizeBaseURL(ProtocolGeminiNative, baseURL)
	}
	var vw visionWiring
	if len(wire) > 0 {
		vw = wire[0]
	}
	return &GeminiAdapter{core: newCoreClient(logger, name, baseURL, apiKey, timeout, idleTimeout, geminiCodec{detail: vw.detail}).withVision(vw)}
}

func (a *GeminiAdapter) Name() string { return a.core.name }

func (a *GeminiAdapter) withProvider(resolved *ResolvedDefinition) *GeminiAdapter {
	a.core.withProvider(resolved)
	return a
}

func (a *GeminiAdapter) withStreaming(supported bool) *GeminiAdapter {
	a.core.withStreaming(supported)
	return a
}

func (a *GeminiAdapter) withCapabilities(caps *Capabilities) *GeminiAdapter {
	a.core.withCapabilities(caps)
	if caps != nil {
		if codec, ok := a.core.codec.(geminiCodec); ok {
			codec.structuredOutput = caps.StructuredOutput
			codec.reasoning = caps.Reasoning
			codec.capSet = true
			a.core.codec = codec
		}
	}
	return a
}

func (a *GeminiAdapter) GenerateContent(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	return a.core.GenerateContent(ctx, req, stream)
}

type geminiRequest struct {
	Contents          []geminiContent        `json:"contents"`
	SystemInstruction *geminiContent         `json:"systemInstruction,omitempty"`
	GenerationConfig  geminiGenerationConfig `json:"generationConfig,omitempty"`
	Tools             []geminiTool           `json:"tools,omitempty"`
	CachedContent     string                 `json:"cachedContent,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text             string                  `json:"text,omitempty"`
	Thought          bool                    `json:"thought,omitempty"`
	ThoughtSignature string                  `json:"thoughtSignature,omitempty"`
	InlineData       *geminiInlineData       `json:"inlineData,omitempty"`
	FunctionCall     *geminiFunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *geminiFunctionResponse `json:"functionResponse,omitempty"`
}

type geminiInlineData struct {
	MIMEType string `json:"mimeType"`
	Data     string `json:"data"`
}

type geminiFunctionCall struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}

type geminiFunctionResponse struct {
	Name     string         `json:"name"`
	Response map[string]any `json:"response"`
}

type geminiThinkingConfig struct {
	IncludeThoughts bool   `json:"includeThoughts,omitempty"`
	ThinkingBudget  *int32 `json:"thinkingBudget,omitempty"`
	ThinkingLevel   string `json:"thinkingLevel,omitempty"`
}

type geminiGenerationConfig struct {
	MaxOutputTokens    int32                 `json:"maxOutputTokens,omitempty"`
	Temperature        *float32              `json:"temperature,omitempty"`
	TopP               *float32              `json:"topP,omitempty"`
	StopSequences      []string              `json:"stopSequences,omitempty"`
	ResponseMIMEType   string                `json:"responseMimeType,omitempty"`
	ResponseSchema     *llm.Schema           `json:"responseSchema,omitempty"`
	ResponseJsonSchema any                   `json:"responseJsonSchema,omitempty"`
	ThinkingConfig     *geminiThinkingConfig `json:"thinkingConfig,omitempty"`
}

type geminiTool struct {
	FunctionDeclarations []geminiFunctionDeclaration `json:"functionDeclarations"`
}

type geminiFunctionDeclaration struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

func buildGeminiRequest(req *llm.LLMRequest) ([]byte, error) {
	return buildGeminiRequestWithCaps(req, true, true)
}

func buildGeminiThinkingConfig(tc *llm.ThinkingConfig) *geminiThinkingConfig {
	if tc == nil {
		return nil
	}
	level := strings.ToLower(strings.TrimSpace(tc.ThinkingLevel))
	if level == string(EffortOff) {
		zero := int32(0)
		return &geminiThinkingConfig{ThinkingBudget: &zero}
	}
	if tc.ThinkingBudget != nil {
		budget := *tc.ThinkingBudget
		return &geminiThinkingConfig{
			IncludeThoughts: tc.IncludeThoughts,
			ThinkingBudget:  &budget,
		}
	}
	if budget, ok := geminiDefaultThinkingBudget(level); ok {
		return &geminiThinkingConfig{
			IncludeThoughts: true,
			ThinkingBudget:  &budget,
		}
	}
	out := &geminiThinkingConfig{
		IncludeThoughts: tc.IncludeThoughts,
	}
	if level != "" {
		out.ThinkingLevel = strings.ToUpper(level)
	}
	return out
}

func buildGeminiRequestWithCaps(req *llm.LLMRequest, structuredOutput, reasoning bool) ([]byte, error) {
	body := geminiRequest{}
	if req.Config != nil {
		body.GenerationConfig = geminiGenerationConfig{
			MaxOutputTokens: req.Config.MaxOutputTokens,
			Temperature:     req.Config.Temperature,
			TopP:            req.Config.TopP,
			StopSequences:   req.Config.StopSequences,
		}
		if structuredOutput {
			body.GenerationConfig.ResponseMIMEType = req.Config.ResponseMIMEType
			body.GenerationConfig.ResponseSchema = req.Config.ResponseSchema
			body.GenerationConfig.ResponseJsonSchema = req.Config.ResponseJsonSchema
		}
		if reasoning && req.Config.ThinkingConfig != nil {
			body.GenerationConfig.ThinkingConfig = buildGeminiThinkingConfig(req.Config.ThinkingConfig)
		}
		if req.Config.CachedContent != "" {
			body.CachedContent = req.Config.CachedContent
		}
		if body.CachedContent == "" {
			if req.Config.SystemInstruction != nil {
				body.SystemInstruction = &geminiContent{Parts: []geminiPart{{Text: contentText(req.Config.SystemInstruction)}}}
			}
			for _, tool := range req.Config.Tools {
				if tool == nil {
					continue
				}
				geminiToolSpec := geminiTool{}
				for _, declaration := range tool.FunctionDeclarations {
					if declaration == nil {
						continue
					}
					params, err := toolParams(declaration)
					if err != nil {
						return nil, err
					}
					geminiToolSpec.FunctionDeclarations = append(geminiToolSpec.FunctionDeclarations, geminiFunctionDeclaration{
						Name:        declaration.Name,
						Description: declaration.Description,
						Parameters:  params,
					})
				}
				if len(geminiToolSpec.FunctionDeclarations) > 0 {
					body.Tools = append(body.Tools, geminiToolSpec)
				}
			}
		}
	}
	for _, content := range req.Contents {
		converted, err := contentToGeminiContent(content)
		if err != nil {
			return nil, err
		}
		if len(converted.Parts) == 0 {
			continue
		}
		if len(body.Contents) > 0 && body.Contents[len(body.Contents)-1].Role == converted.Role {
			body.Contents[len(body.Contents)-1].Parts = append(body.Contents[len(body.Contents)-1].Parts, converted.Parts...)
			continue
		}
		body.Contents = append(body.Contents, converted)
	}
	return json.Marshal(body)
}

func contentToGeminiContent(content *llm.Content) (geminiContent, error) {
	if content == nil {
		return geminiContent{}, nil
	}
	role := "user"
	if content.Role == "model" {
		role = "model"
	}
	converted := geminiContent{Role: role}
	for _, part := range content.Parts {
		if part == nil {
			continue
		}
		switch {
		case part.Thought:
			if role != "model" || !partMatchesProtocol(part.PartMetadata, ProtocolGeminiNative) {
				continue
			}
			if part.Text == "" && len(part.ThoughtSignature) == 0 {
				continue
			}
			converted.Parts = append(converted.Parts, geminiPart{
				Text:             part.Text,
				Thought:          true,
				ThoughtSignature: encodeGeminiSignature(part.ThoughtSignature),
			})
		case part.FunctionCall != nil:
			gp := geminiPart{FunctionCall: &geminiFunctionCall{Name: part.FunctionCall.Name, Args: part.FunctionCall.Args}}
			if len(part.ThoughtSignature) > 0 && partMatchesProtocol(part.PartMetadata, ProtocolGeminiNative) {
				gp.ThoughtSignature = encodeGeminiSignature(part.ThoughtSignature)
			}
			converted.Parts = append(converted.Parts, gp)
		case part.Text != "":
			gp := geminiPart{Text: part.Text}
			if len(part.ThoughtSignature) > 0 && partMatchesProtocol(part.PartMetadata, ProtocolGeminiNative) {
				gp.ThoughtSignature = encodeGeminiSignature(part.ThoughtSignature)
			}
			converted.Parts = append(converted.Parts, gp)
		case part.InlineData != nil && isSupportedVisionMIME(strings.ToLower(part.InlineData.MIMEType)):
			if len(part.InlineData.Data) == 0 {
				return geminiContent{}, newError(ErrorCodeProtocolInvalid, "", "", "image content has no bytes")
			}
			converted.Parts = append(converted.Parts, geminiPart{InlineData: &geminiInlineData{
				MIMEType: strings.ToLower(part.InlineData.MIMEType),
				Data:     base64.StdEncoding.EncodeToString(part.InlineData.Data),
			}})
		case part.FileData != nil:
			return geminiContent{}, newError(ErrorCodeProtocolInvalid, "", "", "file content reference is not supported")
		case part.FunctionResponse != nil:
			converted.Parts = append(converted.Parts, geminiPart{FunctionResponse: &geminiFunctionResponse{Name: part.FunctionResponse.Name, Response: part.FunctionResponse.Response}})
		case len(part.ThoughtSignature) > 0 && partMatchesProtocol(part.PartMetadata, ProtocolGeminiNative):
			converted.Parts = append(converted.Parts, geminiPart{ThoughtSignature: encodeGeminiSignature(part.ThoughtSignature)})
		}
	}
	return converted, nil
}

type geminiResponse struct {
	ModelVersion  string               `json:"modelVersion,omitempty"`
	Candidates    []geminiCandidate    `json:"candidates"`
	UsageMetadata *geminiUsageMetadata `json:"usageMetadata,omitempty"`
}

type geminiCandidate struct {
	Content      geminiContent `json:"content"`
	FinishReason string        `json:"finishReason,omitempty"`
}

type geminiUsageMetadata struct {
	PromptTokenCount        int32 `json:"promptTokenCount"`
	CandidatesTokenCount    int32 `json:"candidatesTokenCount"`
	TotalTokenCount         int32 `json:"totalTokenCount"`
	CachedContentTokenCount int32 `json:"cachedContentTokenCount,omitempty"`
	ThoughtsTokenCount      int32 `json:"thoughtsTokenCount,omitempty"`
}

func encodeGeminiSignature(sig []byte) string {
	if len(sig) == 0 {
		return ""
	}
	return base64.StdEncoding.EncodeToString(sig)
}

func decodeGeminiSignature(encoded string) ([]byte, error) {
	if encoded == "" {
		return nil, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, codedError(ErrorCodeProtocolInvalid, err, "model: invalid gemini thoughtSignature base64")
	}
	return decoded, nil
}

func parseGeminiResponse(body []byte) (*llm.LLMResponse, error) {
	var response geminiResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("model: failed to parse gemini response: %w", err)
	}
	if len(response.Candidates) == 0 {
		return nil, codedError(ErrorCodeProtocolInvalid, nil, "model: gemini response had no candidates")
	}
	content := &llm.Content{Role: "model"}
	for _, part := range response.Candidates[0].Content.Parts {
		sig, err := decodeGeminiSignature(part.ThoughtSignature)
		if err != nil {
			return nil, err
		}
		switch {
		case part.Thought:
			if part.Text != "" || len(sig) > 0 {
				content.Parts = append(content.Parts, &llm.Part{
					Text:             part.Text,
					Thought:          true,
					ThoughtSignature: sig,
					PartMetadata:     map[string]any{partMetaProviderProtocol: ProtocolGeminiNative},
				})
			}
		case part.FunctionCall != nil:
			out := &llm.Part{
				FunctionCall:     &llm.FunctionCall{Name: part.FunctionCall.Name, Args: part.FunctionCall.Args},
				ThoughtSignature: sig,
			}
			if len(sig) > 0 {
				out.PartMetadata = map[string]any{partMetaProviderProtocol: ProtocolGeminiNative}
			}
			content.Parts = append(content.Parts, out)
		case part.Text != "" || len(sig) > 0:
			out := &llm.Part{
				Text:             part.Text,
				ThoughtSignature: sig,
			}
			if len(sig) > 0 {
				out.PartMetadata = map[string]any{partMetaProviderProtocol: ProtocolGeminiNative}
			}
			content.Parts = append(content.Parts, out)
		}
	}
	if len(content.Parts) == 0 {
		return nil, codedError(ErrorCodeProtocolInvalid, nil, "model: gemini response had no content")
	}
	var usage *llm.UsageMetadata
	if response.UsageMetadata != nil {
		cached := max(0, response.UsageMetadata.CachedContentTokenCount)
		thoughts := max(0, response.UsageMetadata.ThoughtsTokenCount)
		uncachedIn := max(0, response.UsageMetadata.PromptTokenCount-cached)
		candidates := max(0, response.UsageMetadata.CandidatesTokenCount)
		total := response.UsageMetadata.TotalTokenCount
		if total == 0 {
			total = uncachedIn + cached + candidates + thoughts
		}
		usage = &llm.UsageMetadata{
			PromptTokenCount:        uncachedIn,
			CachedContentTokenCount: cached,
			CandidatesTokenCount:    candidates,
			ThoughtsTokenCount:      thoughts,
			TotalTokenCount:         total,
		}
	}
	complete := response.Candidates[0].FinishReason != "" && response.Candidates[0].FinishReason != "FINISH_REASON_UNSPECIFIED"
	return &llm.LLMResponse{
		Content:       content,
		ModelVersion:  response.ModelVersion,
		UsageMetadata: usage,
		TurnComplete:  complete,
		FinishReason:  geminiFinishReason(response.Candidates[0].FinishReason),
	}, nil
}
