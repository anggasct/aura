package staff

import (
	"errors"
	"fmt"
	"strings"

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
	ErrorCodeGeneralDisabled    ErrorCode = "staff_general_disabled"
	ErrorCodeBudgetExceeded     ErrorCode = "staff_budget_exceeded"
	ErrorCodeTaskNotMessageable ErrorCode = "staff_task_not_messageable"
	ErrorCodeGroupNotFound      ErrorCode = "staff_group_not_found"
	ErrorCodeGroupClosed        ErrorCode = "staff_group_closed"
	ErrorCodeGroupPaused        ErrorCode = "staff_group_paused"
	ErrorCodeTaskCycle          ErrorCode = "staff_task_cycle"
	ErrorCodeCheckRequired      ErrorCode = "staff_check_required"
	ErrorCodePrivateDependency  ErrorCode = "staff_private_dependency"
	ErrorCodePrivateResult      ErrorCode = "staff_private_result"
	ErrorCodeAccessTooLow       ErrorCode = "staff_access_too_low"
	ErrorCodeNoTools            ErrorCode = "staff_no_tools"
	ErrorCodeCopyUnavailable    ErrorCode = "staff_copy_unavailable"
	ErrorCodeSnapshotFailed     ErrorCode = "staff_snapshot_failed"
	ErrorCodeRuntimeOverloaded  ErrorCode = "runtime_overloaded"
)

type CopyUnavailableReason string

const (
	CopyUnavailableNoCommit  CopyUnavailableReason = "no_commit"
	CopyUnavailableDisabled  CopyUnavailableReason = "disabled"
	CopyUnavailableNoSpace   CopyUnavailableReason = "no_space"
	CopyUnavailableGitFailed CopyUnavailableReason = "git_failed"
)

type copyUnavailableCause struct {
	reason CopyUnavailableReason
	cause  error
}

func (e *copyUnavailableCause) Error() string {
	if e.cause != nil {
		return e.cause.Error()
	}
	return string(e.reason)
}

func (e *copyUnavailableCause) Unwrap() error {
	return e.cause
}

func CopyUnavailableError(reason CopyUnavailableReason, detail string, cause error) error {
	wrapped := &copyUnavailableCause{reason: reason, cause: cause}
	msg := strings.TrimSpace(detail)
	if msg == "" {
		msg = fmt.Sprintf("separate copy unavailable (%s)", reason)
	}
	return fault.Wrap(ErrorCodeCopyUnavailable, msg, wrapped)
}

func CopyUnavailableReasonOf(err error) CopyUnavailableReason {
	var target *copyUnavailableCause
	if errors.As(err, &target) && target != nil && target.reason != "" {
		return target.reason
	}
	return CopyUnavailableGitFailed
}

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
