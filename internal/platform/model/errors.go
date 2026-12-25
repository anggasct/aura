package model

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ProviderError struct {
	Status  int
	Code    string
	Type    string
	Message string
}

func (e *ProviderError) Error() string {
	if e == nil {
		return "provider error"
	}
	tag := e.Type
	if tag == "" {
		tag = e.Code
	}
	switch {
	case tag != "" && e.Message != "":
		return fmt.Sprintf("http %d (%s): %s", e.Status, tag, e.Message)
	case tag != "":
		return fmt.Sprintf("http %d (%s)", e.Status, tag)
	case e.Message != "":
		return fmt.Sprintf("http %d: %s", e.Status, e.Message)
	default:
		return fmt.Sprintf("http %d", e.Status)
	}
}

func (e *ProviderError) IsQuotaError() bool {
	if e == nil {
		return false
	}
	if e.Status == http.StatusPaymentRequired {
		return true
	}
	code := strings.ToLower(strings.TrimSpace(e.Code))
	typ := strings.ToLower(strings.TrimSpace(e.Type))
	switch code {
	case "insufficient_quota", "quota_exceeded", "billing_hard_limit_reached":
		return true
	}
	switch typ {
	case "insufficient_quota", "quota_exceeded", "billing_hard_limit_reached":
		return true
	}
	return false
}

type ErrorCode string

const (
	ErrorCodeProtocolInvalid           ErrorCode = "model_protocol_invalid"
	ErrorCodeCapabilityUnsupported     ErrorCode = "model_capability_unsupported"
	ErrorCodeSecretInvalid             ErrorCode = "model_secret_invalid"
	ErrorCodeAuthFailed                ErrorCode = "model_auth_failed"
	ErrorCodeNotFound                  ErrorCode = "model_not_found"
	ErrorCodeRateLimited               ErrorCode = "model_rate_limited"
	ErrorCodeOverloaded                ErrorCode = "model_overloaded"
	ErrorCodeContextTooLong            ErrorCode = "model_context_too_long"
	ErrorCodeContentFiltered           ErrorCode = "model_content_filtered"
	ErrorCodeStreamInvalid             ErrorCode = "model_stream_invalid"
	ErrorCodeConnectionFailed          ErrorCode = "model_connection_failed"
	ErrorCodeRouteInvalid              ErrorCode = "model_route_invalid"
	ErrorCodeBudgetExceeded            ErrorCode = "model_budget_exceeded"
	ErrorCodeDeadlineExceeded          ErrorCode = "model_deadline_exceeded"
	ErrorCodeFallbackExhausted         ErrorCode = "model_fallback_exhausted"
	ErrorCodeFallbackBoundary          ErrorCode = "model_fallback_boundary"
	ErrorCodeVisionBudgetExceeded      ErrorCode = "vision_budget_exceeded"
	ErrorCodeVisionArtifactUnavailable ErrorCode = "vision_artifact_unavailable"
	ErrorCodeProviderInvalid           ErrorCode = "model_provider_invalid"
	ErrorCodeInvalidArgument           ErrorCode = "invalid_argument"
	ErrorCodeLocalModelUnavailable     ErrorCode = "local_model_unavailable"
	ErrorCodePrivacyLocalRedirectBlock ErrorCode = "privacy_local_redirect_blocked"
)

type ErrorClass string

const (
	ErrorClassTransient      ErrorClass = "transient"
	ErrorClassRateLimited    ErrorClass = "rate_limited"
	ErrorClassOverloaded     ErrorClass = "overloaded"
	ErrorClassDeadline       ErrorClass = "deadline"
	ErrorClassAuth           ErrorClass = "auth"
	ErrorClassInvalidRequest ErrorClass = "invalid_request"
	ErrorClassPolicyRejected ErrorClass = "policy_rejected"
	ErrorClassUnsupported    ErrorClass = "unsupported"
	ErrorClassProtocol       ErrorClass = "protocol"
)

func (c ErrorClass) FallbackEligible() bool {
	return c == ErrorClassTransient || c == ErrorClassRateLimited || c == ErrorClassOverloaded
}

