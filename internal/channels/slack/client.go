package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	defaultAPIBaseURL    = "https://slack.com/api"
	maxAPIResponseBytes  = 1 << 20
	maxRetryAfter        = 60 * time.Second
	apiCallTimeout       = 30 * time.Second
	fileDownloadTimeout  = 45 * time.Second
	maxFileUploadTimeout = 60 * time.Second
)

type apiError struct {
	Status     int
	SlackError string
	RetryAfter time.Duration
	Ambiguous  bool
	Retryable  bool
}

func (e *apiError) Error() string {
	switch {
	case e.Status == http.StatusTooManyRequests:
		return "slack api rate limited"
	case e.SlackError != "":
		return "slack api rejected request: " + e.SlackError
	case e.Status > 0:
		return fmt.Sprintf("slack api returned status %d", e.Status)
	default:
		return "slack api request failed"
	}
}

func apiErrorOf(err error) (*apiError, bool) {
	var target *apiError
	if errors.As(err, &target) {
		return target, true
	}
	return nil, false
}

type authTestResponse struct {
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
	TeamID string `json:"team_id"`
	UserID string `json:"user_id"`
	BotID  string `json:"bot_id"`
	Team   string `json:"team,omitempty"`
}

type connectionsOpenResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	URL   string `json:"url"`
}

type postMessageRequest struct {
	Channel  string  `json:"channel"`
	Text     string  `json:"text"`
	Blocks   []Block `json:"blocks,omitempty"`
	ThreadTS string  `json:"thread_ts,omitempty"`
}

type updateMessageRequest struct {
	Channel string  `json:"channel"`
	TS      string  `json:"ts"`
	Text    string  `json:"text"`
	Blocks  []Block `json:"blocks,omitempty"`
}

type chatMessageResponse struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	Channel string `json:"channel"`
	TS      string `json:"ts"`
}

type uploadURLResponse struct {
	OK        bool   `json:"ok"`
	Error     string `json:"error,omitempty"`
	UploadURL string `json:"upload_url"`
	FileID    string `json:"file_id"`
}

type completeUploadRequest struct {
	Files          []completeUploadFile `json:"files"`
	ChannelID      string               `json:"channel_id"`
	ThreadTS       string               `json:"thread_ts,omitempty"`
	InitialComment string               `json:"initial_comment,omitempty"`
}

type completeUploadFile struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
}

type completeUploadResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

type slackClient interface {
	authTest(ctx context.Context, botToken string) (authTestResponse, error)
	connectionsOpen(ctx context.Context, appToken string) (string, error)
	postMessage(ctx context.Context, botToken string, req *postMessageRequest) (chatMessageResponse, error)
	updateMessage(ctx context.Context, botToken string, req *updateMessageRequest) (chatMessageResponse, error)
	uploadFile(ctx context.Context, botToken, channel, threadTS, filename, title string, content io.Reader, size int64) (string, error)
	downloadFile(ctx context.Context, botToken, rawURL string) (*http.Response, error)
}

type apiClient struct {
	baseURL       string
	allowLoopback bool
	httpClient    *http.Client
}

func newAPIClient(baseURL string, httpClient *http.Client) (*apiClient, error) {
	if baseURL == "" {
		baseURL = defaultAPIBaseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")
	if err := validateEndpointURL(baseURL); err != nil {
		return nil, fault.Wrap(ErrorCodeInvalidArgument, "slack api base url is invalid", err)
	}
	parsedBase, err := url.Parse(baseURL)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeInvalidArgument, "slack api base url is invalid", err)
	}
	client := httpClient
	if client == nil {
		client = &http.Client{
			CheckRedirect: rejectCrossOriginRedirect,
		}
	} else {
		copied := *client
		copied.CheckRedirect = rejectCrossOriginRedirect
		client = &copied
	}
	return &apiClient{
		baseURL:       baseURL,
		allowLoopback: isLoopbackHost(parsedBase.Hostname()),
		httpClient:    client,
	}, nil
}

func validateEndpointURL(raw string) error {
	if strings.ContainsAny(raw, "?#") {
		return errors.New("endpoint must not carry query or fragment")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if parsed.User != nil {
		return errors.New("endpoint must not carry credentials")
	}
	host := parsed.Hostname()
	if host == "" {
		return errors.New("endpoint must include a host")
	}
	if parsed.Scheme == "https" {
		return nil
	}
	if parsed.Scheme == "http" && isLoopbackHost(host) {
		return nil
	}
	return egress.ValidateBaseURL(raw)
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func rejectCrossOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) == 0 {
		return nil
	}
	origin := via[0].URL
	if req.URL.Scheme != origin.Scheme || !strings.EqualFold(req.URL.Host, origin.Host) {
		return http.ErrUseLastResponse
	}
	if len(via) >= 5 {
		return http.ErrUseLastResponse
	}
	return nil
}

