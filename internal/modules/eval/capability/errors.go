package capability

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	errorCodePrefix = "eval_"

	ErrorCodeInvalidArgument    ErrorCode = errorCodePrefix + "invalid_argument"
	ErrorCodeNotFound           ErrorCode = errorCodePrefix + "not_found"
	ErrorCodeConflict           ErrorCode = errorCodePrefix + "conflict"
	ErrorCodeSecretDetected     ErrorCode = errorCodePrefix + "secret_detected"
	ErrorCodeRateLimited        ErrorCode = errorCodePrefix + "rate_limited"
	ErrorCodeInvalidState       ErrorCode = errorCodePrefix + "invalid_state"
	ErrorCodeRunFailed          ErrorCode = errorCodePrefix + "run_failed"
	ErrorCodeBudgetExhausted    ErrorCode = errorCodePrefix + "budget_exhausted"
	ErrorCodeModelUnpriced      ErrorCode = errorCodePrefix + "model_unpriced"
	ErrorCodeRegressionDetected ErrorCode = errorCodePrefix + "regression_detected"
	ErrorCodeStorageFailed      ErrorCode = errorCodePrefix + "storage_failed"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func storageErr(cause error, detail string) error {
	return fault.Wrap(ErrorCodeStorageFailed, detail, cause)
}
