package mcpserver

import "github.com/anggasct/aura/internal/platform/fault"

type ErrorCode string

const (
	ErrorCodeInvalidArgument    ErrorCode = "invalid_argument"
	ErrorCodeOperationForbidden ErrorCode = "mcp_server_operation_forbidden"
	ErrorCodeDaemonUnavailable  ErrorCode = "daemon_unavailable"
	ErrorCodeApprovalRequired   ErrorCode = "approval_required"
	ErrorCodeApprovalDenied     ErrorCode = "approval_denied"
	ErrorCodeScopeDenied        ErrorCode = "scope_denied"
	ErrorCodeOriginDenied       ErrorCode = "origin_denied"
	ErrorCodeSessionNotFound    ErrorCode = "session_not_found"
	ErrorCodeRateLimited        ErrorCode = "rate_limit_exceeded"
	ErrorCodeInternal           ErrorCode = "internal_error"
)

func errInvalidArgument(detail string) error {
	return fault.New(ErrorCodeInvalidArgument, detail)
}
