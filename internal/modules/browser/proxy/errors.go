package proxy

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument ErrorCode = "browser_invalid_argument"
	ErrorCodePolicyDenied    ErrorCode = "browser_policy_denied"
	ErrorCodeProxyFailed     ErrorCode = "browser_process_failed"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}
