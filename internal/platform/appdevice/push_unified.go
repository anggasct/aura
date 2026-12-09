package appdevice

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"github.com/anggasct/aura/internal/platform/egress"
)

type UnifiedPushSenderOptions struct {
	Resolver   egress.Resolver
	HTTPClient *http.Client
}

type UnifiedPushSender struct {
	resolver egress.Resolver
	client   *http.Client
}

func NewUnifiedPushSender(opts *UnifiedPushSenderOptions) *UnifiedPushSender {
	if opts == nil {
		return &UnifiedPushSender{
			client: newHardenedPushClient(nil, nil),
		}
	}
	return &UnifiedPushSender{
		resolver: opts.Resolver,
		client:   newHardenedPushClient(opts.Resolver, opts.HTTPClient),
	}
}

func (s *UnifiedPushSender) Send(ctx context.Context, dev *Device, payload *PushWakeupPayload) error {
	if s == nil || s.client == nil || dev == nil || payload == nil {
		return &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushNotConfigured), Message: "unifiedpush sender is not configured"}
	}
	if _, err := egress.Validate(ctx, dev.PushTarget, s.resolver); err != nil {
		return &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushInvalid), Message: "unifiedpush endpoint denied by egress policy", Err: err}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, pushCallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, dev.PushTarget, bytes.NewReader(body))
	if err != nil {
		return &PushSendError{Kind: PushErrorPermanent, Code: "unifiedpush_request_invalid", Err: err}
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("ttl", "300")
	if payload.Priority == PushPriorityUrgent || payload.Priority == PushPriorityTimeSensitive {
		req.Header.Set("urgency", "high")
	} else {
		req.Header.Set("urgency", "normal")
	}
	if payload.CollapseKey != "" {
		req.Header.Set("topic", payload.CollapseKey)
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
