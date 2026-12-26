package backupcrypto

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument ErrorCode = "invalid_argument"
	ErrorCodeInvalidWord     ErrorCode = "invalid_word"
	ErrorCodeInvalidEnvelope ErrorCode = "invalid_envelope"
	ErrorCodeDecryptFailed   ErrorCode = "decrypt_failed"
	ErrorCodeTampered        ErrorCode = "tampered"
	ErrorCodeBusy            ErrorCode = "busy"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapError(code ErrorCode, message string, cause error) error {
	return fault.Wrap(code, message, cause)
}
