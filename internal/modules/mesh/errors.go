package mesh

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument     ErrorCode = "invalid_argument"
	ErrorCodeDisabled            ErrorCode = "mesh_disabled"
	ErrorCodeNotFound            ErrorCode = "mesh_not_found"
	ErrorCodeForbidden           ErrorCode = "mesh_forbidden"
	ErrorCodeUnavailable         ErrorCode = "mesh_unavailable"
	ErrorCodeCryptoFailed        ErrorCode = "mesh_crypto_failed"
	ErrorCodeVerificationFailed  ErrorCode = "mesh_verification_failed"
	ErrorCodeUnsupportedSuite    ErrorCode = "mesh_unsupported_suite"
	ErrorCodeHLCDriftExceeded    ErrorCode = "mesh_hlc_drift_exceeded"
	ErrorCodeCausalCycleDetected ErrorCode = "mesh_causal_cycle_detected"
	ErrorCodeReplayDetected      ErrorCode = "mesh_replay_detected"
	ErrorCodeRelayWithholding    ErrorCode = "mesh_relay_withholding_suspected"
	ErrorCodePendingBufferFull   ErrorCode = "mesh_pending_buffer_full"
	ErrorCodeFrameTooLarge       ErrorCode = "mesh_frame_too_large"
	ErrorCodeQuorumRequired      ErrorCode = "mesh_quorum_required"
	ErrorCodeNotLeader           ErrorCode = "mesh_not_leader"
	ErrorCodeStaleFencingEpoch   ErrorCode = "mesh_stale_fencing_epoch"
	ErrorCodePeerRevoked         ErrorCode = "mesh_peer_revoked"
	ErrorCodeVersionChainInvalid ErrorCode = "mesh_version_chain_invalid"
	ErrorCodeRelayAuthFailed     ErrorCode = "mesh_relay_auth_failed"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapError(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
