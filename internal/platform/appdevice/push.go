package appdevice

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
)

const (
	pushCallTimeout    = 10 * time.Second
	maxPushRespBytes   = 64 * 1024
	pushRedirectErrMsg = "push transport redirects are forbidden"
)

var errPushRedirectBlocked = errors.New(pushRedirectErrMsg)

func hardenPushClient(base *http.Client) *http.Client {
	cloned := *base
	cloned.Timeout = pushCallTimeout
	cloned.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return errPushRedirectBlocked
	}
	return &cloned
}

func newHardenedPushClient(resolver egress.Resolver, override *http.Client) *http.Client {
	if override != nil {
		return hardenPushClient(override)
	}
	return hardenPushClient(egress.NewAPIClient(resolver))
}

func readCappedPushBody(r io.Reader) []byte {
	if r == nil {
		return nil
	}
	raw, _ := io.ReadAll(io.LimitReader(r, maxPushRespBytes))
	return raw
}

func jwtBase64URL(raw []byte) string {
	return base64.RawURLEncoding.EncodeToString(raw)
}

type RouterPushSender struct {
	Gateway     PushSender
	APNs        PushSender
	FCM         PushSender
	UnifiedPush PushSender
}

func (r *RouterPushSender) Send(ctx context.Context, dev *Device, payload *PushWakeupPayload) error {
	if r == nil || dev == nil || payload == nil {
		return &PushSendError{Kind: PushErrorPermanent, Code: "invalid_push_request", Message: "push request is incomplete"}
	}
	switch dev.PushProvider {
	case PushProviderGateway:
		if r.Gateway == nil {
			return &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushNotAvailable), Message: "push gateway sender is not available"}
		}
		return r.Gateway.Send(ctx, dev, payload)
	case PushProviderAPNs:
		if r.APNs == nil {
			return &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushNotConfigured), Message: "apns push sender is not configured"}
		}
		return r.APNs.Send(ctx, dev, payload)
	case PushProviderFCM:
		if r.FCM == nil {
			return &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushNotConfigured), Message: "fcm push sender is not configured"}
		}
		return r.FCM.Send(ctx, dev, payload)
	case PushProviderUnifiedPush:
		if r.UnifiedPush == nil {
			return &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushNotConfigured), Message: "unifiedpush sender is not configured"}
		}
		return r.UnifiedPush.Send(ctx, dev, payload)
	default:
		return &PushSendError{Kind: PushErrorPermanent, Code: "unsupported_push_provider", Message: "unsupported push provider"}
	}
}
