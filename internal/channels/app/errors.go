package appchannel

import "github.com/anggasct/aura/internal/platform/fault"

type ErrorCode string

const (
	ErrorCodeInvalidArgument  ErrorCode = "invalid_argument"
	ErrorCodeInvalidCursor    ErrorCode = "invalid_cursor"
	ErrorCodeUnauthorized     ErrorCode = "unauthorized"
	ErrorCodeForbidden        ErrorCode = "forbidden"
	ErrorCodeCapabilityDenied ErrorCode = "capability_denied"
	ErrorCodeNotFound         ErrorCode = "not_found"
	ErrorCodeRateLimited      ErrorCode = "rate_limited"
	ErrorCodePayloadTooLarge  ErrorCode = "payload_too_large"
	ErrorCodeConflict         ErrorCode = "conflict"
	ErrorCodeUnavailable      ErrorCode = "unavailable"
	ErrorCodeConnectionFailed ErrorCode = "connection_failed"

	ErrorCodeSkillUnavailable      ErrorCode = "skill_unavailable"
	ErrorCodeOperationNotFound     ErrorCode = "operation_not_found"
	ErrorCodeOperationNotExposed   ErrorCode = "operation_not_exposed"
	ErrorCodePreviewStale          ErrorCode = "preview_stale"
	ErrorCodeRewindConflict        ErrorCode = "rewind_conflict"
	ErrorCodeUnlockProofRequired   ErrorCode = "unlock_proof_required"
	ErrorCodeUnlockProofInvalid    ErrorCode = "unlock_proof_invalid"
	ErrorCodeConfirmationRequired  ErrorCode = "confirmation_required"
	ErrorCodeOperationFailed       ErrorCode = "operation_failed"
	ErrorCodeCSRFOrOriginRejected  ErrorCode = "csrf_or_origin_rejected"
	ErrorCodeWorkspacePathDenied   ErrorCode = "workspace_path_denied"
	ErrorCodeClientUpgradeRequired ErrorCode = "client_upgrade_required"
	ErrorCodeOriginUnknown         ErrorCode = "origin_unknown"
	ErrorCodePhoneUnreachable      ErrorCode = "phone_unreachable"
	ErrorCodeRelayUnreachable      ErrorCode = "relay_unreachable"
	ErrorCodeConfigLocked          ErrorCode = "config_locked"
	ErrorCodeUnlockRequired        ErrorCode = "unlock_required"
	ErrorCodeCheckRunning          ErrorCode = "check_running"
	ErrorCodeSetupCheckRequired    ErrorCode = "setup_check_required"
	ErrorCodeSetupAlreadyFinished  ErrorCode = "setup_already_finished"
	ErrorCodePushNotAvailable      ErrorCode = "push_not_available"
	ErrorCodeOAuthStateInvalid     ErrorCode = "oauth_state_invalid"
	ErrorCodeOAuthStateExpired     ErrorCode = "oauth_state_expired"
	ErrorCodeOAuthAccountChanged   ErrorCode = "oauth_account_changed"
	ErrorCodeOAuthIssuerChanged    ErrorCode = "oauth_issuer_changed"
	ErrorCodeAppUnavailable        ErrorCode = "app_unavailable"
	ErrorCodeAuraStopped           ErrorCode = "aura_stopped"
	ErrorCodeModelUnavailable      ErrorCode = "model_unavailable"
	ErrorCodeSettingLocked         ErrorCode = "setting_locked"
)

func invalidArg(msg string) error {
	return fault.New(ErrorCodeInvalidArgument, msg)
}
