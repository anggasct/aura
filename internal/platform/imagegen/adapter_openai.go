package imagegen

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/model"
)

const defaultOpenAIBaseURL = "https://api.openai.com/v1"

type OpenAIAdapterOptions struct {
	Protocol     Protocol
	BaseURL      string
	Model        string
	APIKey       string
	ProviderName string
	SupportsEdit bool
	MaxBodyBytes int64
	HTTPClient   *http.Client
	ExtraHeaders map[string]string
}

type OpenAIAdapter struct {
	protocol     Protocol
	baseURL      string
	model        string
	apiKey       string
	providerName string
	supportsEdit bool
	maxBodyBytes int64
	client       *http.Client
	extraHeaders map[string]string
}

func NewOpenAIAdapter(opts *OpenAIAdapterOptions) (*OpenAIAdapter, error) {
	if opts == nil {
		return nil, errNilArgument("openai adapter options")
	}
	if strings.TrimSpace(opts.Model) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "openai image model name is required")
	}
	if opts.HTTPClient == nil {
		return nil, errNilArgument("http client")
	}
	proto := opts.Protocol
	if proto == "" {
		proto = ProtocolOpenAIImages
	}
	base := strings.TrimSpace(opts.BaseURL)
	if base == "" {
		base = defaultOpenAIBaseURL
	} else {
		base = model.NormalizeBaseURL(string(proto), base)
	}
	provider := strings.TrimSpace(opts.ProviderName)
	if provider == "" {
		if proto == ProtocolOpenAICompat {
			provider = "openai_compat"
		} else {
			provider = "openai"
		}
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxOutputBytes*DefaultMaxImagesPerReq + responseHeadroomBytes
	}
	return &OpenAIAdapter{
		protocol:     proto,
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

func (a *OpenAIAdapter) Protocol() Protocol { return a.protocol }
func (a *OpenAIAdapter) SupportsEdit() bool { return a.supportsEdit }

func (a *OpenAIAdapter) Generate(ctx context.Context, req *GenerateRequest, _ [][]byte) (*ProviderResponse, error) {
	if req == nil {
		return nil, errNilArgument("generate request")
	}
	count := req.Count
	if count <= 0 {
		count = 1
	}
	payload := map[string]any{
		"model":  a.model,
		"prompt": req.Prompt,
		"n":      count,
	}
	if req.Size != "" {
		payload["size"] = req.Size
	}
	if a.protocol == ProtocolOpenAIImages {
		payload["output_format"] = "png"
		if req.Quality != "" {
			payload["quality"] = mapOpenAIQuality(req.Quality)
		}
		if req.Background != "" {
			payload["background"] = req.Background
		}
	} else {
		payload["response_format"] = "b64_json"
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("imagegen: marshal openai generate request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, model.EndpointURL(a.baseURL, "/images/generations"), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("imagegen: build openai generate request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	return a.doRequest(ctx, httpReq, req.Seed)
}

func (a *OpenAIAdapter) Edit(ctx context.Context, req *EditRequest, srcBytes, maskBytes []byte, refs [][]byte) (*ProviderResponse, error) {
	if req == nil {
		return nil, errNilArgument("edit request")
	}
	if !a.supportsEdit {
		return nil, errorf(ErrorCodeCapabilityUnsupported, "model %q does not support image editing", a.model)
	}
	if len(srcBytes) == 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "source image bytes are required for edit")
	}
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.WriteField("model", a.model); err != nil {
		return nil, err
	}
	if err := writer.WriteField("prompt", req.Prompt); err != nil {
		return nil, err
	}
	count := req.Count
	if count <= 0 {
		count = 1
	}
	if err := writer.WriteField("n", strconv.Itoa(count)); err != nil {
		return nil, err
	}
	if req.Size != "" {
		if err := writer.WriteField("size", req.Size); err != nil {
			return nil, err
		}
	}
	if a.protocol == ProtocolOpenAIImages {
		if err := writer.WriteField("output_format", "png"); err != nil {
			return nil, err
		}
		if req.Quality != "" {
			if err := writer.WriteField("quality", mapOpenAIQuality(req.Quality)); err != nil {
				return nil, err
			}
		}
		if req.Background != "" {
			if err := writer.WriteField("background", req.Background); err != nil {
				return nil, err
			}
		}
	} else {
		if err := writer.WriteField("response_format", "b64_json"); err != nil {
			return nil, err
		}
	}
	srcField := "image[]"
	if a.protocol == ProtocolOpenAICompat && len(refs) == 0 {
		srcField = "image"
	}
	part, err := writer.CreateFormFile(srcField, "source.png")
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(srcBytes); err != nil {
		return nil, err
	}
	for i, ref := range refs {
		if len(ref) == 0 {
			continue
		}
		refPart, err := writer.CreateFormFile("image[]", fmt.Sprintf("ref-%d.png", i))
		if err != nil {
			return nil, err
		}
		if _, err := refPart.Write(ref); err != nil {
			return nil, err
		}
	}
	if len(maskBytes) > 0 {
		maskPart, err := writer.CreateFormFile("mask", "mask.png")
		if err != nil {
			return nil, err
		}
		if _, err := maskPart.Write(maskBytes); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, model.EndpointURL(a.baseURL, "/images/edits"), &buf)
	if err != nil {
		return nil, fmt.Errorf("imagegen: build openai edit request: %w", err)
	}
	httpReq.Header.Set("Content-Type", writer.FormDataContentType())
	return a.doRequest(ctx, httpReq, req.Seed)
}

func (a *OpenAIAdapter) doRequest(ctx context.Context, httpReq *http.Request, seed *int64) (*ProviderResponse, error) {
	if a.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+a.apiKey)
	}
	for k, v := range a.extraHeaders {
		httpReq.Header.Set(k, v)
	}
	resp, err := a.client.Do(httpReq)
	if err != nil {
		if isContextCancellation(ctx, err) {
			return nil, wrapError(ErrorCodeTurnCancelled, "image generation cancelled", err)
		}
		return nil, &providerHTTPError{Code: ErrorCodeOverloaded, Retryable: true, Detail: "openai image request failed"}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := readBoundedBody(resp.Body, maxErrorBodyBytes)
		return nil, classifyHTTPStatus(resp.StatusCode, resp.Header, isOpenAISafetyError(errBody))
	}
	raw, err := readBoundedBody(resp.Body, a.maxBodyBytes)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Created int64 `json:"created"`
		Data    []struct {
			B64JSON       string `json:"b64_json"`
			RevisedPrompt string `json:"revised_prompt"`
		} `json:"data"`
		Usage json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, wrapError(ErrorCodeOutputInvalid, "invalid openai images response", err)
	}
	if len(parsed.Data) == 0 {
		return nil, errorf(ErrorCodeOutputInvalid, "openai images response returned no images")
	}
	images := make([]RawGeneratedImage, 0, len(parsed.Data))
	for i, item := range parsed.Data {
		if item.B64JSON == "" {
			return nil, errorf(ErrorCodeOutputInvalid, "openai images response omitted b64_json image data")
		}
		decoded, decErr := base64.StdEncoding.DecodeString(item.B64JSON)
		if decErr != nil {
			return nil, wrapError(ErrorCodeOutputInvalid, "invalid base64 image in openai response", decErr)
		}
		images = append(images, RawGeneratedImage{
			Index:         i,
			Data:          decoded,
			RevisedPrompt: item.RevisedPrompt,
			Seed:          seed,
		})
	}
	return &ProviderResponse{
		Provider:  a.providerName,
		Protocol:  a.protocol,
		ModelID:   a.model,
		Images:    images,
		UsageJSON: parsed.Usage,
	}, nil
}

func mapOpenAIQuality(q Quality) string {
	switch q {
	case QualityDraft:
		return "low"
	case QualityHigh:
		return "high"
	default:
		return "medium"
	}
}

func isOpenAISafetyError(body []byte) bool {
	var parsed struct {
		Error struct {
			Code string `json:"code"`
			Type string `json:"type"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return false
	}
	return parsed.Error.Code == "content_policy_violation" || parsed.Error.Code == "moderation_blocked"
}
