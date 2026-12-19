package constitution

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument      ErrorCode = "invalid_argument"
	ErrorCodeNotFound             ErrorCode = "not_found"
	ErrorCodeForbidden            ErrorCode = "forbidden"
	ErrorCodeConflict             ErrorCode = "conflict"
	ErrorCodeUnavailable          ErrorCode = "unavailable"
	ErrorCodeRollbackDetected     ErrorCode = "constitution_rollback_detected"
	ErrorCodeHalted               ErrorCode = "constitution_halted"
	ErrorCodeDenied               ErrorCode = "constitution_denied"
	ErrorCodeSignatureInvalid     ErrorCode = "signature_invalid"
	ErrorCodeEstateQuorumError    ErrorCode = "estate_quorum_failed"
	ErrorCodeEstateQuorumRequired ErrorCode = "estate_quorum_required"
	ErrorCodeInternal             ErrorCode = "internal"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapError(code ErrorCode, msg string, cause error) error {
	return fault.Wrap(code, msg, cause)
}

func IsCode(err error, code ErrorCode) bool {
	got, ok := fault.CodeOf[ErrorCode](err)
	return ok && got == code
}
