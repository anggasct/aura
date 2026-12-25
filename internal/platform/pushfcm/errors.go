package pushfcm

import (
	"errors"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument ErrorCode = "invalid_argument"
	ErrorCodeNotConfigured   ErrorCode = "not_configured"
	ErrorCodeUnregistered    ErrorCode = "unregistered"
	ErrorCodeRateLimited     ErrorCode = "rate_limited"
	ErrorCodeTransient       ErrorCode = "transient"
	ErrorCodePermanent       ErrorCode = "permanent"
)

type DeliveryError struct {
	Code       ErrorCode
	StatusCode int
	DetailCode string
	RetryAfter time.Duration
	Message    string
	Err        error
}

func (e *DeliveryError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return string(e.Code)
}

func (e *DeliveryError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func errInvalidArg(msg string) error {
	return fault.New(ErrorCodeInvalidArgument, msg)
}

func newDeliveryError(code ErrorCode, statusCode int, detailCode, msg string, retryAfter time.Duration, cause error) error {
	de := &DeliveryError{
		Code:       code,
		StatusCode: statusCode,
		DetailCode: detailCode,
		RetryAfter: retryAfter,
		Message:    msg,
		Err:        cause,
	}
	return fault.Wrap(code, msg, de)
}

func AsDeliveryError(err error) (*DeliveryError, bool) {
	if err == nil {
		return nil, false
	}
	var de *DeliveryError
	if errors.As(err, &de) {
		return de, true
	}
	return nil, false
}