func (c *apiClient) authTest(ctx context.Context, botToken string) (authTestResponse, error) {
	var resp authTestResponse
	if err := c.postJSON(ctx, "/auth.test", botToken, nil, &resp, false); err != nil {
		return authTestResponse{}, err
	}
	if !resp.OK {
		return authTestResponse{}, classifySlackError(resp.Error)
	}
	return resp, nil
}

func (c *apiClient) connectionsOpen(ctx context.Context, appToken string) (string, error) {
	var resp connectionsOpenResponse
	if err := c.postJSON(ctx, "/apps.connections.open", appToken, nil, &resp, false); err != nil {
		return "", err
	}
	if !resp.OK || strings.TrimSpace(resp.URL) == "" {
		return "", classifySlackError(resp.Error)
	}
	return resp.URL, nil
}

func (c *apiClient) postMessage(ctx context.Context, botToken string, req *postMessageRequest) (chatMessageResponse, error) {
	if req == nil {
		return chatMessageResponse{}, fault.New(ErrorCodeInvalidArgument, "post message request must not be nil")
	}
	var resp chatMessageResponse
	if err := c.postJSON(ctx, "/chat.postMessage", botToken, req, &resp, true); err != nil {
		return chatMessageResponse{}, err
	}
	if !resp.OK {
		return chatMessageResponse{}, classifySlackError(resp.Error)
	}
	if resp.TS == "" {
		return chatMessageResponse{}, &apiError{Ambiguous: true, SlackError: "missing_ts"}
	}
	return resp, nil
}

func (c *apiClient) updateMessage(ctx context.Context, botToken string, req *updateMessageRequest) (chatMessageResponse, error) {
	if req == nil {
		return chatMessageResponse{}, fault.New(ErrorCodeInvalidArgument, "update message request must not be nil")
	}
	var resp chatMessageResponse
	if err := c.postJSON(ctx, "/chat.update", botToken, req, &resp, true); err != nil {
		return chatMessageResponse{}, err
	}
	if !resp.OK {
		return chatMessageResponse{}, classifySlackError(resp.Error)
	}
	return resp, nil
}

func (c *apiClient) uploadFile(ctx context.Context, botToken, channel, threadTS, filename, title string, content io.Reader, size int64) (string, error) {
	if content == nil || size <= 0 {
		return "", fault.New(ErrorCodeInvalidArgument, "file upload requires non-empty content")
	}
	form := url.Values{}
	form.Set("filename", filename)
	form.Set("length", strconv.FormatInt(size, 10))
	var urlResp uploadURLResponse
	if err := c.callForm(ctx, "/files.getUploadURLExternal", botToken, form, &urlResp); err != nil {
		return "", err
	}
	if !urlResp.OK || urlResp.UploadURL == "" || urlResp.FileID == "" {
		return "", classifySlackError(urlResp.Error)
	}
	if err := c.validateFileTransferURL(urlResp.UploadURL); err != nil {
		return "", fault.Wrap(ErrorCodeProtocolInvalid, "slack upload url is invalid", err)
	}
	uploadReq, err := http.NewRequestWithContext(ctx, http.MethodPost, urlResp.UploadURL, io.LimitReader(content, size))
	if err != nil {
		return "", fault.Wrap(ErrorCodeDeliveryFailed, "file upload request build failed", err)
	}
	uploadReq.Header.Set("Content-Type", "application/octet-stream")
	uploadReq.ContentLength = size
	uploadHTTPResp, err := c.httpClient.Do(uploadReq)
	if err != nil {
		return "", &apiError{Ambiguous: true, Retryable: true}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(uploadHTTPResp.Body, maxAPIResponseBytes))
	_ = uploadHTTPResp.Body.Close()
	if uploadHTTPResp.StatusCode == http.StatusTooManyRequests {
		return "", &apiError{Status: uploadHTTPResp.StatusCode, RetryAfter: parseRetryAfter(uploadHTTPResp.Header.Get("Retry-After")), Retryable: true}
	}
	if uploadHTTPResp.StatusCode >= http.StatusInternalServerError {
		return "", &apiError{Status: uploadHTTPResp.StatusCode, Ambiguous: true, Retryable: true}
	}
	if uploadHTTPResp.StatusCode < 200 || uploadHTTPResp.StatusCode >= 300 {
		return "", &apiError{Status: uploadHTTPResp.StatusCode}
	}
	completeReq := &completeUploadRequest{
		Files:     []completeUploadFile{{ID: urlResp.FileID, Title: title}},
		ChannelID: channel,
		ThreadTS:  threadTS,
	}
	var completeResp completeUploadResponse
	if err := c.postJSON(ctx, "/files.completeUploadExternal", botToken, completeReq, &completeResp, true); err != nil {
		return "", err
	}
	if !completeResp.OK {
		return "", classifySlackError(completeResp.Error)
	}
	return urlResp.FileID, nil
}

