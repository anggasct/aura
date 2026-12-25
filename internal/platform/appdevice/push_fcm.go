package appdevice

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/pushfcm"
	"github.com/anggasct/aura/internal/platform/relayproto"
)

type FCMSenderOptions struct {
	ProjectID          string
	ServiceAccountJSON func() (string, error)
	BaseURL            string
	TokenURI           string
	Resolver           egress.Resolver
	HTTPClient         *http.Client
	Clock              func() time.Time
}

type FCMSender struct {
	sender *pushfcm.Sender
}

func NewFCMSender(opts *FCMSenderOptions) *FCMSender {
	if opts == nil {
		return &FCMSender{}
	}
	return &FCMSender{
		sender: pushfcm.NewSender(&pushfcm.SenderOptions{
			ProjectID:          opts.ProjectID,
			ServiceAccountJSON: opts.ServiceAccountJSON,
			BaseURL:            opts.BaseURL,
			TokenURI:           opts.TokenURI,
			HTTPClient:         newHardenedPushClient(opts.Resolver, opts.HTTPClient),
			Clock:              opts.Clock,
		}),
	}
}

func (s *FCMSender) Send(ctx context.Context, dev *Device, payload *PushWakeupPayload) error {
	if s == nil || s.sender == nil || dev == nil || payload == nil {
		return &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushNotConfigured), Message: "fcm sender is not configured"}
	}
	priority := pushfcm.PriorityNormal
	if payload.Priority == PushPriorityUrgent || payload.Priority == PushPriorityTimeSensitive {
		priority = pushfcm.PriorityHigh
	}
	ttl := time.Duration(payload.TTLSeconds) * time.Second
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	var err error
	if len(payload.Ciphertext) > 0 {
		encodedBody, encErr := relayproto.EncodeWebPushGatewayBody(payload.Ciphertext)
		if encErr != nil {
			return &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushInvalid), Message: "invalid encrypted fcm body", Err: encErr}
		}
		err = s.sender.SendEncrypted(ctx, dev.PushTarget, encodedBody, priority, ttl)
	} else {
		err = s.sender.Send(ctx, &pushfcm.Message{
			Token: dev.PushTarget,
			Data: map[string]string{
				"v":            strconv.Itoa(payload.V),
				"event_type":   payload.EventType,
				"ref_id":       payload.RefID,
				"priority":     payload.Priority,
				"collapse_key": payload.CollapseKey,
				"sent_at":      payload.SentAt,
			},
			Priority:    priority,
			TTL:         ttl,
			CollapseKey: payload.CollapseKey,
		})
	}
	if err == nil {
		return nil
	}
	de, hasDetail := pushfcm.AsDeliveryError(err)
	statusCode := 0
	detailCode := ""
	msg := err.Error()
	if hasDetail {
		statusCode = de.StatusCode
		detailCode = de.DetailCode
		if de.Message != "" {
			msg = de.Message
		}
	}
	switch {
	case fault.HasCode(err, pushfcm.ErrorCodeUnregistered):
		return &PushSendError{Kind: PushErrorUnregistered, StatusCode: statusCode, Code: detailCode, Message: msg, Err: err}
	case fault.HasCode(err, pushfcm.ErrorCodeRateLimited), fault.HasCode(err, pushfcm.ErrorCodeTransient):
		return &PushSendError{Kind: PushErrorTransient, StatusCode: statusCode, Code: detailCode, Message: msg, Err: err}
	case fault.HasCode(err, pushfcm.ErrorCodeNotConfigured):
		return &PushSendError{Kind: PushErrorPermanent, StatusCode: statusCode, Code: string(ErrorCodePushNotConfigured), Message: msg, Err: err}
	default:
		return &PushSendError{Kind: PushErrorPermanent, StatusCode: statusCode, Code: detailCode, Message: msg, Err: err}
	}
}
