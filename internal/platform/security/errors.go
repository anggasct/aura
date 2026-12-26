package security

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument  ErrorCode = "invalid_argument"
	ErrorCodeStorageFailed    ErrorCode = "security_storage_failed"
	ErrorCodeLooseningRefused ErrorCode = "security_loosening_refused"
	ErrorCodeNotFound         ErrorCode = "security_not_found"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}
