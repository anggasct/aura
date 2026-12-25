package usage

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument     ErrorCode = "invalid_argument"
	ErrorCodePriceNotFound       ErrorCode = "usage_price_not_found"
	ErrorCodePriceVersionInvalid ErrorCode = "usage_price_version_invalid"
	ErrorCodeReservationConflict ErrorCode = "usage_reservation_conflict"
	ErrorCodeBudgetExceeded      ErrorCode = "usage_budget_exceeded"
	ErrorCodePoolBudgetExceeded  ErrorCode = "usage_pool_budget_exceeded"
	ErrorCodeScopeBudgetExceeded ErrorCode = "usage_scope_budget_exceeded"
	ErrorCodeGroupBudgetExceeded ErrorCode = "usage_group_budget_exceeded"
	ErrorCodeReservationNotFound ErrorCode = "usage_reservation_not_found"
	ErrorCodeUsageMismatch       ErrorCode = "usage_mismatch"
)

type RefusalReason string

const (
	RefusalReasonDaily     RefusalReason = "daily"
	RefusalReasonMonthly   RefusalReason = "monthly"
	RefusalReasonPrincipal RefusalReason = "principal"
	RefusalReasonPool      RefusalReason = "pool"
	RefusalReasonScope     RefusalReason = "scope"
	RefusalReasonGroup     RefusalReason = "group"
)

type BudgetRefusal struct {
	Reason      RefusalReason
	LimitMicros int64
	ResetsAt    time.Time
}

type budgetRefusalError struct {
	refusal BudgetRefusal
}

func (e *budgetRefusalError) Error() string {
	if e == nil {
		return ""
	}
	return string(e.refusal.Reason)
}

func (e *budgetRefusalError) Unwrap() error {
	return ErrBudgetExceeded
}

func BudgetRefusalOf(err error) (BudgetRefusal, bool) {
	var target *budgetRefusalError
	if errors.As(err, &target) && target != nil {
		return target.refusal, true
	}
	return BudgetRefusal{}, false
}

func FormatBudgetRefusalText(reason RefusalReason, limitMicros int64, provider string) string {
	providerName := strings.TrimSpace(provider)
	if providerName == "" {
		providerName = "your AI provider"
	}
	switch reason {
	case RefusalReasonDaily:
		if limitMicros > 0 {
			return fmt.Sprintf("Today's %s limit is reached. Nothing more goes to %s until midnight unless you allow it.", formatUSDLimit(limitMicros), providerName)
		}
		return fmt.Sprintf("Today's spending limit is reached. Nothing more goes to %s until midnight unless you allow it.", providerName)
	case RefusalReasonMonthly:
		if limitMicros > 0 {
			return fmt.Sprintf("This month's %s limit is reached. Nothing more goes to %s until next month unless you allow it.", formatUSDLimit(limitMicros), providerName)
		}
		return fmt.Sprintf("This month's spending limit is reached. Nothing more goes to %s until next month unless you allow it.", providerName)
	case RefusalReasonPrincipal, RefusalReasonPool, RefusalReasonScope:
		return "A spending limit stopped this. You can adjust limits in Settings, Budget."
	case RefusalReasonGroup:
		if limitMicros > 0 {
			return fmt.Sprintf("This team job paused at its %s spending limit.", formatUSDLimit(limitMicros))
		}
		return "This team job paused at its spending limit."
	default:
		return ""
	}
}

func formatUSDLimit(micros int64) string {
	if micros%1_000_000 == 0 {
		return fmt.Sprintf("$%d", micros/1_000_000)
	}
	if micros%10_000 == 0 {
		return fmt.Sprintf("$%d.%02d", micros/1_000_000, (micros%1_000_000)/10_000)
	}
	formatted := fmt.Sprintf("$%d.%06d", micros/1_000_000, micros%1_000_000)
	return strings.TrimRight(formatted, "0")
}

var (
	ErrBudgetExceeded = errors.New("usage: budget exceeded")
	ErrPriceNotFound  = errors.New("usage: no applicable price record")

	errReservationNotFound = errors.New("usage: reservation not found in conflict recovery")

	errSettlementNotFound = errors.New("usage: settlement not found in conflict recovery")
)

func codedError(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}

func refusalError(code ErrorCode, detail string, refusal BudgetRefusal) error {
	return fault.Wrap(code, detail, &budgetRefusalError{refusal: refusal})
}

func isUniqueViolation(err error) bool {
	return fault.HasCode(sqlite.Classify(err), sqlite.ErrorCodeConstraintUnique)
}
