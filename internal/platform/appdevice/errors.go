package appdevice

import "github.com/anggasct/aura/internal/platform/fault"

type ErrorCode string

const (
	ErrorCodeInvalidArgument      ErrorCode = "invalid_argument"
	ErrorCodeNotFound             ErrorCode = "device_not_found"
	ErrorCodePairingInvalid       ErrorCode = "pairing_code_invalid"
	ErrorCodePairingLocked        ErrorCode = "pairing_code_locked"
	ErrorCodePairingExpired       ErrorCode = "pairing_code_expired"
	ErrorCodePairingClaimed       ErrorCode = "credential_already_claimed"
	ErrorCodePairingPending       ErrorCode = "pairing_pending"
	ErrorCodePairingRejected      ErrorCode = "pairing_rejected"
	ErrorCodeDeviceLimitReached   ErrorCode = "device_limit_reached"
	ErrorCodeDeviceRevoked        ErrorCode = "device_revoked"
	ErrorCodeDeviceIdleExpired    ErrorCode = "device_idle_expired"
	ErrorCodeDeviceUnauthorized   ErrorCode = "device_unauthorized"
	ErrorCodeUnlockProofInvalid   ErrorCode = "unlock_proof_invalid"
	ErrorCodeUploadKeyConflict    ErrorCode = "upload_key_conflict"
	ErrorCodePushNotConfigured    ErrorCode = "push_not_configured"
	ErrorCodePushInvalid          ErrorCode = "push_invalid"
	ErrorCodeRoleEscalationDenied ErrorCode = "role_escalation_denied"
)

func invalidArg(msg string) error {
	return fault.New(ErrorCodeInvalidArgument, msg)
}
