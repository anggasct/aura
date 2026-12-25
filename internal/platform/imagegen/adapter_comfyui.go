package imagegen

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/model"
)

const (
	defaultComfyUIPollInterval = 250 * time.Millisecond
	comfyUIInterruptTimeout    = 3 * time.Second
)

type ComfyUIAdapterOptions struct {
	BaseURL          string
	Model            string
	APIKey           string
	ProviderName     string
	GenerateTemplate []byte
	EditTemplate     []byte
	PollInterval     time.Duration
	MaxBodyBytes     int64
	HTTPClient       *http.Client
	ExtraHeaders     map[string]string
}

type ComfyUIAdapter struct {
	baseURL          string
	model            string
	apiKey           string
	providerName     string
	generateTemplate string
	editTemplate     string
	pollInterval     time.Duration
	maxBodyBytes     int64
	client           *http.Client
	extraHeaders     map[string]string
}

func NewComfyUIAdapter(opts *ComfyUIAdapterOptions) (*ComfyUIAdapter, error) {
	if opts == nil {
		return nil, errNilArgument("comfyui adapter options")
	}
	if strings.TrimSpace(opts.BaseURL) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "comfyui base_url is required")
	}
	if opts.HTTPClient == nil {
		return nil, errNilArgument("http client")
	}
	if len(opts.GenerateTemplate) > 0 {
		if err := ValidateComfyUITemplateJSON(opts.GenerateTemplate); err != nil {
			return nil, wrapError(ErrorCodeInvalidArgument, "invalid comfyui generate template", err)
		}
	}
	if len(opts.EditTemplate) > 0 {
		if err := ValidateComfyUITemplateJSON(opts.EditTemplate); err != nil {
			return nil, wrapError(ErrorCodeInvalidArgument, "invalid comfyui edit template", err)
		}
	}
	poll := opts.PollInterval
	if poll <= 0 {
		poll = defaultComfyUIPollInterval
	}
	provider := strings.TrimSpace(opts.ProviderName)
	if provider == "" {
		provider = "comfyui"
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxOutputBytes + responseHeadroomBytes
	}
	return &ComfyUIAdapter{
		baseURL:          model.NormalizeBaseURL(model.ProtocolComfyUI, opts.BaseURL),
		model:            strings.TrimSpace(opts.Model),
		apiKey:           opts.APIKey,
		providerName:     provider,
		generateTemplate: string(opts.GenerateTemplate),
		editTemplate:     string(opts.EditTemplate),
		pollInterval:     poll,
		maxBodyBytes:     maxBody,
		client:           opts.HTTPClient,
		extraHeaders:     opts.ExtraHeaders,
	}, nil
}

func (a *ComfyUIAdapter) Protocol() Protocol { return ProtocolComfyUI }
func (a *ComfyUIAdapter) SupportsEdit() bool { return a.editTemplate != "" }

func (a *ComfyUIAdapter) Generate(ctx context.Context, req *GenerateRequest, _ [][]byte) (*ProviderResponse, error) {
	if req == nil {
		return nil, errNilArgument("generate request")
	}
	if a.generateTemplate == "" {
		return nil, errorf(ErrorCodeCapabilityUnsupported, "comfyui generate workflow template is not configured")
	}
	w, h := parseSizeDimensions(req.Size)
	seed := int64(0)
	if req.Seed != nil {
		seed = *req.Seed
	}
	workflow, err := renderComfyUITemplate(a.generateTemplate, map[string]string{
		"{{prompt}}":          req.Prompt,
		"{{negative_prompt}}": req.NegativePrompt,
		"{{width}}":           strconv.Itoa(w),
		"{{height}}":          strconv.Itoa(h),
		"{{seed}}":            strconv.FormatInt(seed, 10),
		"{{input_image}}":     "",
		"{{mask_image}}":      "",
	})
	if err != nil {
		return nil, err
	}
	return a.executeWorkflow(ctx, workflow, req.Seed)
}

