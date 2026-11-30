package limitation

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument ErrorCode = "limitation_invalid_argument"
	ErrorCodeNotFound        ErrorCode = "limitation_not_found"
	ErrorCodeSecretDetected  ErrorCode = "limitation_secret_detected"
	ErrorCodeRateLimited     ErrorCode = "limitation_rate_limited"
	ErrorCodeAlreadyLinked   ErrorCode = "limitation_already_linked"
	ErrorCodeStorageFailed   ErrorCode = "limitation_storage_failed"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func storageErr(cause error, detail string) error {
	return fault.Wrap(ErrorCodeStorageFailed, detail, cause)
}
