package embedding

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
)

type Role string

const (
	RoleQuery    Role = "query"
	RoleDocument Role = "document"

	defaultRequestTimeout = 60 * time.Second
	maxBytesPerValue      = 40
	responseSlackBytes    = 1 << 20
	maxProviderBatch      = MaxBatchSize
	maxGeminiBatchSize    = 100
)

type Client struct {
	http            *http.Client
	apiStyle        string
	url             string
	credential      string
	model           string
	dimensions      int
	dimensionsField string
	omitDimensions  bool
	roleStyle       string
	queryPrefix     string
	documentPrefix  string
	timeout         time.Duration
}

var _ Provider = (*Client)(nil)

func New(cfg *Config, credential string, resolver egress.Resolver) (*Client, error) {
	if cfg == nil {
		return nil, Errorf(ErrorCodeConfigInvalid, "embedding configuration must not be nil")
	}
	apiStyle, err := normalizeAPIStyle(cfg.APIStyle)
	if err != nil {
		return nil, err
	}
	endpoint, err := egress.ParseServiceEndpoint(cfg.BaseURL)
	if err != nil {
		return nil, Errorf(ErrorCodeConfigInvalid, "%v", err)
	}
	if endpoint.Loopback {
		return newClient(cfg, apiStyle, endpoint, credential, newLoopbackClient(endpoint)), nil
	}
	return newClient(cfg, apiStyle, endpoint, credential, newRemoteClient(resolver)), nil
}

func normalizeAPIStyle(style string) (string, error) {
	switch style {
	case "", APIStyleOpenAI:
		return APIStyleOpenAI, nil
	case APIStyleGemini:
		return APIStyleGemini, nil
	case APIStyleOllama:
		return APIStyleOllama, nil
	default:
		return "", Errorf(ErrorCodeConfigInvalid, "embedding api_style must be openai, gemini or ollama")
	}
}

func newClient(cfg *Config, apiStyle string, endpoint egress.ServiceEndpoint, credential string, httpClient *http.Client) *Client {
	return &Client{
		http:            httpClient,
		apiStyle:        apiStyle,
		url:             endpointURL(apiStyle, endpoint, cfg.Model),
		credential:      credential,
		model:           cfg.Model,
		dimensions:      cfg.Dimensions,
		dimensionsField: cfg.DimensionsField,
		omitDimensions:  cfg.OmitDimensions,
		roleStyle:       cfg.RoleStyle,
		queryPrefix:     cfg.QueryPrefix,
		documentPrefix:  cfg.DocumentPrefix,
		timeout:         defaultRequestTimeout,
	}
}

func endpointURL(apiStyle string, endpoint egress.ServiceEndpoint, model string) string {
	base := strings.TrimRight(endpoint.URL(), "/")
	switch apiStyle {
	case APIStyleGemini:
		cleanModel := strings.TrimPrefix(model, "models/")
		if strings.HasSuffix(base, "/v1beta") {
			return base + "/models/" + url.PathEscape(cleanModel) + ":batchEmbedContents"
		}
		return base + "/v1beta/models/" + url.PathEscape(cleanModel) + ":batchEmbedContents"
	case APIStyleOllama:
		return base + "/api/embed"
	default:
		return base + "/embeddings"
	}
}

func (c *Client) ModelID() string {
	if c == nil {
		return ""
	}
	return c.model
}

func (c *Client) Dimensions() int {
	if c == nil {
		return 0
	}
	return c.dimensions
}

func (c *Client) Embed(ctx context.Context, role Role, texts []string) ([][]float32, error) {
	input, err := c.input(role, texts)
	if err != nil {
		return nil, err
	}
	if c.apiStyle == APIStyleGemini && len(input) > maxGeminiBatchSize {
		all := make([][]float32, 0, len(input))
		for start := 0; start < len(input); start += maxGeminiBatchSize {
			if err := ctx.Err(); err != nil {
				return nil, fault.Wrap(ErrorCodeRequestFailed, "the request to the embedding provider was cancelled", err)
			}
			end := min(start+maxGeminiBatchSize, len(input))
			chunk, err := c.embedBatch(ctx, role, input[start:end])
			if err != nil {
				return nil, err
			}
			all = append(all, chunk...)
		}
		return all, nil
	}
	return c.embedBatch(ctx, role, input)
}

