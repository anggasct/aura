package cdp

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument   ErrorCode = "browser_invalid_argument"
	ErrorCodePolicyDenied      ErrorCode = "browser_policy_denied"
	ErrorCodeNotFound          ErrorCode = "browser_not_found"
	ErrorCodeSelectorAmbiguous ErrorCode = "browser_selector_ambiguous"
	ErrorCodeURLMismatch       ErrorCode = "browser_url_mismatch"
	ErrorCodeResourceExhausted ErrorCode = "browser_resource_exhausted"
	ErrorCodeTimeout           ErrorCode = "browser_timeout"
	ErrorCodeProcessFailed     ErrorCode = "browser_process_failed"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func Wrapf(code ErrorCode, err error, format string, args ...any) error {
	return fault.Wrap(code, fmt.Sprintf(format, args...), err)
}