func ClassifyError(err error) ErrorClass {
	if err == nil {
		return ErrorClassInvalidRequest
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return ErrorClassDeadline
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return ErrorClassDeadline
	}
	if isTransientError(err) {
		return ErrorClassTransient
	}

	code, hasCode := fault.CodeOf[ErrorCode](err)
	if hasCode {
		switch code {
		case ErrorCodeRateLimited:
			return ErrorClassRateLimited
		case ErrorCodeOverloaded:
			return ErrorClassOverloaded
		case ErrorCodeDeadlineExceeded:
			return ErrorClassDeadline
		case ErrorCodeSecretInvalid, ErrorCodeAuthFailed:
			return ErrorClassAuth
		case ErrorCodeContentFiltered, ErrorCodePrivacyLocalRedirectBlock:
			return ErrorClassPolicyRejected
		case ErrorCodeCapabilityUnsupported:
			return ErrorClassUnsupported
		case ErrorCodeContextTooLong, ErrorCodeRouteInvalid:
			return ErrorClassInvalidRequest
		case ErrorCodeProtocolInvalid, ErrorCodeFallbackBoundary:
			return ErrorClassProtocol
		case ErrorCodeConnectionFailed, ErrorCodeStreamInvalid:
			return ErrorClassTransient
		case ErrorCodeNotFound:
			return ErrorClassInvalidRequest
		case ErrorCodeBudgetExceeded:
			return ErrorClassDeadline
		case ErrorCodeFallbackExhausted, ErrorCodeLocalModelUnavailable:
			return ErrorClassOverloaded
		case ErrorCodeVisionBudgetExceeded, ErrorCodeVisionArtifactUnavailable:
			return ErrorClassInvalidRequest
		case ErrorCodeProviderInvalid, ErrorCodeInvalidArgument:
			return ErrorClassInvalidRequest
		}
	}

	if errors.Is(err, ErrRateLimited) {
		return ErrorClassRateLimited
	}
	if errors.Is(err, ErrOverloaded) {
		return ErrorClassOverloaded
	}
	if errors.Is(err, ErrAuthFailed) {
		return ErrorClassAuth
	}
	if errors.Is(err, ErrContentFiltered) {
		return ErrorClassPolicyRejected
	}
	if errors.Is(err, ErrContextTooLong) || errors.Is(err, ErrModelNotFound) || errors.Is(err, ErrInvalidToolCall) {
		return ErrorClassInvalidRequest
	}
	if errors.Is(err, ErrConnectionFailed) || errors.Is(err, ErrStreamIdle) || errors.Is(err, ErrStreamTruncated) {
		return ErrorClassTransient
	}
	return ErrorClassInvalidRequest
}

var (
	ErrRateLimited      = errors.New("model: rate limited")
	ErrAuthFailed       = errors.New("model: authentication failed")
	ErrModelNotFound    = errors.New("model: model not found")
	ErrOverloaded       = errors.New("model: provider overloaded")
	ErrContentFiltered  = errors.New("model: content filtered")
	ErrContextTooLong   = errors.New("model: context too long")
	ErrInvalidToolCall  = errors.New("model: invalid tool call")
	ErrConnectionFailed = errors.New("model: connection failed")
	ErrStreamIdle       = errors.New("model: stream idle timeout")
	ErrStreamTruncated  = errors.New("model: stream ended before the terminal event")
)

func NoModelConfiguredError() error {
	return newError(ErrorCodeNotFound, "", "", "no model configured yet — configure a provider in Settings -> Models")
}

func newError(code ErrorCode, model, capability, detail string) error {
	return fault.New(code, subject(model, capability, detail))
}

func subject(model, capability, detail string) string {
	parts := make([]string, 0, 3)
	if model != "" {
		parts = append(parts, model)
	}
	if capability != "" {
		parts = append(parts, capability)
	}
	parts = append(parts, detail)
	return strings.Join(parts, ": ")
}

func codedError(code ErrorCode, cause error, detail string) error {
	return fault.Wrap(code, detail, cause)
}
