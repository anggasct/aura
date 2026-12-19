package imagegen

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument       ErrorCode = "invalid_argument"
	ErrorCodeCapabilityUnsupported ErrorCode = "imagegen_capability_unsupported"
	ErrorCodeBudgetExceeded        ErrorCode = "imagegen_budget_exceeded"
	ErrorCodePriceUnknown          ErrorCode = "usage_price_unknown"
	ErrorCodeContentRefused        ErrorCode = "imagegen_content_refused"
	ErrorCodeTaintEgressBlocked    ErrorCode = "taint_egress_blocked"
	ErrorCodeOutputInvalid         ErrorCode = "imagegen_output_invalid"
	ErrorCodeArtifactUnavailable   ErrorCode = "imagegen_artifact_unavailable"
	ErrorCodePermissionDenied      ErrorCode = "permission_denied"
	ErrorCodeNotFound              ErrorCode = "not_found"
	ErrorCodeUnavailable           ErrorCode = "unavailable"
	ErrorCodeTurnCancelled         ErrorCode = "turn_cancelled"
	ErrorCodeRateLimited           ErrorCode = "model_rate_limited"
	ErrorCodeOverloaded            ErrorCode = "model_overloaded"
	ErrorCodeAuthFailed            ErrorCode = "model_auth_failed"
	ErrorCodeProviderFailed        ErrorCode = "imagegen_provider_failed"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapError(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}

func errNilArgument(name string) error {
	return fault.New(ErrorCodeInvalidArgument, fmt.Sprintf("imagegen: %s must not be nil", name))
}
