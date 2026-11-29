package rerank

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"slices"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	maxResponseBytes = 2 << 20
)

type Client struct {
	http       *http.Client
	url        string
	credential string
	model      string
	apiStyle   string
	timeout    time.Duration
}

func New(cfg *Config, credential string, resolver egress.Resolver) (*Client, error) {
	if cfg == nil {
		return nil, Errorf(ErrorCodeConfigInvalid, "rerank configuration must not be nil")
	}
	endpoint, err := egress.ParseServiceEndpoint(cfg.BaseURL)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeConfigInvalid, err.Error(), err)
	}
	apiStyle := cfg.APIStyle
	if apiStyle == "" {
		apiStyle = APIStyleCohere
	}
	switch apiStyle {
	case APIStyleCohere, APIStyleVoyage:
		if cfg.Model == "" {
			return nil, Errorf(ErrorCodeConfigInvalid, "rerank model is required for api_style %s", apiStyle)
		}
	case APIStyleTEI:
	default:
		return nil, Errorf(ErrorCodeConfigInvalid, "rerank api_style must be cohere, voyage or tei")
	}
	if cfg.Timeout < 0 {
		return nil, Errorf(ErrorCodeConfigInvalid, "rerank timeout must not be negative")
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	var httpClient *http.Client
	if endpoint.Loopback {
		httpClient, err = newLoopbackClient(endpoint)
		if err != nil {
			return nil, err
		}
	} else {
		httpClient = newRemoteClient(resolver)
	}
	return &Client{
		http:       httpClient,
		url:        endpoint.URL() + "/rerank",
		credential: credential,
		model:      cfg.Model,
		apiStyle:   apiStyle,
		timeout:    timeout,
	}, nil
}

