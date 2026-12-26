package meetings

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument       ErrorCode = "invalid_argument"
	ErrorCodeNotFound              ErrorCode = "meeting_not_found"
	ErrorCodeConflict              ErrorCode = "meeting_conflict"
	ErrorCodeOwnerOnly             ErrorCode = "meeting_owner_only"
	ErrorCodeConsentRequired       ErrorCode = "meeting_consent_required"
	ErrorCodeConfidentialLocalOnly ErrorCode = "meeting_confidential_local_only"
	ErrorCodeBotRejected           ErrorCode = "meeting_bot_rejected"
	ErrorCodeBotUnsupported        ErrorCode = "meeting_bot_unsupported"
	ErrorCodeDeviceNotPermitted    ErrorCode = "meeting_device_not_permitted"
	ErrorCodeListenerMismatch      ErrorCode = "meeting_listener_mismatch"
	ErrorCodeLocalSTTMissing       ErrorCode = "meeting_local_stt_missing"
	ErrorCodeLocalLLMMissing       ErrorCode = "meeting_local_llm_missing"
	ErrorCodeSTTMissing            ErrorCode = "meeting_stt_missing"
	ErrorCodeDisclosureStale       ErrorCode = "meeting_disclosure_stale"
	ErrorCodeNotCapturing          ErrorCode = "meeting_not_capturing"
	ErrorCodeMaxDurationReached    ErrorCode = "meeting_max_duration_reached"
	ErrorCodeDraftPayloadChanged   ErrorCode = "meeting_draft_payload_changed"
	ErrorCodeNoteRevisionConflict  ErrorCode = "note_revision_conflict"
	ErrorCodePayloadTooLarge       ErrorCode = "payload_too_large"
	ErrorCodeBudgetExceeded        ErrorCode = "meeting_budget_exceeded"
	ErrorCodeDurationExceeded      ErrorCode = "meeting_duration_exceeded"
	ErrorCodeApprovalRequired      ErrorCode = "meeting_approval_required"
	ErrorCodeRetainAudioDisallowed ErrorCode = "meeting_retain_audio_disallowed"
	ErrorCodeUnavailable           ErrorCode = "meeting_unavailable"
	ErrorCodeStorageFailed         ErrorCode = "storage_failed"
	ErrorCodeDisabled              ErrorCode = "meeting_disabled"
)

func newErr(code ErrorCode, detail string) error {
	return fault.New(code, detail)
}

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapError(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
