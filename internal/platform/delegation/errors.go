package delegation

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument      ErrorCode = "delegation_invalid_argument"
	ErrorCodeNotFound             ErrorCode = "delegation_not_found"
	ErrorCodeAttenuationViolation ErrorCode = "delegation_attenuation_violation"
	ErrorCodeDepthExceeded        ErrorCode = "delegation_depth_exceeded"
	ErrorCodeTokenInvalid         ErrorCode = "delegation_token_invalid"
	ErrorCodeTokenExpired         ErrorCode = "delegation_token_expired"
	ErrorCodeTokenRevoked         ErrorCode = "delegation_token_revoked"
	ErrorCodeTokenExhausted       ErrorCode = "delegation_token_exhausted"
	ErrorCodeHalted               ErrorCode = "delegation_halted"
	ErrorCodeEgressDenied         ErrorCode = "delegation_egress_denied"
	ErrorCodeExchangeFailed       ErrorCode = "delegation_exchange_failed"
	ErrorCodeReceiptInvalid       ErrorCode = "delegation_receipt_invalid"
	ErrorCodeSignatureInvalid     ErrorCode = "delegation_signature_invalid"
	ErrorCodeStorage              ErrorCode = "delegation_storage"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapError(code ErrorCode, detail string, cause error) error {
	if cause == nil {
		return fault.New(code, detail)
	}
	return fault.Wrap(code, detail, cause)
}