func (c *apiClient) downloadFile(ctx context.Context, botToken, rawURL string) (*http.Response, error) {
	if err := c.validateFileTransferURL(rawURL); err != nil {
		return nil, fault.Wrap(ErrorCodeAttachmentRejected, "file download url is invalid", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeAttachmentRejected, "file download request failed", err)
	}
	req.Header.Set("Authorization", "Bearer "+botToken)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeAttachmentRejected, "file download failed", err)
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		return nil, &apiError{
			Status:     resp.StatusCode,
			RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
			Retryable:  isRetryableStatus(resp.StatusCode),
		}
	}
	return resp, nil
}

func (c *apiClient) validateFileTransferURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if parsed.User != nil {
		return errors.New("file url must not carry credentials")
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return errors.New("file url must include host")
	}
	if parsed.Scheme == "https" {
		if isSlackFileHost(host) {
			return nil
		}
		if c.allowLoopback && isLoopbackHost(host) {
			return nil
		}
		return errors.New("file url host is not an allowed slack file host")
	}
	if parsed.Scheme == "http" && c.allowLoopback && isLoopbackHost(host) {
		return nil
	}
	return errors.New("file url must use https on an allowed slack file host")
}

func isSlackFileHost(host string) bool {
	if host == "files.slack.com" || host == "files.slack-edge.com" || host == "slack.com" {
		return true
	}
	return strings.HasSuffix(host, ".slack.com") || strings.HasSuffix(host, ".slack-edge.com")
}

func (c *apiClient) postJSON(ctx context.Context, endpoint, token string, payload, out any, mutating bool) error {
	var body io.Reader = http.NoBody
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return fault.New(ErrorCodeProtocolInvalid, "request payload is not serializable")
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+endpoint, body)
	if err != nil {
		return fault.Wrap(ErrorCodeConnectionFailed, "slack request build failed", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	return c.execute(req, out, mutating)
}

func (c *apiClient) callForm(ctx context.Context, endpoint, token string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return fault.Wrap(ErrorCodeConnectionFailed, "slack form request build failed", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.execute(req, out, false)
}

func (c *apiClient) execute(req *http.Request, out any, mutating bool) error {
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return &apiError{Ambiguous: mutating, Retryable: true}
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponseBytes+1))
	if err != nil {
		return &apiError{Status: resp.StatusCode, Ambiguous: mutating, Retryable: true}
	}
	if int64(len(raw)) > maxAPIResponseBytes {
		return fault.New(ErrorCodeProtocolInvalid, "slack api response exceeds size bound")
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return &apiError{
			Status:     resp.StatusCode,
			RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
			Retryable:  true,
		}
	}
	if resp.StatusCode >= http.StatusInternalServerError {
		return &apiError{
			Status:    resp.StatusCode,
			Ambiguous: mutating,
			Retryable: true,
		}
	}
	if resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooEarly {
		return &apiError{
			Status:    resp.StatusCode,
			Ambiguous: mutating,
			Retryable: true,
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &apiError{Status: resp.StatusCode}
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &apiError{Status: resp.StatusCode, Ambiguous: mutating}
	}
	return nil
}

func classifySlackError(code string) *apiError {
	switch code {
	case "ratelimited":
		return &apiError{Status: http.StatusTooManyRequests, SlackError: code, Retryable: true}
	case "internal_error", "fatal_error", "service_unavailable", "request_timeout":
		return &apiError{SlackError: code, Ambiguous: true, Retryable: true}
	case "invalid_auth", "account_inactive", "token_revoked", "not_authed", "token_expired":
		return &apiError{Status: http.StatusUnauthorized, SlackError: code}
	default:
		return &apiError{SlackError: code}
	}
}

func isRetryableStatus(status int) bool {
	return status == http.StatusTooManyRequests ||
		status == http.StatusRequestTimeout ||
		status == http.StatusTooEarly ||
		status >= http.StatusInternalServerError
}

func parseRetryAfter(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
		return min(time.Duration(secs)*time.Second, maxRetryAfter)
	}
	if when, err := http.ParseTime(raw); err == nil {
		d := time.Until(when)
		if d > 0 {
			return min(d, maxRetryAfter)
		}
	}
	return 0
}
