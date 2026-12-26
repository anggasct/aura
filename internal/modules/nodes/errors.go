package nodes

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument              ErrorCode = "invalid_argument"
	ErrorCodeNotFound                     ErrorCode = "not_found"
	ErrorCodeConflict                     ErrorCode = "conflict"
	ErrorCodeStorage                      ErrorCode = "storage_error"
	ErrorCodeCapabilityDisabled           ErrorCode = "node_capability_disabled"
	ErrorCodeOSPermissionRevoked          ErrorCode = "node_os_permission_revoked"
	ErrorCodeCapabilityUnsupported        ErrorCode = "node_capability_unsupported"
	ErrorCodeCapabilityUnavailable        ErrorCode = "node_capability_unavailable"
	ErrorCodeNodeOffline                  ErrorCode = "node_offline"
	ErrorCodeNodeNotInUse                 ErrorCode = "node_not_in_use"
	ErrorCodeNodeAmbiguous                ErrorCode = "node_ambiguous"
	ErrorCodeManifestDrift                ErrorCode = "node_manifest_drift"
	ErrorCodeOutcomeUnknown               ErrorCode = "node_outcome_unknown"
	ErrorCodeSecretRedacted               ErrorCode = "node_secret_redacted"
	ErrorCodeInvalidCommandLease          ErrorCode = "invalid_command_lease"
	ErrorCodeRateLimited                  ErrorCode = "rate_limited"
	ErrorCodeDeviceRevoked                ErrorCode = "device_revoked"
	ErrorCodeUnsupportedSigAlg            ErrorCode = "unsupported_sig_alg"
	ErrorCodeInvalidSignature             ErrorCode = "invalid_signature"
	ErrorCodeLeaseExpired                 ErrorCode = "lease_expired"
	ErrorCodeLeaseReplayed                ErrorCode = "lease_replayed"
	ErrorCodeToolTierDenied               ErrorCode = "tool_tier_denied"
	ErrorCodeNodeHalted                   ErrorCode = "remote_node_halted"
	ErrorCodeRemoteNodeOffline            ErrorCode = "remote_node_offline"
	ErrorCodeRemoteNodeCapabilityDisabled ErrorCode = "remote_node_capability_disabled"
	ErrorCodeRemoteNodeManifestDrift      ErrorCode = "remote_node_manifest_drift"
	ErrorCodeRemoteWorkspaceUnapproved    ErrorCode = "remote_workspace_unapproved"
	ErrorCodeRemoteWorkspaceAmbiguous     ErrorCode = "remote_workspace_ambiguous"
	ErrorCodeContainmentUnavailable       ErrorCode = "containment_unavailable"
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
