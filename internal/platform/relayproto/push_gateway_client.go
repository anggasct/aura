package relayproto

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	pushGatewayTimeout       = 10 * time.Second
	pushGatewayMaxRespBytes  = 16 * 1024
	pushGatewayNonceRawBytes = 16
)

var errPushGatewayRedirectBlocked = errors.New("push gateway redirects are forbidden")

type PushGatewayClientOptions struct {
	BaseURL          string
	ServerPrivateKey ed25519.PrivateKey
	HTTPClient       *http.Client
	Clock            func() time.Time
	NonceGen         func() (string, error)
}

type PushGatewayClient struct {
	baseURL    string
	serverPriv ed25519.PrivateKey
	httpClient *http.Client
	clock      func() time.Time
	nonceGen   func() (string, error)

	mu          sync.Mutex
	epoch       string
	clockOffset time.Duration
}

func NewPushGatewayClient(opts *PushGatewayClientOptions) (*PushGatewayClient, error) {
	if opts == nil {
		return nil, errNew(ErrorCodeInvalidArgument, "push gateway client options must not be nil")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if baseURL == "" {
		return nil, errNew(ErrorCodeInvalidArgument, "push gateway base url is required")
	}
	if len(opts.ServerPrivateKey) != ed25519.PrivateKeySize {
		return nil, errNew(ErrorCodeInvalidArgument, "ed25519 server private key must be 64 bytes")
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	nonceGen := opts.NonceGen
	if nonceGen == nil {
		nonceGen = defaultPushNonce
	}
	privCopy := make(ed25519.PrivateKey, len(opts.ServerPrivateKey))
	copy(privCopy, opts.ServerPrivateKey)

	return &PushGatewayClient{
		baseURL:    baseURL,
		serverPriv: privCopy,
		httpClient: hardenPushGatewayClient(opts.HTTPClient),
		clock:      clock,
		nonceGen:   nonceGen,
	}, nil
}

func hardenPushGatewayClient(override *http.Client) *http.Client {
	if override != nil {
		cloned := *override
		cloned.Timeout = pushGatewayTimeout
		cloned.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
			return errPushGatewayRedirectBlocked
		}
		return &cloned
	}
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	return &http.Client{
		Transport: transport,
		Timeout:   pushGatewayTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return errPushGatewayRedirectBlocked
		},
	}
}

func defaultPushNonce() (string, error) {
	raw := make([]byte, pushGatewayNonceRawBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func (c *PushGatewayClient) Epoch() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.epoch
}

func (c *PushGatewayClient) ClockOffset() time.Duration {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.clockOffset
}

func (c *PushGatewayClient) Send(ctx context.Context, handle, bodyB64URL, priority string, ttlSeconds int) error {
	if c == nil {
		return errNew(ErrorCodeInvalidArgument, "push gateway client is not initialized")
	}
	if _, err := DecodeWebPushGatewayBody(bodyB64URL); err != nil {
		return err
	}
	status, gwResp, err := c.sendOnce(ctx, handle, bodyB64URL, priority, ttlSeconds)
	if err != nil {
		return err
	}
	if status >= 200 && status < 300 {
		return nil
	}
	if status == http.StatusConflict && gwResp.Error == "clock" && gwResp.Epoch != "" && gwResp.Time > 0 {
		localNow := c.clock().UTC()
		c.mu.Lock()
		c.epoch = gwResp.Epoch
		c.clockOffset = time.Unix(gwResp.Time, 0).UTC().Sub(localNow)
		c.mu.Unlock()

		status, gwResp, err = c.sendOnce(ctx, handle, bodyB64URL, priority, ttlSeconds)
		if err != nil {
			return err
		}
		if status >= 200 && status < 300 {
			return nil
		}
	}
	return mapPushGatewayStatusError(status, gwResp.Error)
}

func (c *PushGatewayClient) sendOnce(ctx context.Context, handle, bodyB64URL, priority string, ttlSeconds int) (int, PushGatewayErrorResponse, error) {
	nonce, err := c.nonceGen()
	if err != nil {
		return 0, PushGatewayErrorResponse{}, errWrap(ErrorCodeInvalidArgument, "generate push nonce", err)
	}
	c.mu.Lock()
	epoch := c.epoch
	offset := c.clockOffset
	c.mu.Unlock()

	reqBody := PushSendRequest{
		Epoch:    epoch,
		Handle:   handle,
		Body:     bodyB64URL,
		Priority: priority,
		TTL:      ttlSeconds,
		Time:     c.clock().UTC().Add(offset).Unix(),
		Nonce:    nonce,
	}
	if err := SignPushSendRequest(c.serverPriv, &reqBody); err != nil {
		return 0, PushGatewayErrorResponse{}, err
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return 0, PushGatewayErrorResponse{}, err
	}
	callCtx, cancel := context.WithTimeout(ctx, pushGatewayTimeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(callCtx, http.MethodPost, c.baseURL+"/v1/push/send", bytes.NewReader(raw))
	if err != nil {
		return 0, PushGatewayErrorResponse{}, errWrap(ErrorCodeInvalidArgument, "build push gateway request", err)
	}
	httpReq.Header.Set("content-type", "application/json")
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return 0, PushGatewayErrorResponse{}, errWrap(ErrorCodeUnavailable, "push gateway transport error", err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, pushGatewayMaxRespBytes))
	var gwErr PushGatewayErrorResponse
	_ = json.Unmarshal(respBytes, &gwErr)
	return resp.StatusCode, gwErr, nil
}

func mapPushGatewayStatusError(status int, errCode string) error {
	switch status {
	case http.StatusBadRequest:
		return errNew(ErrorCodeInvalidArgument, "push gateway rejected invalid request")
	case http.StatusUnauthorized:
		return errNew(ErrorCodeInvalidSignature, "push gateway rejected signature")
	case http.StatusNotFound:
		return errNew(ErrorCodeTokenGone, "push gateway token gone")
	case http.StatusConflict:
		return errNew(ErrorCodeClockSkew, "push gateway clock or epoch mismatch")
	case http.StatusRequestEntityTooLarge:
		return errNew(ErrorCodePayloadTooLarge, "push gateway payload too large")
	case http.StatusTooManyRequests:
		return errNew(ErrorCodeRateLimited, "push gateway rate limited")
	default:
		if errCode == "token_gone" {
			return errNew(ErrorCodeTokenGone, "push gateway token gone")
		}
		return errNew(ErrorCodeUnavailable, "push gateway unavailable")
	}
}
