package connector

import "errors"

type Code string

const (
	CodeInvalidArgument  Code = "invalid_argument"
	CodeUnknownTool      Code = "unknown_tool"
	CodeNotFound         Code = "not_found"
	CodeUnauthorized     Code = "unauthorized"
	CodeForbidden        Code = "forbidden"
	CodeRateLimited      Code = "rate_limited"
	CodeValidationFailed Code = "validation_failed"
	CodeRequestRejected  Code = "request_rejected"
	CodeNotMergeable     Code = "not_mergeable"
	CodeHeadSHAMismatch  Code = "head_sha_mismatch"
	CodePRNotOpen        Code = "pr_not_open"
	CodePRIsDraft        Code = "pr_is_draft"
	CodeDiffTooLarge     Code = "diff_too_large"
	CodeResponseTooLarge Code = "response_too_large"
	CodeResponseInvalid  Code = "response_invalid"
	CodeUpstream         Code = "upstream_error"
	CodeRequestFailed    Code = "request_failed"
	CodeEgressDenied     Code = "egress_denied"
)

type Error struct {
	Code Code
}

func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	return "github connector: " + string(e.Code)
}

func (e *Error) ErrorCode() string {
	if e == nil {
		return string(CodeUpstream)
	}
	return string(e.Code)
}

func fail(code Code) error {
	return &Error{Code: code}
}

func codeOf(err error) (Code, bool) {
	var target *Error
	if errors.As(err, &target) && target != nil {
		return target.Code, true
	}
	return "", false
}