func (c *Client) Rerank(ctx context.Context, query string, documents []string, topN int) ([]Result, error) {
	if c == nil {
		return nil, Errorf(ErrorCodeConfigInvalid, "rerank client must not be nil")
	}
	if ctx == nil {
		return nil, Errorf(ErrorCodeRequestInvalid, "rerank context must not be nil")
	}
	if err := validateRequest(query, documents, topN); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, wrapTransportError(err)
	}
	body, err := c.requestBody(query, documents, topN)
	if err != nil {
		return nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, Errorf(ErrorCodeRequestInvalid, "the rerank request could not be built")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	if c.credential != "" {
		request.Header.Set("Authorization", "Bearer "+c.credential)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, wrapTransportError(err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, Errorf(ErrorCodeStatusRejected, "the rerank provider answered with status %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fault.Wrap(ErrorCodeRequestFailed, "the rerank response could not be read", err)
	}
	if len(raw) > maxResponseBytes {
		return nil, Errorf(ErrorCodeResponseInvalid, "the rerank response exceeds the allowed size")
	}
	return c.decode(raw, len(documents), topN)
}

func validateRequest(query string, documents []string, topN int) error {
	if query == "" {
		return Errorf(ErrorCodeRequestInvalid, "rerank query must not be empty")
	}
	if len(documents) == 0 || len(documents) > MaxDocuments {
		return Errorf(ErrorCodeRequestInvalid, "a rerank request carries between 1 and %d documents", MaxDocuments)
	}
	if topN < 1 || topN > len(documents) {
		return Errorf(ErrorCodeRequestInvalid, "top_n must be between 1 and %d", len(documents))
	}
	for _, doc := range documents {
		if doc == "" {
			return Errorf(ErrorCodeRequestInvalid, "a rerank document must not be empty")
		}
	}
	return nil
}

type cohereRequest struct {
	Model     string   `json:"model"`
	Query     string   `json:"query"`
	Documents []string `json:"documents"`
	TopN      int      `json:"top_n"`
}

type voyageRequest struct {
	Model           string   `json:"model"`
	Query           string   `json:"query"`
	Documents       []string `json:"documents"`
	TopK            int      `json:"top_k"`
	ReturnDocuments bool     `json:"return_documents"`
}

type teiRequest struct {
	Query string   `json:"query"`
	Texts []string `json:"texts"`
}

func (c *Client) requestBody(query string, documents []string, topN int) ([]byte, error) {
	var payload any
	switch c.apiStyle {
	case APIStyleCohere:
		payload = cohereRequest{
			Model:     c.model,
			Query:     query,
			Documents: documents,
			TopN:      topN,
		}
	case APIStyleVoyage:
		payload = voyageRequest{
			Model:           c.model,
			Query:           query,
			Documents:       documents,
			TopK:            topN,
			ReturnDocuments: false,
		}
	case APIStyleTEI:
		payload = teiRequest{
			Query: query,
			Texts: documents,
		}
	default:
		return nil, Errorf(ErrorCodeConfigInvalid, "rerank api_style must be cohere, voyage or tei")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, Errorf(ErrorCodeRequestInvalid, "the rerank request could not be encoded")
	}
	return body, nil
}

type cohereItem struct {
	Index          *int     `json:"index"`
	RelevanceScore *float64 `json:"relevance_score"`
}

type cohereResponse struct {
	Results []cohereItem    `json:"results"`
	Data    json.RawMessage `json:"data"`
}

type voyageResponse struct {
	Data    []cohereItem    `json:"data"`
	Results json.RawMessage `json:"results"`
}

type teiItem struct {
	Index *int     `json:"index"`
	Score *float64 `json:"score"`
}

type rawResult struct {
	index *int
	score *float64
}

func (c *Client) decode(raw []byte, docCount, topN int) ([]Result, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	var items []rawResult
	switch c.apiStyle {
	case APIStyleCohere:
		var parsed cohereResponse
		if err := decoder.Decode(&parsed); err != nil {
			return nil, Errorf(ErrorCodeResponseInvalid, "the rerank response is not the expected JSON")
		}
		if len(parsed.Data) > 0 {
			return nil, Errorf(ErrorCodeResponseInvalid, "the rerank response contains an unexpected data envelope")
		}
		items = make([]rawResult, len(parsed.Results))
		for i := range parsed.Results {
			items[i] = rawResult{index: parsed.Results[i].Index, score: parsed.Results[i].RelevanceScore}
		}
	case APIStyleVoyage:
		var parsed voyageResponse
		if err := decoder.Decode(&parsed); err != nil {
			return nil, Errorf(ErrorCodeResponseInvalid, "the rerank response is not the expected JSON")
		}
		if len(parsed.Results) > 0 {
			return nil, Errorf(ErrorCodeResponseInvalid, "the rerank response contains an unexpected results envelope")
		}
		items = make([]rawResult, len(parsed.Data))
		for i := range parsed.Data {
			items[i] = rawResult{index: parsed.Data[i].Index, score: parsed.Data[i].RelevanceScore}
		}
	case APIStyleTEI:
		var parsed []teiItem
		if err := decoder.Decode(&parsed); err != nil {
			return nil, Errorf(ErrorCodeResponseInvalid, "the rerank response is not the expected JSON")
		}
		items = make([]rawResult, len(parsed))
		for i := range parsed {
			items[i] = rawResult{index: parsed[i].Index, score: parsed[i].Score}
		}
	default:
		return nil, Errorf(ErrorCodeConfigInvalid, "rerank api_style must be cohere, voyage or tei")
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, Errorf(ErrorCodeResponseInvalid, "the rerank response has trailing content")
	}
	return validateResults(items, docCount, topN)
}

func validateResults(items []rawResult, docCount, topN int) ([]Result, error) {
	if len(items) == 0 {
		return nil, Errorf(ErrorCodeResponseInvalid, "the rerank response returned no results")
	}
	seen := make([]bool, docCount)
	results := make([]Result, 0, len(items))
	for i := range items {
		item := items[i]
		if item.index == nil || *item.index < 0 || *item.index >= docCount {
			return nil, Errorf(ErrorCodeResponseInvalid, "the rerank response contains an invalid document index")
		}
		if seen[*item.index] {
			return nil, Errorf(ErrorCodeResponseInvalid, "the rerank response contains a duplicate document index")
		}
		seen[*item.index] = true
		if item.score == nil || math.IsNaN(*item.score) || math.IsInf(*item.score, 0) {
			return nil, Errorf(ErrorCodeResponseInvalid, "the rerank response contains a non-finite score")
		}
		results = append(results, Result{Index: *item.index, Score: *item.score})
	}
	slices.SortFunc(results, func(a, b Result) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.Index, b.Index))
	})
	if len(results) > topN {
		results = results[:topN]
	}
	return results, nil
}

func wrapTransportError(err error) error {
	if _, coded := fault.CodeOf[ErrorCode](err); coded {
		return err
	}
	if _, denied := fault.CodeOf[egress.ErrorCode](err); denied {
		return fault.Wrap(ErrorCodeDestinationDenied, "the rerank destination is not permitted", err)
	}
	return fault.Wrap(ErrorCodeRequestFailed, "the request to the rerank provider failed", err)
}
