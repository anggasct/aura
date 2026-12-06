package proactive

import "github.com/anggasct/aura/internal/platform/fault"

type ErrorCode string

const (
	ErrorCodeInvalidArgument  ErrorCode = "proactive_invalid_argument"
	ErrorCodeNotFound         ErrorCode = "proactive_not_found"
	ErrorCodeConflict         ErrorCode = "proactive_conflict"
	ErrorCodeDisabled         ErrorCode = "proactive_disabled"
	ErrorCodeBudgetExhausted  ErrorCode = "proactive_budget_exhausted"
	ErrorCodeSourceFailed     ErrorCode = "proactive_source_failed"
	ErrorCodeInvalidCondition ErrorCode = "proactive_invalid_condition"
	ErrorCodeDeliveryFailed   ErrorCode = "proactive_delivery_failed"
)

func errorf(code ErrorCode, detail string) error {
	return fault.New(code, detail)
}

func wrapError(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
