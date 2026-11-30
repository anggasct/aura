package codemode

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument  ErrorCode = "invalid_argument"
	ErrorCodeDisabled         ErrorCode = "code_mode_disabled"
	ErrorCodeUnavailable      ErrorCode = "code_mode_unavailable"
	ErrorCodePolicyDenied     ErrorCode = "code_mode_policy_denied"
	ErrorCodeRecursionDenied  ErrorCode = "code_mode_recursion_denied"
	ErrorCodeToolNotFound     ErrorCode = "code_mode_tool_not_found"
	ErrorCodeToolNotAllowed   ErrorCode = "code_mode_tool_not_allowed"
	ErrorCodeApprovalRequired ErrorCode = "code_mode_approval_required"
	ErrorCodeBudgetExceeded   ErrorCode = "code_mode_budget_exceeded"
	ErrorCodeProtocolError    ErrorCode = "code_mode_protocol_error"
	ErrorCodeTimeout          ErrorCode = "code_mode_timeout"
	ErrorCodeScriptError      ErrorCode = "code_mode_script_error"
	ErrorCodeSandboxFailed    ErrorCode = "code_mode_sandbox_failed"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func Wrap(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
