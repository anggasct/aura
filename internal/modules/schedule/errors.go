package schedule

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument          ErrorCode = "invalid_argument"
	ErrorCodeExpressionInvalid        ErrorCode = "cron_expression_invalid"
	ErrorCodeTimezoneInvalid          ErrorCode = "cron_timezone_invalid"
	ErrorCodeJobNotFound              ErrorCode = "cron_job_not_found"
	ErrorCodeJobStateInvalid          ErrorCode = "cron_job_state_invalid"
	ErrorCodeOccurrenceConflict       ErrorCode = "cron_occurrence_conflict"
	ErrorCodeRuntimeOverloaded        ErrorCode = "cron_runtime_overloaded"
	ErrorCodeTurnPermanent            ErrorCode = "cron_turn_permanent"
	ErrorCodeDeliveryPending          ErrorCode = "cron_delivery_pending"
	ErrorCodeUnavailable              ErrorCode = "unavailable"
	ErrorCodeCapabilityUnavailable    ErrorCode = "capability_unavailable"
	ErrorCodeScheduleChanged          ErrorCode = "schedule_changed"
	ErrorCodeAutomationNeedsCheck     ErrorCode = "automation_needs_check"
	ErrorCodeAutomationTestRunning    ErrorCode = "automation_test_running"
	ErrorCodeReminderAnswered         ErrorCode = "reminder_answered"
	ErrorCodeSnoozeLimitReached       ErrorCode = "snooze_limit_reached"
	ErrorCodeReminderExpired          ErrorCode = "reminder_expired"
	ErrorCodeReminderAlreadyFired     ErrorCode = "reminder_already_fired"
	ErrorCodeParkedLimitReached       ErrorCode = "parked_limit_reached"
	ErrorCodeCostLimitReached         ErrorCode = "cost_limit_reached"
	ErrorCodeLimitReached             ErrorCode = "limit_reached"
	ErrorCodeRateLimited              ErrorCode = "rate_limited"
	ErrorCodeViewScheduleAccessLocked ErrorCode = "view_schedule_access_locked"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}
