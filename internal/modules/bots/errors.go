package bots

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument     ErrorCode = "invalid_argument"
	ErrorCodeNotFound            ErrorCode = "bots_not_found"
	ErrorCodeUnavailable         ErrorCode = "bots_unavailable"
	ErrorCodeBlocked             ErrorCode = "bots_blocked"
	ErrorCodeLimitExceeded       ErrorCode = "bots_limit_exceeded"
	ErrorCodeSpendExceeded       ErrorCode = "bots_spend_exceeded"
	ErrorCodeRateLimited         ErrorCode = "bots_rate_limited"
	ErrorCodeSilent              ErrorCode = "bots_silent"
	ErrorCodeSafetyFailed        ErrorCode = "safety_failed"
	ErrorCodeNonSafetyFailed     ErrorCode = "bots_non_safety_failed"
	ErrorCodeVersionNotFound     ErrorCode = "bots_version_not_found"
	ErrorCodeVersionConflict     ErrorCode = "bots_version_conflict"
	ErrorCodeTestBudgetExhausted ErrorCode = "bots_test_budget_exhausted"
	ErrorCodeSyncRateLimited     ErrorCode = "bots_sync_rate_limited"
	ErrorCodeNotABot             ErrorCode = "bots_not_a_bot"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}
