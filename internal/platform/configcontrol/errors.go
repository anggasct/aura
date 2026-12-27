package configcontrol

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	configErrorPrefix ErrorCode = "config_"

	ErrorCodeInvalidArgument             ErrorCode = "config_invalid_argument"
	ErrorCodeRevisionConflict            ErrorCode = "config_revision_conflict"
	ErrorCodeRevisionNotFound            ErrorCode = "config_revision_not_found"
	ErrorCodeFieldLocked                 ErrorCode = "config_field_locked"
	ErrorCodeTier3Bootstrap              ErrorCode = "tier3_bootstrap_only"
	ErrorCodeUnlockRequired              ErrorCode = "config_unlock_required"
	ErrorCodeUnlockInvalid               ErrorCode = "config_unlock_invalid"
	ErrorCodeSecretNotFound              ErrorCode = "secret_not_found"
	ErrorCodeSecretInUse                 ErrorCode = "secret_in_use"
	ErrorCodeFileSecretRefForbidden      ErrorCode = configErrorPrefix + "file_secret_ref_forbidden"
	ErrorCodeLegacySecretNotFound        ErrorCode = "legacy_secret_not_found"
	ErrorCodeLegacySecretChanged         ErrorCode = "legacy_secret_changed"
	ErrorCodeLegacySecretStillReferenced ErrorCode = "legacy_secret_still_referenced"
	ErrorCodeMeshScopeViolation          ErrorCode = "config_mesh_scope_violation"
	ErrorCodeEnvelopeInvalid             ErrorCode = "config_envelope_invalid"
	ErrorCodeWebAuthnInvalid             ErrorCode = "webauthn_invalid"
	ErrorCodeSetupAlreadyClaimed         ErrorCode = "setup_already_claimed"
	ErrorCodeSetupAlreadyFinished        ErrorCode = "setup_already_finished"
	ErrorCodeSetupCheckRequired          ErrorCode = "setup_check_required"
	ErrorCodeSetupTokenInvalid           ErrorCode = "setup_token_invalid"
	ErrorCodeSetupTokenExpired           ErrorCode = "setup_token_expired" //nolint:gosec // error code constant
	ErrorCodeCheckRunning                ErrorCode = "check_running"
	ErrorCodeRateLimited                 ErrorCode = "rate_limited"
	ErrorCodeUnavailable                 ErrorCode = "config_unavailable"
	ErrorCodePersonaToolsPolicyRequired  ErrorCode = "persona_tools_policy_required"
	ErrorCodeLastSignInMethod            ErrorCode = "last_signin_method"
	ErrorCodeWebAuthnNotFound            ErrorCode = "webauthn_credential_not_found"
	ErrorCodeUndoConflict                ErrorCode = "undo_conflict"
	ErrorCodeUndoNotAllowed              ErrorCode = "undo_not_allowed"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapError(code ErrorCode, msg string, err error) error {
	return fault.Wrap(code, msg, err)
}
