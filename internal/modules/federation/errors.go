package federation

import "github.com/anggasct/aura/internal/platform/fault"

type ErrorCode string

const (
	ErrorCodeInvalidArgument            ErrorCode = "invalid_argument"
	ErrorCodeNotFound                   ErrorCode = "not_found"
	ErrorCodeConflict                   ErrorCode = "conflict"
	ErrorCodePeerNotApproved            ErrorCode = "a2a_peer_not_approved"
	ErrorCodeCardDigestMismatch         ErrorCode = "a2a_card_digest_mismatch"
	ErrorCodeSensitiveDetected          ErrorCode = "a2a_secret_detected"
	ErrorCodeSensitiveScreenUnavailable ErrorCode = "a2a_secret_screen_unavailable"
	ErrorCodeEgressDenied               ErrorCode = "egress_denied"
	ErrorCodePayloadTooLarge            ErrorCode = "payload_too_large"
	ErrorCodePeerCallFailed             ErrorCode = "a2a_peer_call_failed"
	ErrorCodeStorage                    ErrorCode = "storage_error"
)

func errInvalidArgument(detail string) error {
	return fault.New(ErrorCodeInvalidArgument, detail)
}
