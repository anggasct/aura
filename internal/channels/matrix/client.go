//go:build matrix_native

package matrix

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	maxAPIResponseBytes   = 4 * 1024 * 1024
	maxErrorResponseBytes = 64 * 1024
	defaultAPITimeout     = 30 * time.Second
)

type matrixAPIError struct {
	ErrCode      string `json:"errcode"`
	ErrorText    string `json:"error"`
	RetryAfterMS int64  `json:"retry_after_ms,omitempty"`
}

type RateLimitError struct {
	RetryAfter time.Duration
}

func (e *RateLimitError) Error() string {
	return "matrix server rate limited the request"
}

type VersionsResponse struct {
	Versions []string `json:"versions"`
}

type WhoAmIResponse struct {
	UserID   string `json:"user_id"`
	DeviceID string `json:"device_id"`
}

type SyncResponse struct {
	NextBatch string       `json:"next_batch"`
	ToDevice  SyncToDevice `json:"to_device"`
	Rooms     SyncRooms    `json:"rooms"`
}

type SyncToDevice struct {
	Events []ToDeviceEvent `json:"events"`
}

type ToDeviceEvent struct {
	Type    string          `json:"type"`
	Sender  string          `json:"sender"`
	Content json.RawMessage `json:"content"`
}

type SyncRooms struct {
	Join map[string]JoinedRoomSync `json:"join"`
}

type JoinedRoomSync struct {
	Timeline RoomTimeline `json:"timeline"`
}

type RoomTimeline struct {
	Events []RoomEvent `json:"events"`
}

type RoomEvent struct {
	EventID        string          `json:"event_id"`
	Type           string          `json:"type"`
	Sender         string          `json:"sender"`
	OriginServerTS int64           `json:"origin_server_ts"`
	Content        json.RawMessage `json:"content"`
	Redacts        string          `json:"redacts,omitempty"`
	Unsigned       *EventUnsigned  `json:"unsigned,omitempty"`
}

type EventUnsigned struct {
	TransactionID string `json:"transaction_id,omitempty"`
}

type SendEventResponse struct {
	EventID string `json:"event_id"`
}

type RoomMessagesResponse struct {
	Chunk []RoomEvent `json:"chunk"`
}

type KeysQueryRequest struct {
	DeviceKeys map[string][]string `json:"device_keys"`
}

type KeysQueryResponse struct {
	DeviceKeys map[string]map[string]DeviceKeyInfo `json:"device_keys"`
}

type DeviceKeyInfo struct {
	UserID     string            `json:"user_id"`
	DeviceID   string            `json:"device_id"`
	Algorithms []string          `json:"algorithms"`
	Keys       map[string]string `json:"keys"`
}

type RefreshResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token,omitempty"`
}

type client struct {
	baseURL             *url.URL
	allowedMediaServers map[string]bool
	httpClient          *http.Client
	maxBackoff          time.Duration
}

func newClient(homeserver string, allowedMediaOrigins []string, transport http.RoundTripper, maxBackoff time.Duration) (*client, error) {
	if err := validateHomeserverURL("homeserver", homeserver); err != nil {
		return nil, fault.Wrap(ErrorCodeConfigInvalid, "invalid homeserver url", err)
	}
	parsed, err := url.Parse(strings.TrimRight(homeserver, "/"))
	if err != nil {
		return nil, fault.Wrap(ErrorCodeConfigInvalid, "parse homeserver url", err)
	}
	allowedServers := map[string]bool{
		strings.ToLower(parsed.Host):       true,
		strings.ToLower(parsed.Hostname()): true,
	}
	for _, raw := range allowedMediaOrigins {
		u, parseErr := url.Parse(strings.TrimRight(raw, "/"))
		if parseErr != nil || u.Scheme != "https" || u.Host == "" {
			return nil, fault.New(ErrorCodeConfigInvalid, "invalid allowed media origin")
		}
		allowedServers[strings.ToLower(u.Host)] = true
		allowedServers[strings.ToLower(u.Hostname())] = true
	}
	if maxBackoff <= 0 {
		maxBackoff = DefaultSyncMaxBackoff
	}
	c := &client{
		baseURL:             parsed,
		allowedMediaServers: allowedServers,
		maxBackoff:          maxBackoff,
	}
	c.httpClient = &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return fault.New(ErrorCodeOriginDenied, "matrix http redirects are denied")
		},
	}
	return c, nil
}

func (c *client) CheckVersions(ctx context.Context) error {
	var resp VersionsResponse
	if err := c.doJSON(ctx, http.MethodGet, "/_matrix/client/versions", "", nil, &resp, defaultAPITimeout); err != nil {
		return err
	}
	for _, v := range resp.Versions {
		if v == SupportedProtocolVersion || strings.HasPrefix(v, "v1.") {
			return nil
		}
	}
	return fault.New(ErrorCodeProtocolUnsupported, "homeserver does not support required matrix client-server api version")
}

