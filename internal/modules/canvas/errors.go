package canvas

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidSpec           ErrorCode = "canvas_invalid_spec"
	ErrorCodeNotFound              ErrorCode = "canvas_not_found"
	ErrorCodeUnavailable           ErrorCode = "canvas_unavailable"
	ErrorCodeForbidden             ErrorCode = "canvas_forbidden"
	ErrorCodeVersionConflict       ErrorCode = "canvas_version_conflict"
	ErrorCodeIdempotencyConflict   ErrorCode = "idempotency_conflict"
	ErrorCodeTaintedOpDenied       ErrorCode = "tainted_panel_operation_denied"
	ErrorCodeInvalidArgument       ErrorCode = "invalid_argument"
	ErrorCodeStorageFailed         ErrorCode = "storage_failed"
	ErrorCodeViewInvalidSpec       ErrorCode = "view_invalid_spec"
	ErrorCodeViewLimitReached      ErrorCode = "view_limit_reached"
	ErrorCodeViewNotFound          ErrorCode = "view_not_found"
	ErrorCodeViewUpdating          ErrorCode = "view_updating"
	ErrorCodeViewNeedsCheck        ErrorCode = "view_needs_check"
	ErrorCodeViewPausedBudget      ErrorCode = "view_paused_budget"
	ErrorCodeNewerVersion          ErrorCode = "newer_version"
	ErrorCodeSubdailyLimitReached  ErrorCode = "subdaily_view_limit_reached"
	ErrorCodeHighCostConfirmReq    ErrorCode = "high_cost_confirmation_required"
	ErrorCodeAppReadOnlyUnverified ErrorCode = "app_readonly_unverified"
	ErrorCodeExportUnsupported     ErrorCode = "export_unsupported"
	ErrorCodeMCPBridgeRateLimited  ErrorCode = "mcp_bridge_rate_limited"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapError(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
