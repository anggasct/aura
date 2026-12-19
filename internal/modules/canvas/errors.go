package canvas

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidSpec         ErrorCode = "canvas_invalid_spec"
	ErrorCodeNotFound            ErrorCode = "canvas_not_found"
	ErrorCodeUnavailable         ErrorCode = "canvas_unavailable"
	ErrorCodeForbidden           ErrorCode = "canvas_forbidden"
	ErrorCodeVersionConflict     ErrorCode = "canvas_version_conflict"
	ErrorCodeIdempotencyConflict ErrorCode = "idempotency_conflict"
	ErrorCodeTaintedOpDenied     ErrorCode = "tainted_panel_operation_denied"
	ErrorCodeInvalidArgument     ErrorCode = "invalid_argument"
	ErrorCodeStorageFailed       ErrorCode = "storage_failed"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapError(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