func (c *client) WhoAmI(ctx context.Context, token string) (WhoAmIResponse, error) {
	var resp WhoAmIResponse
	if err := c.doJSON(ctx, http.MethodGet, "/_matrix/client/v3/account/whoami", token, nil, &resp, defaultAPITimeout); err != nil {
		return WhoAmIResponse{}, err
	}
	return resp, nil
}

func (c *client) Sync(ctx context.Context, token, since string, timeout time.Duration, timelineLimit int) (SyncResponse, error) {
	filterObj := map[string]any{
		"presence": map[string]any{"not_types": []string{"*"}},
		"room": map[string]any{
			"timeline": map[string]any{"limit": timelineLimit},
		},
	}
	filterBytes, err := json.Marshal(filterObj)
	if err != nil {
		return SyncResponse{}, fault.Wrap(ErrorCodeInvalidArgument, "encode sync filter", err)
	}
	q := url.Values{}
	q.Set("timeout", strconv.FormatInt(timeout.Milliseconds(), 10))
	q.Set("set_presence", "offline")
	q.Set("filter", string(filterBytes))
	if since != "" {
		q.Set("since", since)
	}
	path := "/_matrix/client/v3/sync?" + q.Encode()
	var resp SyncResponse
	reqTimeout := timeout + 15*time.Second
	if err := c.doJSON(ctx, http.MethodGet, path, token, nil, &resp, reqTimeout); err != nil {
		return SyncResponse{}, err
	}
	return resp, nil
}

func (c *client) SendEncryptedRoomEvent(ctx context.Context, token, roomID, txnID string, payload *EncryptedEventContent) (SendEventResponse, error) {
	if roomID == "" || txnID == "" || payload == nil {
		return SendEventResponse{}, fault.New(ErrorCodeInvalidArgument, "room id, transaction id, and encrypted payload are required")
	}
	path := fmt.Sprintf("/_matrix/client/v3/rooms/%s/send/m.room.encrypted/%s", url.PathEscape(roomID), url.PathEscape(txnID))
	var resp SendEventResponse
	if err := c.doJSON(ctx, http.MethodPut, path, token, payload, &resp, defaultAPITimeout); err != nil {
		return SendEventResponse{}, err
	}
	return resp, nil
}

func (c *client) RoomMessages(ctx context.Context, token, roomID string, limit int) (RoomMessagesResponse, error) {
	if roomID == "" || limit < 1 || limit > 100 {
		return RoomMessagesResponse{}, fault.New(ErrorCodeInvalidArgument, "valid room id and message limit are required")
	}
	q := url.Values{}
	q.Set("dir", "b")
	q.Set("limit", strconv.Itoa(limit))
	path := fmt.Sprintf("/_matrix/client/v3/rooms/%s/messages?%s", url.PathEscape(roomID), q.Encode())
	var resp RoomMessagesResponse
	if err := c.doJSON(ctx, http.MethodGet, path, token, nil, &resp, defaultAPITimeout); err != nil {
		return RoomMessagesResponse{}, err
	}
	return resp, nil
}

func (c *client) QueryKeys(ctx context.Context, token string, userIDs []string) (KeysQueryResponse, error) {
	reqBody := KeysQueryRequest{DeviceKeys: make(map[string][]string, len(userIDs))}
	for _, uid := range userIDs {
		reqBody.DeviceKeys[uid] = []string{}
	}
	var resp KeysQueryResponse
	if err := c.doJSON(ctx, http.MethodPost, "/_matrix/client/v3/keys/query", token, reqBody, &resp, defaultAPITimeout); err != nil {
		return KeysQueryResponse{}, err
	}
	return resp, nil
}

func (c *client) SendToDevice(ctx context.Context, token, eventType, txnID string, messages map[string]map[string]any) error {
	if eventType == "" || txnID == "" {
		return fault.New(ErrorCodeInvalidArgument, "to-device event type and transaction id are required")
	}
	path := fmt.Sprintf("/_matrix/client/v3/sendToDevice/%s/%s", url.PathEscape(eventType), url.PathEscape(txnID))
	body := map[string]any{"messages": messages}
	return c.doJSON(ctx, http.MethodPut, path, token, body, nil, defaultAPITimeout)
}

func (c *client) RefreshAccessToken(ctx context.Context, refreshToken string) (RefreshResponse, error) {
	if refreshToken == "" {
		return RefreshResponse{}, fault.New(ErrorCodeAuthFailed, "refresh token is empty")
	}
	var resp RefreshResponse
	body := map[string]string{"refresh_token": refreshToken}
	if err := c.doJSON(ctx, http.MethodPost, "/_matrix/client/v3/refresh", "", body, &resp, defaultAPITimeout); err != nil {
		return RefreshResponse{}, err
	}
	if resp.AccessToken == "" {
		return RefreshResponse{}, fault.New(ErrorCodeAuthFailed, "refresh response missing access token")
	}
	return resp, nil
}

