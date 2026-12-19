package avatar

import "github.com/anggasct/aura/internal/platform/fault"

type ErrorCode string

const (
	ErrorCodeInvalidArgument         ErrorCode = "avatar_invalid_argument"
	ErrorCodeInvalidManifest         ErrorCode = "avatar_invalid_manifest"
	ErrorCodeInvalidPreset           ErrorCode = "avatar_invalid_preset"
	ErrorCodeLikenessConsentRequired ErrorCode = "avatar_likeness_consent_required"
	ErrorCodeImpersonationRefused    ErrorCode = "avatar_impersonation_refused"
	ErrorCodeConsentSignatureInvalid ErrorCode = "avatar_consent_signature_invalid"
	ErrorCodeConsentRevoked          ErrorCode = "avatar_consent_revoked"
	ErrorCodeImageRejected           ErrorCode = "avatar_image_rejected"
	ErrorCodeNotFound                ErrorCode = "avatar_not_found"
	ErrorCodeForbidden               ErrorCode = "avatar_forbidden"
	ErrorCodeUnavailable             ErrorCode = "avatar_unavailable"
	ErrorCodeStorage                 ErrorCode = "avatar_storage_error"
)

func errorf(code ErrorCode, detail string) error {
	return fault.New(code, detail)
}

func wrapErr(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
