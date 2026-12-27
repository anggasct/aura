package goals

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeGoalNotFound      ErrorCode = "goal_not_found"
	ErrorCodeGoalInvalid       ErrorCode = "goal_invalid"
	ErrorCodeGoalConflict      ErrorCode = "goal_conflict"
	ErrorCodeGoalForbidden     ErrorCode = "goal_forbidden"
	ErrorCodeEnvelopeForbidden ErrorCode = "goal_envelope_forbidden"
	ErrorCodeEnvelopeExpanded  ErrorCode = "goal_envelope_expanded"
	ErrorCodePlanNotFound      ErrorCode = "goal_plan_not_found"
	ErrorCodeDigestMismatch    ErrorCode = "goal_digest_mismatch"
	ErrorCodeBudgetInvalid     ErrorCode = "goal_budget_invalid"
	ErrorCodeDependencyInvalid ErrorCode = "goal_dependency_invalid"
	ErrorCodeGoalLimitReached  ErrorCode = "goal_limit_reached"
	ErrorCodeQuestionNotFound  ErrorCode = "goal_question_not_found"
	ErrorCodeQuestionAnswered  ErrorCode = "goal_question_answered"
	ErrorCodeInvalidArgument   ErrorCode = "invalid_argument"
	ErrorCodeStorageFailed     ErrorCode = "storage_failed"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapError(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
