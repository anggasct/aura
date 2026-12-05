package plan

import "github.com/anggasct/aura/internal/platform/fault"

type ErrorCode string

const (
	ErrorCodeInvalidArgument       ErrorCode = "invalid_argument"
	ErrorCodePlanNotFound          ErrorCode = "plan_not_found"
	ErrorCodePlanTooLarge          ErrorCode = "plan_too_large"
	ErrorCodePlanInvalidState      ErrorCode = "plan_invalid_state"
	ErrorCodePlanStepBlocked       ErrorCode = "plan_step_blocked"
	ErrorCodeApprovalRequired      ErrorCode = "approval_required"
	ErrorCodePolicyDenied          ErrorCode = "policy_denied"
	ErrorCodeCapabilityUnavailable ErrorCode = "capability_unavailable"
	ErrorCodeStorageFailed         ErrorCode = "plan_storage_failed"
)

func (c ErrorCode) ErrorCode() string {
	return string(c)
}

func errPlan(code ErrorCode, detail string) error {
	return fault.New(code, detail)
}

func wrapPlan(code ErrorCode, detail string, err error) error {
	return fault.Wrap(code, detail, err)
}
