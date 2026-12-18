package attachments

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument ErrorCode = "invalid_argument"
	ErrorCodeNotFound        ErrorCode = "attachments_not_found"
	ErrorCodeForbidden       ErrorCode = "attachments_forbidden"
	ErrorCodeUnavailable     ErrorCode = "attachments_unavailable"
	ErrorCodeTooLarge        ErrorCode = "attachments_too_large"
	ErrorCodeUnsupported     ErrorCode = "attachments_unsupported"
	ErrorCodeStorageFailed   ErrorCode = "storage_failed"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapError(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
