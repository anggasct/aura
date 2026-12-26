package mcp

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrConfigInvalid         ErrorCode = "mcp_config_invalid"
	ErrCapabilityUnavailable ErrorCode = "mcp_capability_unavailable"
	ErrProtocolUnsupported   ErrorCode = "mcp_protocol_unsupported"
	ErrAuthRequired          ErrorCode = "mcp_auth_required"
	ErrEgressDenied          ErrorCode = "mcp_egress_denied"
	ErrMessageTooLarge       ErrorCode = "mcp_message_too_large"
	ErrSchemaInvalid         ErrorCode = "mcp_schema_invalid"
	ErrServerUnavailable     ErrorCode = "mcp_server_unavailable"
	ErrRequestTimeout        ErrorCode = "mcp_request_timeout"
	ErrResultInvalid         ErrorCode = "mcp_result_invalid"
	ErrTrustRequired         ErrorCode = "mcp_trust_required"
	ErrCircuitOpen           ErrorCode = "dependency_circuit_open"
	ErrStateInvalid          ErrorCode = "oauth_state_invalid"
	ErrStateExpired          ErrorCode = "oauth_state_expired"
	ErrIssuerChanged         ErrorCode = "oauth_issuer_changed"
	ErrRateLimited           ErrorCode = "oauth_rate_limited"
)

type transientFault struct {
	err error
}

func (e transientFault) Error() string     { return e.err.Error() }
func (e transientFault) Unwrap() error     { return e.err }
func (e transientFault) IsTransient() bool { return true }

func isTransientCode(code ErrorCode) bool {
	return code == ErrServerUnavailable || code == ErrRequestTimeout
}

func Errorf(code ErrorCode, format string, args ...any) error {
	err := fault.New(code, fmt.Sprintf(format, args...))
	if isTransientCode(code) {
		return transientFault{err: err}
	}
	return err
}

func Wrap(code ErrorCode, err error, detail string) error {
	wrapped := fault.Wrap(code, detail, err)
	if isTransientCode(code) {
		return transientFault{err: wrapped}
	}
	return wrapped
}
