package multimodal

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument    ErrorCode = "invalid_argument"
	ErrorCodeSessionClosed      ErrorCode = "multimodal_session_closed"
	ErrorCodeAdapterUnavailable ErrorCode = "multimodal_adapter_unavailable"
	ErrorCodeEgressDenied       ErrorCode = "egress_denied"
	ErrorCodeSecretUnavailable  ErrorCode = "secret_unavailable"
	ErrorCodeCircuitOpen        ErrorCode = "multimodal_circuit_open"
	ErrorCodeProtocolError      ErrorCode = "multimodal_protocol_error"
	ErrorCodeFrameInvalid       ErrorCode = "multimodal_frame_invalid"
	ErrorCodeBudgetExceeded     ErrorCode = "budget_exceeded"
	ErrorCodeDurationExceeded   ErrorCode = "session_duration_exceeded"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func Wrap(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
