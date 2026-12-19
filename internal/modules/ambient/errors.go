package ambient

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument       ErrorCode = "invalid_argument"
	ErrorCodeNotFound              ErrorCode = "ambient_not_found"
	ErrorCodeConflict              ErrorCode = "ambient_conflict"
	ErrorCodeStorageFailed         ErrorCode = "storage_failed"
	ErrorCodeUnavailable           ErrorCode = "ambient_unavailable"
	ErrorCodeOwnerOnly             ErrorCode = "ambient_owner_only"
	ErrorCodeNodeInactive          ErrorCode = "ambient_node_inactive"
	ErrorCodeCapabilitiesMismatch  ErrorCode = "ambient_capabilities_mismatch"
	ErrorCodeOSPermissionDenied    ErrorCode = "ambient_os_permission_denied"
	ErrorCodeAuthFailed            ErrorCode = "ambient_auth_failed"
	ErrorCodeSigAlgUnsupported     ErrorCode = "ambient_sig_alg_unsupported"
	ErrorCodePayloadTooLarge       ErrorCode = "ambient_payload_too_large"
	ErrorCodeRateLimited           ErrorCode = "ambient_rate_limited"
	ErrorCodeEventTimestampSkew    ErrorCode = "ambient_event_timestamp_skew"
	ErrorCodeEventDuplicate        ErrorCode = "ambient_event_duplicate"
	ErrorCodeHazardClassMismatch   ErrorCode = "ambient_hazard_class_mismatch"
	ErrorCodeFreshApprovalRequired ErrorCode = "ambient_fresh_approval_required"
	ErrorCodeTaintedRefused        ErrorCode = "ambient_tainted_refused"
	ErrorCodePreconditionUntrusted ErrorCode = "ambient_precondition_untrusted"
	ErrorCodePreconditionFailed    ErrorCode = "ambient_precondition_failed"
	ErrorCodeNodeUnreachable       ErrorCode = "ambient_node_unreachable"
	ErrorCodeLeaseExpired          ErrorCode = "ambient_lease_expired"
	ErrorCodeLeaseReplayed         ErrorCode = "ambient_lease_replayed"
	ErrorCodeLeaseInvalid          ErrorCode = "ambient_lease_invalid"
	ErrorCodeConstitutionHalted    ErrorCode = "ambient_constitution_halted"
	ErrorCodeCapabilityUnavailable ErrorCode = "capability_unavailable"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapError(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
