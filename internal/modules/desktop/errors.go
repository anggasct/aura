package desktop

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument          ErrorCode = "invalid_argument"
	ErrorCodeStorageFailed            ErrorCode = "storage_failed"
	ErrorCodeCapabilityUnavailable    ErrorCode = "desktop_capability_unavailable"
	ErrorCodePolicyDenied             ErrorCode = "desktop_policy_denied"
	ErrorCodeAppNotAllowed            ErrorCode = "desktop_app_not_allowed"
	ErrorCodeDeviceLocked             ErrorCode = "desktop_device_locked"
	ErrorCodeManifestDrift            ErrorCode = "desktop_manifest_drift"
	ErrorCodeCommitStepRequired       ErrorCode = "desktop_commit_step_required"
	ErrorCodeSecretInPlaintext        ErrorCode = "desktop_secret_in_plaintext"
	ErrorCodeSessionNotFound          ErrorCode = "desktop_session_not_found"
	ErrorCodeSessionPaused            ErrorCode = "desktop_session_paused"
	ErrorCodePanicAborted             ErrorCode = "desktop_panic_aborted"
	ErrorCodeDoomLoopDetected         ErrorCode = "desktop_doom_loop_detected"
	ErrorCodeUnexpectedDialog         ErrorCode = "desktop_unexpected_dialog"
	ErrorCodeRateLimited              ErrorCode = "desktop_rate_limited"
	ErrorCodeStepLimitExceeded        ErrorCode = "desktop_step_limit_exceeded"
	ErrorCodeResourceExhausted        ErrorCode = "desktop_resource_exhausted"
	ErrorCodeTimeout                  ErrorCode = "desktop_timeout"
	ErrorCodeBackendFailed            ErrorCode = "desktop_backend_failed"
	ErrorCodeGuideModeReadOnly        ErrorCode = "astral_guide_mode_readonly"
	ErrorCodePrivacyMaskFailed        ErrorCode = "astral_privacy_mask_failed"
	ErrorCodeLocalEgressRequired      ErrorCode = "astral_local_egress_required"
	ErrorCodeLocalGrounderUnavailable ErrorCode = "astral_local_grounder_unavailable"
	ErrorCodeGroundingLowConfidence   ErrorCode = "astral_grounding_low_confidence"
	ErrorCodeEgressBlocked            ErrorCode = "egress_blocked"
	ErrorCodeSessionNotCompleted      ErrorCode = "desktop_session_not_completed"
	ErrorCodeAlreadyCompiled          ErrorCode = "desktop_skill_already_compiled"
	ErrorCodeTargetNodeAmbiguous      ErrorCode = "desktop_target_node_ambiguous"
	ErrorCodeNodeBusy                 ErrorCode = "desktop_node_busy"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func Wrapf(code ErrorCode, cause error, format string, args ...any) error {
	return fault.Wrap(code, fmt.Sprintf(format, args...), cause)
}
