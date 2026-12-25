package imagegen

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/anggasct/aura/internal/platform/model"
)

const defaultGeminiBaseURL = "https://generativelanguage.googleapis.com/v1beta"

type GeminiAdapterOptions struct {
	BaseURL      string
	Model        string
	APIKey       string
	ProviderName string
	SupportsEdit bool
	MaxBodyBytes int64
	HTTPClient   *http.Client
	ExtraHeaders map[string]string
}

type GeminiAdapter struct {
	baseURL      string
	model        string
	apiKey       string
	providerName string
	supportsEdit bool
	maxBodyBytes int64
	client       *http.Client
	extraHeaders map[string]string
}

func NewGeminiAdapter(opts *GeminiAdapterOptions) (*GeminiAdapter, error) {
	if opts == nil {
		return nil, errNilArgument("gemini adapter options")
	}
	if strings.TrimSpace(opts.Model) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "gemini model name is required")
	}
	if opts.HTTPClient == nil {
		return nil, errNilArgument("http client")
	}
	base := strings.TrimSpace(opts.BaseURL)
	if base == "" {
		base = defaultGeminiBaseURL
	} else {
		base = model.NormalizeBaseURL(model.ProtocolGeminiImagen, base)
	}
	provider := strings.TrimSpace(opts.ProviderName)
	if provider == "" {
		provider = "gemini"
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxOutputBytes*DefaultMaxImagesPerReq + responseHeadroomBytes
	}
	return &GeminiAdapter{
		baseURL:      base,
		model:        strings.TrimSpace(opts.Model),
		apiKey:       opts.APIKey,
		providerName: provider,
		supportsEdit: opts.SupportsEdit,
		maxBodyBytes: maxBody,
		client:       opts.HTTPClient,
		extraHeaders: opts.ExtraHeaders,
	}, nil
}

func (a *GeminiAdapter) Protocol() Protocol { return ProtocolGeminiImagen }
func (a *GeminiAdapter) SupportsEdit() bool { return a.supportsEdit }

func (a *GeminiAdapter) usesGenerateContent() bool {
	return strings.HasPrefix(strings.ToLower(a.model), "gemini-")
}

func (a *GeminiAdapter) Generate(ctx context.Context, req *GenerateRequest, refs [][]byte) (*ProviderResponse, error) {
	if req == nil {
		return nil, errNilArgument("generate request")
	}
	if a.usesGenerateContent() || len(refs) > 0 {
		return a.generateContent(ctx, req.Prompt, req.NegativePrompt, req.AspectRatio, req.Size, req.Count, nil, nil, refs)
	}
	return a.predictImagen(ctx, req)
}

func (a *GeminiAdapter) Edit(ctx context.Context, req *EditRequest, srcBytes, maskBytes []byte, refs [][]byte) (*ProviderResponse, error) {
	if req == nil {
		return nil, errNilArgument("edit request")
	}
	if !a.supportsEdit {
		return nil, errorf(ErrorCodeCapabilityUnsupported, "gemini model %q does not support image editing", a.model)
	}
	return a.generateContent(ctx, req.Prompt, req.NegativePrompt, "", req.Size, req.Count, srcBytes, maskBytes, refs)
}

