package diagnostics

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument ErrorCode = "invalid_argument"
	ErrorCodeNotFound        ErrorCode = "not_found"
	ErrorCodeStorage         ErrorCode = "storage_error"
	ErrorCodeDisabled        ErrorCode = "diagnostics_disabled"
	ErrorCodeDSNInvalid      ErrorCode = "sentry_dsn_invalid"
)

func newError(code ErrorCode, detail string) error {
	return fault.New(code, detail)
}

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapError(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
