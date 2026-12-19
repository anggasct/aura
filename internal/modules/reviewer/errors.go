package reviewer

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument ErrorCode = "invalid_argument"
	ErrorCodeNotFound        ErrorCode = "not_found"
	ErrorCodeConflict        ErrorCode = "conflict"
	ErrorCodeRuleTooBroad    ErrorCode = "reviewer_rule_too_broad"
	ErrorCodeRuleIneligible  ErrorCode = "reviewer_rule_ineligible"
	ErrorCodeBudgetExceeded  ErrorCode = "usage_budget_exceeded"
	ErrorCodeSecretDetected  ErrorCode = "reviewer_secret_detected"
	ErrorCodeForbidden       ErrorCode = "forbidden"
	ErrorCodeTokenInvalid    ErrorCode = "token_invalid"
	ErrorCodeTokenExpired    ErrorCode = "token_expired"
	ErrorCodeStorage         ErrorCode = "storage_error"
)

func errf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapStorageErr(detail string, cause error) error {
	return fault.Wrap(ErrorCodeStorage, detail, cause)
}
