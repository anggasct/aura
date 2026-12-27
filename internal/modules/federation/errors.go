package federation

import "github.com/anggasct/aura/internal/platform/fault"

type ErrorCode string

const (
	ErrorCodeInvalidArgument            ErrorCode = "invalid_argument"
	ErrorCodeNotFound                   ErrorCode = "not_found"
	ErrorCodeConflict                   ErrorCode = "conflict"
	ErrorCodePeerNotApproved            ErrorCode = "a2a_peer_not_approved"
	ErrorCodeClientDisabled             ErrorCode = "a2a_client_disabled"
	ErrorCodeRateLimited                ErrorCode = "a2a_rate_limited"
	ErrorCodeScopeDenied                ErrorCode = "scope_denied"
	ErrorCodeCardDigestMismatch         ErrorCode = "a2a_card_digest_mismatch"
	ErrorCodeSensitiveDetected          ErrorCode = "a2a_secret_detected"
	ErrorCodeSensitiveScreenUnavailable ErrorCode = "a2a_secret_screen_unavailable"
	ErrorCodeEgressDenied               ErrorCode = "egress_denied"
	ErrorCodePayloadTooLarge            ErrorCode = "payload_too_large"
	ErrorCodePeerCallFailed             ErrorCode = "a2a_peer_call_failed"
	ErrorCodeAssertionInvalid           ErrorCode = "a2a_assertion_invalid"
	ErrorCodeGrantRevoked               ErrorCode = "a2a_grant_revoked"
	ErrorCodeGrantExpired               ErrorCode = "a2a_grant_expired"
	ErrorCodeStorage                    ErrorCode = "storage_error"
)

func errInvalidArgument(detail string) error {
	return fault.New(ErrorCodeInvalidArgument, detail)
}
