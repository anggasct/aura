package child

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument      ErrorCode = "invalid_argument"
	ErrorCodeChildInvalid         ErrorCode = "child_invalid"
	ErrorCodeChildNotFound        ErrorCode = "child_not_found"
	ErrorCodeChildConflict        ErrorCode = "child_conflict"
	ErrorCodeChildUnavailable     ErrorCode = "child_unavailable"
	ErrorCodeChildDepthExceeded   ErrorCode = "child_depth_exceeded"
	ErrorCodeChildSpawnDenied     ErrorCode = "child_spawn_forbidden"
	ErrorCodeChildForbidden       ErrorCode = "child_forbidden"
	ErrorCodeBudgetExceeded       ErrorCode = "child_budget_exceeded"
	ErrorCodeGroupBudgetExceeded  ErrorCode = "group_budget_exceeded"
	ErrorCodeRuntimeOverloaded    ErrorCode = "runtime_overloaded"
	ErrorCodeTurnDeadlineExceeded ErrorCode = "turn_deadline_exceeded"
	ErrorCodeTurnCancelled        ErrorCode = "turn_cancelled"
	ErrorCodeHarvestDirtyTarget   ErrorCode = "child_harvest_dirty_target"
	ErrorCodeHarvestDirtyChild    ErrorCode = "child_harvest_dirty_child"
	ErrorCodeHarvestConflict      ErrorCode = "child_harvest_conflict"
	ErrorCodeHarvestAlreadyDone   ErrorCode = "child_harvest_already_done"
	ErrorCodeHarvestNotWorktree   ErrorCode = "child_harvest_not_worktree"
	ErrorCodeStaffCheckRequired   ErrorCode = "staff_check_required"
	ErrorCodeStaffPrivateResult   ErrorCode = "staff_private_result"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func Wrapf(code ErrorCode, cause error, format string, args ...any) error {
	return fault.Wrap(code, fmt.Sprintf(format, args...), cause)
}

func errNilArgument(name string) error {
	return fault.New(ErrorCodeInvalidArgument, name+" must not be nil")
}
