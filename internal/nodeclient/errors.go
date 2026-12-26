package nodeclient

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument        ErrorCode = "invalid_argument"
	ErrorCodeInvalidConfig          ErrorCode = "invalid_config"
	ErrorCodePermissionDenied       ErrorCode = "permission_denied"
	ErrorCodeUnsupportedSigAlg      ErrorCode = "unsupported_sig_alg"
	ErrorCodeInvalidSignature       ErrorCode = "invalid_signature"
	ErrorCodeLeaseExpired           ErrorCode = "lease_expired"
	ErrorCodeLeaseReplayed          ErrorCode = "lease_replayed"
	ErrorCodeActionNotFound         ErrorCode = "action_not_found"
	ErrorCodeExecutionFailed        ErrorCode = "execution_failed"
	ErrorCodeNetworkFailed          ErrorCode = "network_failed"
	ErrorCodeDeviceRevoked          ErrorCode = "device_revoked"
	ErrorCodeNodeHalted             ErrorCode = "remote_node_halted"
	ErrorCodeContainmentUnavailable ErrorCode = "containment_unavailable"
)

func newErr(code ErrorCode, detail string) error {
	return fault.New(code, detail)
}

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapErr(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
