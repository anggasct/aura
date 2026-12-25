package appdevice

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/relayproto"
)

type GatewayPushSenderOptions struct {
	BaseURL          func() string
	GatewayAllowed   func() bool
	ServerPrivateKey ed25519.PrivateKey
	Resolver         egress.Resolver
	HTTPClient       *http.Client
	Clock            func() time.Time
}

type GatewayPushSender struct {
	baseURLFn     func() string
	allowedFn     func() bool
	serverPriv    ed25519.PrivateKey
	httpClient    *http.Client
	clock         func() time.Time
	mu            sync.Mutex
	cachedBaseURL string
	cachedClient  *relayproto.PushGatewayClient
}

func NewGatewayPushSender(opts *GatewayPushSenderOptions) *GatewayPushSender {
	if opts == nil {
		return &GatewayPushSender{}
	}
	privCopy := make(ed25519.PrivateKey, len(opts.ServerPrivateKey))
	copy(privCopy, opts.ServerPrivateKey)
	return &GatewayPushSender{
		baseURLFn:  opts.BaseURL,
		allowedFn:  opts.GatewayAllowed,
		serverPriv: privCopy,
		httpClient: newHardenedPushClient(opts.Resolver, opts.HTTPClient),
		clock:      opts.Clock,
	}
}

func (s *GatewayPushSender) clientFor(baseURL string) (*relayproto.PushGatewayClient, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cachedClient != nil && s.cachedBaseURL == baseURL {
		return s.cachedClient, nil
	}
	cli, err := relayproto.NewPushGatewayClient(&relayproto.PushGatewayClientOptions{
		BaseURL:          baseURL,
		ServerPrivateKey: s.serverPriv,
		HTTPClient:       s.httpClient,
		Clock:            s.clock,
	})
	if err != nil {
		return nil, err
	}
	s.cachedBaseURL = baseURL
	s.cachedClient = cli
	return cli, nil
}

func (s *GatewayPushSender) Send(ctx context.Context, dev *Device, payload *PushWakeupPayload) error {
	if s == nil || dev == nil || payload == nil {
		return &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushNotAvailable), Message: "push gateway sender is not configured"}
	}
	if s.allowedFn != nil && !s.allowedFn() {
		return &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushNotAvailable), Message: "push gateway is disabled"}
	}
	baseURL := ""
	if s.baseURLFn != nil {
		baseURL = strings.TrimRight(strings.TrimSpace(s.baseURLFn()), "/")
	}
	if baseURL == "" || len(s.serverPriv) != ed25519.PrivateKeySize {
		return &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushNotAvailable), Message: "push gateway is not available"}
	}
	if len(payload.Ciphertext) == 0 {
		return &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushInvalid), Message: "gateway push requires encrypted payload"}
	}
	encodedBody, err := relayproto.EncodeWebPushGatewayBody(payload.Ciphertext)
	if err != nil {
		return &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushInvalid), Message: "invalid encrypted push body", Err: err}
	}
	cli, err := s.clientFor(baseURL)
	if err != nil {
		return &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushNotAvailable), Message: "failed to initialize push gateway client", Err: err}
	}
	priority := relayproto.PushPriorityNormal
	if payload.Priority == PushPriorityUrgent || payload.Priority == PushPriorityTimeSensitive {
		priority = relayproto.PushPriorityHigh
	}
	ttl := payload.TTLSeconds
	if ttl <= 0 {
		ttl = 86400
	}
	if ttl > relayproto.PushMaxTTLSeconds {
		ttl = relayproto.PushMaxTTLSeconds
	}
	sendErr := cli.Send(ctx, dev.PushTarget, encodedBody, priority, ttl)
	if sendErr == nil {
		return nil
	}
	switch {
	case fault.HasCode(sendErr, relayproto.ErrorCodeTokenGone):
		return &PushSendError{Kind: PushErrorUnregistered, StatusCode: http.StatusNotFound, Code: "token_gone", Message: "push handle is no longer valid", Err: sendErr}
	case fault.HasCode(sendErr, relayproto.ErrorCodeRateLimited):
		return &PushSendError{Kind: PushErrorTransient, StatusCode: http.StatusTooManyRequests, Code: "gateway_rate_limited", Message: "push gateway rate limited", Err: sendErr}
	case fault.HasCode(sendErr, relayproto.ErrorCodeUnavailable), fault.HasCode(sendErr, relayproto.ErrorCodeClockSkew):
		return &PushSendError{Kind: PushErrorTransient, StatusCode: http.StatusServiceUnavailable, Code: "gateway_transient", Message: "push gateway temporarily unavailable", Err: sendErr}
	default:
		return &PushSendError{Kind: PushErrorPermanent, Code: "gateway_rejected", Message: "push gateway rejected message", Err: sendErr}
	}
}
