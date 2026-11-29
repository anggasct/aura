package coding

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument ErrorCode = "coding_invalid_argument"
	ErrorCodeAccessDenied    ErrorCode = "coding_access_denied"
	ErrorCodePolicyDenied    ErrorCode = "coding_policy_denied"
	ErrorCodeNotFound        ErrorCode = "coding_not_found"
	ErrorCodeNotARepo        ErrorCode = "coding_not_a_repo"
	ErrorCodeUnavailable     ErrorCode = "coding_unavailable"
	ErrorCodeTimeout         ErrorCode = "coding_timeout"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}
