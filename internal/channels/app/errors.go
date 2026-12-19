package appchannel

import "github.com/anggasct/aura/internal/platform/fault"

type ErrorCode string

const (
	ErrorCodeInvalidArgument  ErrorCode = "invalid_argument"
	ErrorCodeUnauthorized     ErrorCode = "unauthorized"
	ErrorCodeForbidden        ErrorCode = "forbidden"
	ErrorCodeCapabilityDenied ErrorCode = "capability_denied"
	ErrorCodeNotFound         ErrorCode = "not_found"
	ErrorCodeRateLimited      ErrorCode = "rate_limited"
	ErrorCodePayloadTooLarge  ErrorCode = "payload_too_large"
	ErrorCodeConflict         ErrorCode = "conflict"
	ErrorCodeUnavailable      ErrorCode = "unavailable"
	ErrorCodeConnectionFailed ErrorCode = "connection_failed"
)

func invalidArg(msg string) error {
	return fault.New(ErrorCodeInvalidArgument, msg)
}
