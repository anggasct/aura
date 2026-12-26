package inbox

import (
	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument ErrorCode = "invalid_argument"
	ErrorCodeInvalidCursor   ErrorCode = "invalid_cursor"
	ErrorCodeNotFound        ErrorCode = "not_found"
	ErrorCodeUnavailable     ErrorCode = "unavailable"
	ErrorCodePolicyDenied    ErrorCode = "policy_denied"
)

func errorf(code ErrorCode, msg string) error {
	return fault.New(code, msg)
}