func (c *Client) embedBatch(ctx context.Context, role Role, input []string) ([][]float32, error) {
	body, err := c.requestBody(role, input)
	if err != nil {
		return nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, Errorf(ErrorCodeRequestInvalid, "the embedding request could not be built")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	if c.credential != "" {
		if c.apiStyle == APIStyleGemini {
			request.Header.Set("x-goog-api-key", c.credential)
		} else {
			request.Header.Set("Authorization", "Bearer "+c.credential)
		}
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, wrapTransportError(err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, Errorf(ErrorCodeStatusRejected, "the embedding provider answered with status %d", response.StatusCode)
	}
	limit := int64(len(input))*int64(c.dimensions)*maxBytesPerValue + responseSlackBytes
	raw, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, fault.Wrap(ErrorCodeRequestFailed, "the embedding response could not be read", err)
	}
	if int64(len(raw)) > limit {
		return nil, Errorf(ErrorCodeResponseInvalid, "the embedding response is larger than the request allows")
	}
	return c.decode(raw, len(input))
}

func wrapTransportError(err error) error {
	if _, coded := fault.CodeOf[ErrorCode](err); coded {
		return err
	}
	if _, denied := fault.CodeOf[egress.ErrorCode](err); denied {
		return fault.Wrap(ErrorCodeDestinationDenied, "the embedding destination is not permitted", err)
	}
	return fault.Wrap(ErrorCodeRequestFailed, "the request to the embedding provider failed", err)
}

func (c *Client) input(role Role, texts []string) ([]string, error) {
	if role != RoleQuery && role != RoleDocument {
		return nil, Errorf(ErrorCodeRequestInvalid, "role must be query or document")
	}
	if len(texts) == 0 || len(texts) > maxProviderBatch {
		return nil, Errorf(ErrorCodeRequestInvalid, "an embedding request carries between 1 and %d texts", maxProviderBatch)
	}
	prefix := ""
	if c.roleStyle == RoleStylePrefix {
		prefix = c.documentPrefix
		if role == RoleQuery {
			prefix = c.queryPrefix
		}
	}
	input := make([]string, len(texts))
	for i, text := range texts {
		if text == "" {
			return nil, Errorf(ErrorCodeRequestInvalid, "an embedding input must not be empty")
		}
		input[i] = prefix + text
	}
	return input, nil
}

type geminiEmbedPart struct {
	Text string `json:"text"`
}

type geminiEmbedContent struct {
	Parts []geminiEmbedPart `json:"parts"`
}

type geminiEmbedRequestItem struct {
	Model                string             `json:"model"`
	Content              geminiEmbedContent `json:"content"`
	TaskType             string             `json:"taskType"`
	OutputDimensionality int                `json:"outputDimensionality,omitempty"`
}

type geminiBatchEmbedRequest struct {
	Requests []geminiEmbedRequestItem `json:"requests"`
}

func (c *Client) requestBody(role Role, input []string) ([]byte, error) {
	switch c.apiStyle {
	case APIStyleGemini:
		taskType := "RETRIEVAL_DOCUMENT"
		if role == RoleQuery {
			taskType = "RETRIEVAL_QUERY"
		}
		modelName := "models/" + strings.TrimPrefix(c.model, "models/")
		requests := make([]geminiEmbedRequestItem, len(input))
		for i, text := range input {
			item := geminiEmbedRequestItem{
				Model:    modelName,
				Content:  geminiEmbedContent{Parts: []geminiEmbedPart{{Text: text}}},
				TaskType: taskType,
			}
			if !c.omitDimensions {
				item.OutputDimensionality = c.dimensions
			}
			requests[i] = item
		}
		body, err := json.Marshal(geminiBatchEmbedRequest{Requests: requests})
		if err != nil {
			return nil, Errorf(ErrorCodeRequestInvalid, "the embedding request could not be encoded")
		}
		return body, nil
	case APIStyleOllama:
		payload := map[string]any{
			"model":    c.model,
			"input":    input,
			"truncate": true,
		}
		if !c.omitDimensions && c.dimensionsField != "" {
			payload[c.dimensionsField] = c.dimensions
		}
		body, err := json.Marshal(payload)
		if err != nil {
			return nil, Errorf(ErrorCodeRequestInvalid, "the embedding request could not be encoded")
		}
		return body, nil
	default:
		payload := map[string]any{
			"model": c.model,
			"input": input,
		}
		if !c.omitDimensions && c.dimensionsField != "" {
			payload[c.dimensionsField] = c.dimensions
		}
		if c.roleStyle == RoleStyleInputType {
			payload["input_type"] = string(role)
		}
		body, err := json.Marshal(payload)
		if err != nil {
			return nil, Errorf(ErrorCodeRequestInvalid, "the embedding request could not be encoded")
		}
		return body, nil
	}
}

type embeddingResponse struct {
	Data []embeddingItem `json:"data"`
}

type embeddingItem struct {
	Index     *int      `json:"index"`
	Embedding []float64 `json:"embedding"`
}

type geminiBatchEmbedResponse struct {
	Embeddings []geminiEmbeddingValues `json:"embeddings"`
}

type geminiEmbeddingValues struct {
	Values []float64 `json:"values"`
}

type ollamaEmbedResponse struct {
	Embeddings [][]float64 `json:"embeddings"`
}

func (c *Client) decode(raw []byte, want int) ([][]float32, error) {
	switch c.apiStyle {
	case APIStyleGemini:
		return c.decodeGemini(raw, want)
	case APIStyleOllama:
		return c.decodeOllama(raw, want)
	default:
		return c.decodeOpenAI(raw, want)
	}
}

func (c *Client) decodeOpenAI(raw []byte, want int) ([][]float32, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	var parsed embeddingResponse
	if err := decoder.Decode(&parsed); err != nil {
		return nil, Errorf(ErrorCodeResponseInvalid, "the embedding response is not the expected JSON")
	}
	if decoder.More() {
		return nil, Errorf(ErrorCodeResponseInvalid, "the embedding response has trailing content")
	}
	if len(parsed.Data) != want {
		return nil, Errorf(ErrorCodeResponseInvalid, "the provider returned %d vectors for %d inputs", len(parsed.Data), want)
	}
	vectors := make([][]float32, want)
	for i := range parsed.Data {
		item := &parsed.Data[i]
		if item.Index != nil && *item.Index != i {
			return nil, Errorf(ErrorCodeResponseInvalid, "the provider returned vectors out of order")
		}
		vector, err := c.vector(item.Embedding)
		if err != nil {
			return nil, err
		}
		vectors[i] = vector
	}
	return vectors, nil
}

func (c *Client) decodeGemini(raw []byte, want int) ([][]float32, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	var parsed geminiBatchEmbedResponse
	if err := decoder.Decode(&parsed); err != nil {
		return nil, Errorf(ErrorCodeResponseInvalid, "the embedding response is not the expected JSON")
	}
	if decoder.More() {
		return nil, Errorf(ErrorCodeResponseInvalid, "the embedding response has trailing content")
	}
	if len(parsed.Embeddings) != want {
		return nil, Errorf(ErrorCodeResponseInvalid, "the provider returned %d vectors for %d inputs", len(parsed.Embeddings), want)
	}
	vectors := make([][]float32, want)
	for i := range parsed.Embeddings {
		vector, err := c.vector(parsed.Embeddings[i].Values)
		if err != nil {
			return nil, err
		}
		vectors[i] = vector
	}
	return vectors, nil
}

func (c *Client) decodeOllama(raw []byte, want int) ([][]float32, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	var parsed ollamaEmbedResponse
	if err := decoder.Decode(&parsed); err != nil {
		return nil, Errorf(ErrorCodeResponseInvalid, "the embedding response is not the expected JSON")
	}
	if decoder.More() {
		return nil, Errorf(ErrorCodeResponseInvalid, "the embedding response has trailing content")
	}
	if len(parsed.Embeddings) != want {
		return nil, Errorf(ErrorCodeResponseInvalid, "the provider returned %d vectors for %d inputs", len(parsed.Embeddings), want)
	}
	vectors := make([][]float32, want)
	for i := range parsed.Embeddings {
		vector, err := c.vector(parsed.Embeddings[i])
		if err != nil {
			return nil, err
		}
		vectors[i] = vector
	}
	return vectors, nil
}

func (c *Client) vector(values []float64) ([]float32, error) {
	if len(values) != c.dimensions {
		return nil, Errorf(ErrorCodeResponseInvalid, "a vector has %d values, want %d", len(values), c.dimensions)
	}
	vector := make([]float32, len(values))
	nonZero := false
	for i, value := range values {
		narrowed := float32(value)
		if math.IsNaN(value) || math.IsInf(value, 0) || math.IsInf(float64(narrowed), 0) {
			return nil, Errorf(ErrorCodeResponseInvalid, "a vector holds a value that is not finite")
		}
		if narrowed != 0 {
			nonZero = true
		}
		vector[i] = narrowed
	}
	if !nonZero {
		return nil, Errorf(ErrorCodeResponseInvalid, "a vector is all zeros")
	}
	return vector, nil
}
