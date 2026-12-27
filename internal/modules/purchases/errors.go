package purchases

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument             ErrorCode = "purchase_invalid_argument"
	ErrorCodeDisabled                    ErrorCode = "purchase_disabled"
	ErrorCodePolicyDenied                ErrorCode = "purchase_policy_denied"
	ErrorCodeLimitExceeded               ErrorCode = "purchase_limit_exceeded"
	ErrorCodeBiometricRequired           ErrorCode = "purchase_biometric_required"
	ErrorCodeOrderNotFound               ErrorCode = "purchase_order_not_found"
	ErrorCodeOrderExpired                ErrorCode = "purchase_order_expired"
	ErrorCodeOrderMismatch               ErrorCode = "purchase_order_mismatch"
	ErrorCodeReconciliationPending       ErrorCode = "purchase_reconciliation_pending"
	ErrorCodeCardIssueFailed             ErrorCode = "purchase_card_issue_failed"
	ErrorCodeCardDeclined                ErrorCode = "purchase_card_declined"
	ErrorCodeVerificationRequired        ErrorCode = "purchase_verification_required"
	ErrorCodeCheckoutFailed              ErrorCode = "purchase_checkout_failed"
	ErrorCodeAnomalyDetected             ErrorCode = "purchase_anomaly_detected"
	ErrorCodeConstitutionCeilingExceeded ErrorCode = "constitution_ceiling_exceeded"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapError(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