func (a *GeminiAdapter) predictImagen(ctx context.Context, req *GenerateRequest) (*ProviderResponse, error) {
	count := req.Count
	if count <= 0 {
		count = 1
	}
	params := map[string]any{
		"sampleCount": count,
		"aspectRatio": aspectRatioFromSize(req.Size, req.AspectRatio),
	}
	if req.NegativePrompt != "" {
		params["negativePrompt"] = req.NegativePrompt
	}
	if req.Seed != nil {
		params["seed"] = *req.Seed
	}
	payload := map[string]any{
		"instances":  []map[string]any{{"prompt": req.Prompt}},
		"parameters": params,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("imagegen: marshal gemini predict request: %w", err)
	}
	endpoint := model.EndpointURL(a.baseURL, "/models/"+url.PathEscape(a.model)+":predict")
	raw, err := a.doJSON(ctx, endpoint, body)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Predictions []struct {
			BytesBase64Encoded string `json:"bytesBase64Encoded"`
			MIMEType           string `json:"mimeType"`
			Prompt             string `json:"prompt"`
		} `json:"predictions"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, wrapError(ErrorCodeOutputInvalid, "invalid gemini predict response", err)
	}
	if len(resp.Predictions) == 0 {
		return nil, SanitizeProviderRefusal()
	}
	images := make([]RawGeneratedImage, 0, len(resp.Predictions))
	for i, pred := range resp.Predictions {
		decoded, decErr := base64.StdEncoding.DecodeString(pred.BytesBase64Encoded)
		if decErr != nil {
			return nil, wrapError(ErrorCodeOutputInvalid, "invalid base64 image in gemini response", decErr)
		}
		images = append(images, RawGeneratedImage{
			Index:         i,
			Data:          decoded,
			DeclaredMIME:  pred.MIMEType,
			RevisedPrompt: pred.Prompt,
			Seed:          req.Seed,
		})
	}
	return &ProviderResponse{
		Provider: a.providerName,
		Protocol: ProtocolGeminiImagen,
		ModelID:  a.model,
		Images:   images,
	}, nil
}

func (a *GeminiAdapter) generateContent(ctx context.Context, prompt, negativePrompt, aspectRatio, size string, count int, srcBytes, maskBytes []byte, refs [][]byte) (*ProviderResponse, error) {
	parts := make([]map[string]any, 0, 2+len(refs))
	textPrompt := prompt
	if strings.TrimSpace(negativePrompt) != "" {
		textPrompt = textPrompt + "\nAvoid: " + strings.TrimSpace(negativePrompt)
	}
	parts = append(parts, map[string]any{"text": textPrompt})
	if len(srcBytes) > 0 {
		parts = append(parts, map[string]any{
			"inlineData": map[string]any{
				"mimeType": http.DetectContentType(srcBytes),
				"data":     base64.StdEncoding.EncodeToString(srcBytes),
			},
		})
	}
	if len(maskBytes) > 0 {
		parts = append(parts, map[string]any{
			"inlineData": map[string]any{
				"mimeType": http.DetectContentType(maskBytes),
				"data":     base64.StdEncoding.EncodeToString(maskBytes),
			},
		})
	}
	for _, ref := range refs {
		if len(ref) == 0 {
			continue
		}
		parts = append(parts, map[string]any{
			"inlineData": map[string]any{
				"mimeType": http.DetectContentType(ref),
				"data":     base64.StdEncoding.EncodeToString(ref),
			},
		})
	}
	genCfg := map[string]any{
		"responseModalities": []string{"IMAGE"},
	}
	if count > 1 {
		genCfg["candidateCount"] = count
	}
	if ar := aspectRatioFromSize(size, aspectRatio); ar != "" {
		genCfg["imageConfig"] = map[string]any{"aspectRatio": ar}
	}
	payload := map[string]any{
		"contents":         []map[string]any{{"role": "user", "parts": parts}},
		"generationConfig": genCfg,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("imagegen: marshal gemini generateContent request: %w", err)
	}
	endpoint := model.EndpointURL(a.baseURL, "/models/"+url.PathEscape(a.model)+":generateContent")
	raw, err := a.doJSON(ctx, endpoint, body)
	if err != nil {
		return nil, err
	}
	var resp struct {
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
		Candidates []struct {
			FinishReason string `json:"finishReason"`
			Content      struct {
				Parts []struct {
					Text       string `json:"text"`
					InlineData *struct {
						MIMEType string `json:"mimeType"`
						Data     string `json:"data"`
					} `json:"inlineData"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		UsageMetadata json.RawMessage `json:"usageMetadata"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, wrapError(ErrorCodeOutputInvalid, "invalid gemini generateContent response", err)
	}
	if resp.PromptFeedback.BlockReason != "" {
		return nil, SanitizeProviderRefusal()
	}
	var images []RawGeneratedImage
	for _, cand := range resp.Candidates {
		if cand.FinishReason == "SAFETY" || cand.FinishReason == "IMAGE_SAFETY" || cand.FinishReason == "PROHIBITED_CONTENT" {
			return nil, SanitizeProviderRefusal()
		}
		for _, p := range cand.Content.Parts {
			if p.InlineData == nil || p.InlineData.Data == "" {
				continue
			}
			decoded, decErr := base64.StdEncoding.DecodeString(p.InlineData.Data)
			if decErr != nil {
				return nil, wrapError(ErrorCodeOutputInvalid, "invalid base64 image in gemini response", decErr)
			}
			images = append(images, RawGeneratedImage{
				Index:        len(images),
				Data:         decoded,
				DeclaredMIME: p.InlineData.MIMEType,
			})
		}
	}
	if len(images) == 0 {
		return nil, SanitizeProviderRefusal()
	}
	return &ProviderResponse{
		Provider:  a.providerName,
		Protocol:  ProtocolGeminiImagen,
		ModelID:   a.model,
		Images:    images,
		UsageJSON: resp.UsageMetadata,
	}, nil
}

func (a *GeminiAdapter) doJSON(ctx context.Context, endpoint string, body []byte) ([]byte, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("imagegen: build gemini request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if a.apiKey != "" {
		httpReq.Header.Set("x-goog-api-key", a.apiKey)
	}
	for k, v := range a.extraHeaders {
		httpReq.Header.Set(k, v)
	}
	resp, err := a.client.Do(httpReq)
	if err != nil {
		if isContextCancellation(ctx, err) {
			return nil, wrapError(ErrorCodeTurnCancelled, "image generation cancelled", err)
		}
		return nil, &providerHTTPError{Code: ErrorCodeOverloaded, Retryable: true, Detail: "gemini request failed"}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := readBoundedBody(resp.Body, maxErrorBodyBytes)
		return nil, classifyHTTPStatus(resp.StatusCode, resp.Header, isGeminiSafetyError(errBody))
	}
	return readBoundedBody(resp.Body, a.maxBodyBytes)
}

func isGeminiSafetyError(body []byte) bool {
	var parsed struct {
		Error struct {
			Status  string `json:"status"`
			Details []struct {
				Reason string `json:"reason"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return false
	}
	for _, d := range parsed.Error.Details {
		if d.Reason == "SAFETY" || d.Reason == "IMAGE_SAFETY" || d.Reason == "PROHIBITED_CONTENT" {
			return true
		}
	}
	return false
}
