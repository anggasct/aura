package bots

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument ErrorCode = "invalid_argument"
	ErrorCodeNotFound        ErrorCode = "bots_not_found"
	ErrorCodeUnavailable     ErrorCode = "bots_unavailable"
	ErrorCodeBlocked         ErrorCode = "bots_blocked"
	ErrorCodeLimitExceeded   ErrorCode = "bots_limit_exceeded"
	ErrorCodeSpendExceeded   ErrorCode = "bots_spend_exceeded"
	ErrorCodeRateLimited     ErrorCode = "bots_rate_limited"
	ErrorCodeSilent          ErrorCode = "bots_silent"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}
