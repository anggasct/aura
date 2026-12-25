package appdevice

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/relayproto"
)

type UnifiedPushSenderOptions struct {
	Resolver   egress.Resolver
	HTTPClient *http.Client
	VAPID      *VAPIDKey
	Subject    string
	Clock      func() time.Time
}

type UnifiedPushSender struct {
	resolver egress.Resolver
	client   *http.Client
	vapid    *VAPIDKey
	subject  string
	clock    func() time.Time
}

func NewUnifiedPushSender(opts *UnifiedPushSenderOptions) *UnifiedPushSender {
	if opts == nil {
		return &UnifiedPushSender{
			client: newHardenedPushClient(nil, nil),
			clock:  func() time.Time { return time.Now().UTC() },
		}
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &UnifiedPushSender{
		resolver: opts.Resolver,
		client:   newHardenedPushClient(opts.Resolver, opts.HTTPClient),
		vapid:    opts.VAPID,
		subject:  opts.Subject,
		clock:    clock,
	}
}

func (s *UnifiedPushSender) Send(ctx context.Context, dev *Device, payload *PushWakeupPayload) error {
	if s == nil || s.client == nil || dev == nil || payload == nil {
		return &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushNotConfigured), Message: "unifiedpush sender is not configured"}
	}
	if _, err := egress.Validate(ctx, dev.PushTarget, s.resolver); err != nil {
		return &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushInvalid), Message: "unifiedpush endpoint denied by egress policy", Err: err}
	}

	var body []byte
	var contentType string
	var contentEncoding string
	if len(payload.Ciphertext) > 0 {
		body = payload.Ciphertext
		contentType = "application/octet-stream"
		contentEncoding = "aes128gcm"
	} else {
		var err error
		body, err = json.Marshal(payload)
		if err != nil {
			return err
		}
		contentType = "application/json"
	}

	ttl := payload.TTLSeconds
	if ttl <= 0 {
		ttl = 86400
	}
	if ttl > relayproto.PushMaxTTLSeconds {
		ttl = relayproto.PushMaxTTLSeconds
	}

	callCtx, cancel := context.WithTimeout(ctx, pushCallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, dev.PushTarget, bytes.NewReader(body))
	if err != nil {
		return &PushSendError{Kind: PushErrorPermanent, Code: "unifiedpush_request_invalid", Err: err}
	}
	req.Header.Set("content-type", contentType)
	if contentEncoding != "" {
		req.Header.Set("content-encoding", contentEncoding)
	}
	req.Header.Set("ttl", strconv.Itoa(ttl))
	if payload.Priority == PushPriorityUrgent || payload.Priority == PushPriorityTimeSensitive {
		req.Header.Set("urgency", "high")
	} else {
		req.Header.Set("urgency", "normal")
	}
	if payload.CollapseKey != "" {
		req.Header.Set("topic", payload.CollapseKey)
	}
	if s.vapid != nil {
		authHeader, signErr := s.vapid.SignAuthorizationHeader(dev.PushTarget, s.subject, s.clock().UTC())
		if signErr != nil {
			return &PushSendError{Kind: PushErrorPermanent, Code: "unifiedpush_vapid_failed", Message: "failed to sign vapid header", Err: signErr}
		}
		req.Header.Set("authorization", authHeader)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return &PushSendError{Kind: PushErrorTransient, Code: "unifiedpush_transport_error", Message: "unifiedpush transport failure", Err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	_ = readCappedPushBody(resp.Body)

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return &PushSendError{Kind: PushErrorUnregistered, StatusCode: resp.StatusCode, Code: "unifiedpush_unregistered", Message: "unifiedpush endpoint unregistered"}
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return &PushSendError{Kind: PushErrorTransient, StatusCode: resp.StatusCode, Code: "unifiedpush_transient", Message: "unifiedpush temporary failure"}
	}
	return &PushSendError{Kind: PushErrorPermanent, StatusCode: resp.StatusCode, Code: "unifiedpush_rejected", Message: "unifiedpush rejected push"}
}
