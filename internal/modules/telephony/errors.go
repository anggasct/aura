package telephony

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument             ErrorCode = "invalid_argument"
	ErrorCodeNotFound                    ErrorCode = "not_found"
	ErrorCodeDisabled                    ErrorCode = "telephony_disabled"
	ErrorCodeEmergencyNumberBlocked      ErrorCode = "telephony_emergency_number_blocked"
	ErrorCodeRecordingDisclosureRequired ErrorCode = "telephony_recording_disclosure_required"
	ErrorCodeConstitutionHalted          ErrorCode = "telephony_constitution_halted"
	ErrorCodeBudgetExceeded              ErrorCode = "telephony_budget_exceeded"
	ErrorCodeQuietHours                  ErrorCode = "telephony_quiet_hours"
	ErrorCodeCooldownActive              ErrorCode = "telephony_cooldown_active"
	ErrorCodeInvalidState                ErrorCode = "telephony_invalid_state"
	ErrorCodeProviderUnconfigured        ErrorCode = "telephony_provider_unconfigured"
	ErrorCodeCallTokenInvalid            ErrorCode = "telephony_call_token_invalid"
	ErrorCodeApprovalRequired            ErrorCode = "telephony_approval_required"
	ErrorCodeApprovalDisplayTooLarge     ErrorCode = "approval_display_too_large"
	ErrorCodeStorage                     ErrorCode = "storage_error"
)

func codedError(code ErrorCode, detail string, cause error) error {
	if cause != nil {
		return fault.Wrap(code, detail, cause)
	}
	return fault.New(code, detail)
}

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}
