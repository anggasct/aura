package selfimprove

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeDisabled           ErrorCode = "improve_disabled"
	ErrorCodeInvalidArgument    ErrorCode = "improve_invalid_argument"
	ErrorCodeNotFound           ErrorCode = "improve_not_found"
	ErrorCodeConflict           ErrorCode = "improve_conflict"
	ErrorCodeProtectedCore      ErrorCode = "improve_protected_core"
	ErrorCodeTaintedForbidden   ErrorCode = "improve_tainted_forbidden"
	ErrorCodeStaleTarget        ErrorCode = "improve_stale_target"
	ErrorCodeBudgetExceeded     ErrorCode = "improve_budget_exceeded"
	ErrorCodeProofFailed        ErrorCode = "improve_proof_failed"
	ErrorCodeRedactionFailed    ErrorCode = "improve_redaction_failed"
	ErrorCodeStorageUnavailable ErrorCode = "improve_storage_unavailable"
)

func errf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapErr(code ErrorCode, detail string, cause error) error {
	if cause == nil {
		return fault.New(code, detail)
	}
	return fault.Wrap(code, detail, cause)
}
