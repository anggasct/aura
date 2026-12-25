package staff

import (
	"errors"
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument    ErrorCode = "staff_invalid_argument"
	ErrorCodeUnavailable        ErrorCode = "staff_unavailable"
	ErrorCodePermissionDenied   ErrorCode = "staff_permission_denied"
	ErrorCodeNotFound           ErrorCode = "staff_not_found"
	ErrorCodeConflict           ErrorCode = "staff_conflict"
	ErrorCodeFanOutExceeded     ErrorCode = "staff_fan_out_exceeded"
	ErrorCodeClarificationLimit ErrorCode = "staff_clarification_limit"
	ErrorCodeSpecialistDenied   ErrorCode = "staff_specialist_denied"
	ErrorCodeBudgetExceeded     ErrorCode = "staff_budget_exceeded"
	ErrorCodeTaskNotMessageable ErrorCode = "staff_task_not_messageable"
	ErrorCodeGroupNotFound      ErrorCode = "staff_group_not_found"
	ErrorCodeGroupClosed        ErrorCode = "staff_group_closed"
	ErrorCodeGroupPaused        ErrorCode = "staff_group_paused"
	ErrorCodeTaskCycle          ErrorCode = "staff_task_cycle"
	ErrorCodeCheckRequired      ErrorCode = "staff_check_required"
	ErrorCodePrivateDependency  ErrorCode = "staff_private_dependency"
	ErrorCodePrivateResult      ErrorCode = "staff_private_result"
	ErrorCodeRuntimeOverloaded  ErrorCode = "runtime_overloaded"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func Wrapf(code ErrorCode, cause error, format string, args ...any) error {
	return fault.Wrap(code, fmt.Sprintf(format, args...), cause)
}

func errNilArgument(name string) error {
	return Errorf(ErrorCodeInvalidArgument, "%s must not be nil", name)
}

type preFlightError struct {
	err error
}

func (e *preFlightError) Error() string {
	return e.err.Error()
}

func (e *preFlightError) Unwrap() error {
	return e.err
}

func markPreFlight(err error) error {
	if err == nil {
		return nil
	}
	return &preFlightError{err: err}
}

func isPreFlight(err error) bool {
	var pf *preFlightError
	return errors.As(err, &pf)
}
