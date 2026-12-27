package appdevice

import "github.com/anggasct/aura/internal/platform/fault"

type ErrorCode string

const (
	ErrorCodeInvalidArgument       ErrorCode = "invalid_argument"
	ErrorCodeNotFound              ErrorCode = "device_not_found"
	ErrorCodePairingInvalid        ErrorCode = "pairing_code_invalid"
	ErrorCodePairingUsed           ErrorCode = "pairing_code_used"
	ErrorCodePairingLocked         ErrorCode = "pairing_code_locked"
	ErrorCodePairingExpired        ErrorCode = "pairing_code_expired"
	ErrorCodePairingClaimed        ErrorCode = "credential_already_claimed"
	ErrorCodePairingPending        ErrorCode = "pairing_pending"
	ErrorCodePairingRejected       ErrorCode = "pairing_rejected"
	ErrorCodeDeviceLimit           ErrorCode = "device_limit"
	ErrorCodeDeviceLimitReached    ErrorCode = "device_limit_reached"
	ErrorCodeDeviceRevoked         ErrorCode = "device_revoked"
	ErrorCodeDeviceIdleExpired     ErrorCode = "device_idle_expired"
	ErrorCodeDeviceUnauthorized    ErrorCode = "device_unauthorized"
	ErrorCodeUnlockProofInvalid    ErrorCode = "unlock_proof_invalid"
	ErrorCodeUnlockProofRequired   ErrorCode = "unlock_proof_required"
	ErrorCodeUploadKeyConflict     ErrorCode = "upload_key_conflict"
	ErrorCodePushNotConfigured     ErrorCode = "push_not_configured"
	ErrorCodePushNotAvailable      ErrorCode = "push_not_available"
	ErrorCodePushInvalid           ErrorCode = "push_invalid"
	ErrorCodeDeliveryNotFound      ErrorCode = "delivery_not_found"
	ErrorCodeRoleEscalationDenied  ErrorCode = "role_escalation_denied"
	ErrorCodeQRLoginNotPending     ErrorCode = "qr_login_not_pending"
	ErrorCodeQRLoginCodeMismatch   ErrorCode = "qr_login_code_mismatch"
	ErrorCodeQRLoginAlreadyClaimed ErrorCode = "qr_login_already_claimed"
	ErrorCodeQRLoginLocked         ErrorCode = "qr_login_locked"
	ErrorCodeWrongChoice           ErrorCode = "wrong_choice"
	ErrorCodeBrowserLoginForbidden ErrorCode = "browser_login_forbidden"
	ErrorCodeCLILoginInvalid       ErrorCode = "cli_login_invalid"
	ErrorCodeCLILoginExpired       ErrorCode = "cli_login_expired"
	ErrorCodeCLILoginLocked        ErrorCode = "cli_login_locked"
	ErrorCodeWebSessionNotFound    ErrorCode = "web_session_not_found"
	ErrorCodeMeshDisabled          ErrorCode = "mesh_disabled"
	ErrorCodeLastSignInMethod      ErrorCode = "last_signin_method"
)

func invalidArg(msg string) error {
	return fault.New(ErrorCodeInvalidArgument, msg)
}
