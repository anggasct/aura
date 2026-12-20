package appdevice

import (
	"context"
	"errors"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
)

type WebAuthnAssertionVerifier interface {
	VerifyApprovalWebAuthn(ctx context.Context, dev *Device, expectedChallengeDigest []byte, assertion *durable.ApprovalWebAuthnAssertion) error
}

type QuietHoursPolicy interface {
	InQuietHours(now time.Time) (quiet bool, resumeAt time.Time)
}

type FallbackNotifier interface {
	NotifyOwnerFallback(ctx context.Context, eventType, refID, priority string) error
}

type PushWakeupPayload struct {
	V           int    `json:"v"`
	EventType   string `json:"event_type"`
	RefID       string `json:"ref_id"`
	Priority    string `json:"priority"`
	CollapseKey string `json:"collapse_key,omitempty"`
	SentAt      string `json:"sent_at"`
}

type PushSender interface {
	Send(ctx context.Context, dev *Device, payload *PushWakeupPayload) error
}

type PushErrorKind string

const (
	PushErrorTransient    PushErrorKind = "transient"
	PushErrorUnregistered PushErrorKind = "unregistered"
	PushErrorPermanent    PushErrorKind = "permanent"
)

type PushSendError struct {
	Kind       PushErrorKind
	StatusCode int
	Code       string
	Message    string
	Err        error
}

func (e *PushSendError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return string(e.Kind)
}

func (e *PushSendError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func ClassifyPushError(err error) (kind PushErrorKind, code string) {
	if err == nil {
		return "", ""
	}
	var pe *PushSendError
	if errors.As(err, &pe) {
		c := pe.Code
		if c == "" {
			c = string(pe.Kind)
		}
		return pe.Kind, c
	}
	return PushErrorTransient, "transport_error"
}
