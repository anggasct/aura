package commandcenter

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeUnavailable           ErrorCode = "cc_unavailable"
	ErrorCodeInvalidArgument       ErrorCode = "cc_invalid_argument"
	ErrorCodeRunNotFound           ErrorCode = "cc_run_not_found"
	ErrorCodeRunTerminal           ErrorCode = "cc_run_terminal"
	ErrorCodeRunLimitExceeded      ErrorCode = "cc_run_limit_exceeded"
	ErrorCodeWorkerConflict        ErrorCode = "cc_worker_conflict"
	ErrorCodeWorkerLimitExceeded   ErrorCode = "cc_worker_limit_exceeded"
	ErrorCodeWorkerNotBound        ErrorCode = "cc_worker_not_bound"
	ErrorCodeMessageLimitExceeded  ErrorCode = "cc_message_limit_exceeded"
	ErrorCodeBudgetExceeded        ErrorCode = "cc_budget_exceeded"
	ErrorCodeWakeupDepthExceeded   ErrorCode = "cc_wakeup_depth_exceeded"
	ErrorCodeVerificationExhausted ErrorCode = "cc_verification_exhausted"
	ErrorCodeVerifierInvalidOutput ErrorCode = "cc_verifier_invalid_output"
	ErrorCodePermissionDenied      ErrorCode = "cc_permission_denied"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func Wrapf(code ErrorCode, cause error, format string, args ...any) error {
	return fault.Wrap(code, fmt.Sprintf(format, args...), cause)
}