func (a *ComfyUIAdapter) Edit(ctx context.Context, req *EditRequest, srcBytes, maskBytes []byte, _ [][]byte) (*ProviderResponse, error) {
	if req == nil {
		return nil, errNilArgument("edit request")
	}
	if a.editTemplate == "" {
		return nil, errorf(ErrorCodeCapabilityUnsupported, "comfyui edit workflow template is not configured")
	}
	if len(srcBytes) == 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "source image bytes are required for comfyui edit")
	}
	inputName, err := a.uploadImage(ctx, "source.png", srcBytes)
	if err != nil {
		return nil, err
	}
	maskName := ""
	if len(maskBytes) > 0 {
		maskName, err = a.uploadImage(ctx, "mask.png", maskBytes)
		if err != nil {
			return nil, err
		}
	}
	w, h := parseSizeDimensions(req.Size)
	seed := int64(0)
	if req.Seed != nil {
		seed = *req.Seed
	}
	workflow, err := renderComfyUITemplate(a.editTemplate, map[string]string{
		"{{prompt}}":          req.Prompt,
		"{{negative_prompt}}": req.NegativePrompt,
		"{{width}}":           strconv.Itoa(w),
		"{{height}}":          strconv.Itoa(h),
		"{{seed}}":            strconv.FormatInt(seed, 10),
		"{{input_image}}":     inputName,
		"{{mask_image}}":      maskName,
	})
	if err != nil {
		return nil, err
	}
	return a.executeWorkflow(ctx, workflow, req.Seed)
}

func renderComfyUITemplate(tmpl string, values map[string]string) (json.RawMessage, error) {
	pairs := make([]string, 0, len(allowedPlaceholders)*2)
	for _, token := range allowedPlaceholders {
		val := values[token]
		quoted, err := json.Marshal(val)
		if err != nil {
			return nil, err
		}
		inner := string(quoted[1 : len(quoted)-1])
		pairs = append(pairs, token, inner)
	}
	rendered := strings.NewReplacer(pairs...).Replace(tmpl)
	if !json.Valid([]byte(rendered)) {
		return nil, errorf(ErrorCodeInvalidArgument, "rendered comfyui workflow is not valid JSON")
	}
	return json.RawMessage(rendered), nil
}

func (a *ComfyUIAdapter) uploadImage(ctx context.Context, filename string, data []byte) (string, error) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, err := writer.CreateFormFile("image", filename)
	if err != nil {
		return "", err
	}
	if _, err := part.Write(data); err != nil {
		return "", err
	}
	if err := writer.WriteField("overwrite", "true"); err != nil {
		return "", err
	}
	if err := writer.Close(); err != nil {
		return "", err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, model.EndpointURL(a.baseURL, "/upload/image"), &buf)
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", writer.FormDataContentType())
	a.applyHeaders(httpReq)
	resp, err := a.client.Do(httpReq)
	if err != nil {
		if isContextCancellation(ctx, err) {
			return "", wrapError(ErrorCodeTurnCancelled, "comfyui upload cancelled", err)
		}
		return "", &providerHTTPError{Code: ErrorCodeOverloaded, Retryable: true, Detail: "comfyui upload failed"}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", classifyHTTPStatus(resp.StatusCode, resp.Header, false)
	}
	raw, err := readBoundedBody(resp.Body, maxErrorBodyBytes)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || strings.TrimSpace(parsed.Name) == "" {
		return "", errorf(ErrorCodeOutputInvalid, "invalid comfyui upload response")
	}
	return parsed.Name, nil
}

func (a *ComfyUIAdapter) executeWorkflow(ctx context.Context, workflow json.RawMessage, seed *int64) (*ProviderResponse, error) {
	body, err := json.Marshal(map[string]any{"prompt": workflow})
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, model.EndpointURL(a.baseURL, "/prompt"), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	a.applyHeaders(httpReq)
	resp, err := a.client.Do(httpReq)
	if err != nil {
		if isContextCancellation(ctx, err) {
			return nil, wrapError(ErrorCodeTurnCancelled, "comfyui prompt submission cancelled", err)
		}
		return nil, &providerHTTPError{Code: ErrorCodeOverloaded, Retryable: true, Detail: "comfyui prompt submission failed"}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, classifyHTTPStatus(resp.StatusCode, resp.Header, false)
	}
	raw, err := readBoundedBody(resp.Body, maxErrorBodyBytes)
	if err != nil {
		return nil, err
	}
	var queued struct {
		PromptID string `json:"prompt_id"`
	}
	if err := json.Unmarshal(raw, &queued); err != nil || strings.TrimSpace(queued.PromptID) == "" {
		return nil, errorf(ErrorCodeOutputInvalid, "invalid comfyui prompt response")
	}

	outputs, err := a.pollHistory(ctx, queued.PromptID)
	if err != nil {
		return nil, err
	}
	images := make([]RawGeneratedImage, 0, len(outputs))
	for i, out := range outputs {
		imgBytes, mimeType, fetchErr := a.fetchOutput(ctx, out.Filename, out.Subfolder, out.Type)
		if fetchErr != nil {
			return nil, fetchErr
		}
		images = append(images, RawGeneratedImage{
			Index:           i,
			Data:            imgBytes,
			DeclaredMIME:    mimeType,
			Seed:            seed,
			ProviderImageID: queued.PromptID,
		})
	}
	return &ProviderResponse{
		Provider:        a.providerName,
		Protocol:        ProtocolComfyUI,
		ModelID:         a.model,
		ProviderUsageID: queued.PromptID,
		Images:          images,
	}, nil
}

