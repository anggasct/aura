package document

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument ErrorCode = "document_invalid_argument"
	ErrorCodeTooLarge        ErrorCode = "document_too_large"
	ErrorCodeUnsupported     ErrorCode = "document_unsupported"
	ErrorCodeNotUTF8         ErrorCode = "document_not_utf8"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}
