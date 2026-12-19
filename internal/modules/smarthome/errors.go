package smarthome

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument         ErrorCode = "invalid_argument"
	ErrorCodeNotFound                ErrorCode = "smarthome_not_found"
	ErrorCodeConflict                ErrorCode = "smarthome_conflict"
	ErrorCodeStorageFailed           ErrorCode = "storage_failed"
	ErrorCodeUnavailable             ErrorCode = "smarthome_unavailable"
	ErrorCodeBridgeOffline           ErrorCode = "smarthome_bridge_offline"
	ErrorCodeAuthFailed              ErrorCode = "smarthome_auth_failed"
	ErrorCodeHazardDowngradeDenied   ErrorCode = "smarthome_hazard_downgrade_denied"
	ErrorCodeSecurityControlRequired ErrorCode = "smarthome_security_control_required"
	ErrorCodeReadOnlyEntity          ErrorCode = "smarthome_read_only_entity"
	ErrorCodeEntityNotAllowed        ErrorCode = "smarthome_entity_not_allowed"
	ErrorCodeCapabilityUnavailable   ErrorCode = "capability_unavailable"
	ErrorCodePreEffectRefused        ErrorCode = "smarthome_pre_effect_refused"
	ErrorCodeAmbiguousEffect         ErrorCode = "smarthome_ambiguous_effect"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapError(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