type comfyOutputRef struct {
	Filename  string `json:"filename"`
	Subfolder string `json:"subfolder"`
	Type      string `json:"type"`
}

func (a *ComfyUIAdapter) pollHistory(ctx context.Context, promptID string) ([]comfyOutputRef, error) {
	ticker := time.NewTicker(a.pollInterval)
	defer ticker.Stop()

	for {
		refs, ready, err := a.checkHistoryOnce(ctx, promptID)
		if err != nil {
			if isContextCancellation(ctx, err) {
				a.sendInterrupt(context.WithoutCancel(ctx))
				return nil, wrapError(ErrorCodeTurnCancelled, "comfyui generation cancelled", err)
			}
			return nil, err
		}
		if ready {
			if len(refs) == 0 {
				return nil, errorf(ErrorCodeOutputInvalid, "comfyui workflow completed without image outputs")
			}
			return refs, nil
		}
		select {
		case <-ctx.Done():
			a.sendInterrupt(context.WithoutCancel(ctx))
			return nil, wrapError(ErrorCodeTurnCancelled, "comfyui generation cancelled", ctx.Err())
		case <-ticker.C:
		}
	}
}

func (a *ComfyUIAdapter) checkHistoryOnce(ctx context.Context, promptID string) ([]comfyOutputRef, bool, error) {
	endpoint := model.EndpointURL(a.baseURL, "/history/"+url.PathEscape(promptID))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return nil, false, err
	}
	a.applyHeaders(httpReq)
	resp, err := a.client.Do(httpReq)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false, classifyHTTPStatus(resp.StatusCode, resp.Header, false)
	}
	raw, err := readBoundedBody(resp.Body, maxErrorBodyBytes)
	if err != nil {
		return nil, false, err
	}
	var history map[string]struct {
		Outputs map[string]struct {
			Images []comfyOutputRef `json:"images"`
		} `json:"outputs"`
	}
	if err := json.Unmarshal(raw, &history); err != nil {
		return nil, false, wrapError(ErrorCodeOutputInvalid, "invalid comfyui history response", err)
	}
	entry, ok := history[promptID]
	if !ok {
		return nil, false, nil
	}
	var refs []comfyOutputRef
	for _, nodeOut := range entry.Outputs {
		refs = append(refs, nodeOut.Images...)
	}
	return refs, true, nil
}

func (a *ComfyUIAdapter) fetchOutput(ctx context.Context, filename, subfolder, folderType string) (data []byte, mimeType string, err error) {
	q := url.Values{}
	q.Set("filename", filename)
	if subfolder != "" {
		q.Set("subfolder", subfolder)
	}
	if folderType != "" {
		q.Set("type", folderType)
	}
	endpoint := model.EndpointURL(a.baseURL, "/view?"+q.Encode())
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return nil, "", err
	}
	a.applyHeaders(httpReq)
	resp, err := a.client.Do(httpReq)
	if err != nil {
		if isContextCancellation(ctx, err) {
			return nil, "", wrapError(ErrorCodeTurnCancelled, "comfyui output fetch cancelled", err)
		}
		return nil, "", &providerHTTPError{Code: ErrorCodeOverloaded, Retryable: true, Detail: "comfyui output fetch failed"}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", classifyHTTPStatus(resp.StatusCode, resp.Header, false)
	}
	data, err = readBoundedBody(resp.Body, a.maxBodyBytes)
	if err != nil {
		return nil, "", err
	}
	return data, resp.Header.Get("Content-Type"), nil
}

func (a *ComfyUIAdapter) sendInterrupt(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, comfyUIInterruptTimeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, model.EndpointURL(a.baseURL, "/interrupt"), http.NoBody)
	if err != nil {
		return
	}
	a.applyHeaders(httpReq)
	resp, err := a.client.Do(httpReq)
	if err != nil {
		return
	}
	_ = resp.Body.Close()
}

func (a *ComfyUIAdapter) applyHeaders(httpReq *http.Request) {
	if a.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+a.apiKey)
	}
	for k, v := range a.extraHeaders {
		httpReq.Header.Set(k, v)
	}
}