func (c *client) OpenMediaStream(ctx context.Context, token, serverName, mediaID string) (io.ReadCloser, int64, error) {
	if serverName == "" || mediaID == "" {
		return nil, 0, fault.New(ErrorCodeInvalidArgument, "media server name and media id are required")
	}
	if !c.allowedMediaServers[strings.ToLower(serverName)] {
		return nil, 0, fault.New(ErrorCodeOriginDenied, "media server origin is not permitted")
	}
	endpoint := c.baseURL.String() + fmt.Sprintf("/_matrix/client/v1/media/download/%s/%s", url.PathEscape(serverName), url.PathEscape(mediaID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return nil, 0, fault.Wrap(ErrorCodeTransportFailed, "build media request", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		if fault.HasCode(err, ErrorCodeOriginDenied) {
			return nil, 0, err
		}
		return nil, 0, fault.Wrap(ErrorCodeTransportFailed, "matrix media download failed", err)
	}
	if resp.StatusCode != http.StatusOK {
		apiErr := classifyHTTPError(resp, c.maxBackoff)
		_ = resp.Body.Close()
		return nil, 0, apiErr
	}
	return resp.Body, resp.ContentLength, nil
}

func (c *client) doJSON(ctx context.Context, method, pathWithQuery, token string, reqBody, respOut any, timeout time.Duration) error {
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var body io.Reader = http.NoBody
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return fault.Wrap(ErrorCodeInvalidArgument, "encode matrix request body", err)
		}
		body = bytes.NewReader(raw)
	}
	endpoint := c.baseURL.String() + pathWithQuery
	req, err := http.NewRequestWithContext(callCtx, method, endpoint, body)
	if err != nil {
		return fault.Wrap(ErrorCodeTransportFailed, "create matrix http request", err)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		if fault.HasCode(err, ErrorCodeOriginDenied) {
			return err
		}
		return fault.Wrap(ErrorCodeTransportFailed, "matrix api request failed", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return classifyHTTPError(resp, c.maxBackoff)
	}
	if respOut == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponseBytes+1))
	if err != nil {
		return fault.Wrap(ErrorCodeTransportFailed, "read matrix api response", err)
	}
	if len(data) > maxAPIResponseBytes {
		return fault.New(ErrorCodeTransportFailed, "matrix api response exceeds maximum size")
	}
	if err := json.Unmarshal(data, respOut); err != nil {
		return fault.Wrap(ErrorCodeTransportFailed, "decode matrix api response", err)
	}
	return nil
}

func classifyHTTPError(resp *http.Response, maxBackoff time.Duration) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorResponseBytes))
	var apiErr matrixAPIError
	_ = json.Unmarshal(raw, &apiErr)

	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden ||
		apiErr.ErrCode == "M_UNKNOWN_TOKEN" || apiErr.ErrCode == "M_MISSING_TOKEN" || apiErr.ErrCode == "M_FORBIDDEN":
		return fault.New(ErrorCodeAuthFailed, "matrix homeserver rejected credentials or access")
	case resp.StatusCode == http.StatusTooManyRequests || apiErr.ErrCode == "M_LIMIT_EXCEEDED":
		delay := parseRetryAfter(resp.Header.Get("Retry-After"), apiErr.RetryAfterMS, maxBackoff)
		return fault.Wrap(ErrorCodeRateLimited, "matrix homeserver rate limited request", &RateLimitError{RetryAfter: delay})
	case slices.Contains([]int{http.StatusRequestTimeout, http.StatusTooEarly, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout, http.StatusInternalServerError}, resp.StatusCode):
		return fault.New(ErrorCodeTransportFailed, fmt.Sprintf("matrix homeserver transient status %d", resp.StatusCode))
	default:
		return fault.New(ErrorCodeTransportFailed, fmt.Sprintf("matrix homeserver returned status %d", resp.StatusCode))
	}
}

func parseRetryAfter(header string, retryAfterMS int64, maxDelay time.Duration) time.Duration {
	if retryAfterMS > 0 {
		d := time.Duration(retryAfterMS) * time.Millisecond
		return min(d, maxDelay)
	}
	if secs, err := strconv.Atoi(strings.TrimSpace(header)); err == nil && secs > 0 {
		return min(time.Duration(secs)*time.Second, maxDelay)
	}
	return min(2*time.Second, maxDelay)
}

func jitteredBackoff(attempt int, base, capDelay time.Duration) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	shift := min(attempt, 10)
	delay := base << shift
	if delay > capDelay || delay <= 0 {
		delay = capDelay
	}
	var b [1]byte
	_, _ = rand.Read(b[:])
	jitterFactor := 0.75 + (float64(b[0])/255.0)*0.5
	jittered := time.Duration(float64(delay) * jitterFactor)
	if jittered > capDelay {
		return capDelay
	}
	if jittered < base/2 {
		return base / 2
	}
	return jittered
}

func extractRateLimitDelay(err error) (time.Duration, bool) {
	var rl *RateLimitError
	if errors.As(err, &rl) && rl.RetryAfter > 0 {
		return rl.RetryAfter, true
	}
	return 0, false
}
