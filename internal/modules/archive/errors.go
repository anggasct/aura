package archive

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument    ErrorCode = "invalid_argument"
	ErrorCodeUnavailable        ErrorCode = "archive_unavailable"
	ErrorCodeForbidden          ErrorCode = "archive_forbidden"
	ErrorCodeSecretDetected     ErrorCode = "archive_secret_detected"
	ErrorCodeVerificationFailed ErrorCode = "archive_verification_failed"
	ErrorCodeCryptoFailed       ErrorCode = "archive_crypto_failed"
	ErrorCodeUnsupportedSuite   ErrorCode = "archive_unsupported_suite"
	ErrorCodeKeyNotFound        ErrorCode = "archive_key_not_found"
	ErrorCodeStorageFailed      ErrorCode = "archive_storage_failed"
	ErrorCodeIOFailed           ErrorCode = "archive_io_failed"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapError(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
