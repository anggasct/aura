package benchmark

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument    ErrorCode = "benchmark_invalid_argument"
	ErrorCodeNotFound           ErrorCode = "benchmark_not_found"
	ErrorCodeConflict           ErrorCode = "benchmark_conflict"
	ErrorCodePolicyDenied       ErrorCode = "benchmark_policy_denied"
	ErrorCodeSecretDetected     ErrorCode = "benchmark_secret_detected"
	ErrorCodeSourceChanged      ErrorCode = "benchmark_source_changed"
	ErrorCodeInvalidState       ErrorCode = "benchmark_invalid_state"
	ErrorCodeRunFailed          ErrorCode = "benchmark_run_failed"
	ErrorCodeBudgetExhausted    ErrorCode = "benchmark_budget_exhausted"
	ErrorCodeModelUnpriced      ErrorCode = "benchmark_model_unpriced"
	ErrorCodeRegressionDetected ErrorCode = "benchmark_regression_detected"
	ErrorCodeStorageFailed      ErrorCode = "benchmark_storage_failed"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapError(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
