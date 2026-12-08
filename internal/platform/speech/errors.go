package speech

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument       ErrorCode = "speech_invalid_argument"
	ErrorCodeUnsupportedMedia      ErrorCode = "speech_unsupported_media"
	ErrorCodeAudioTooLarge         ErrorCode = "speech_audio_too_large"
	ErrorCodeDurationExceeded      ErrorCode = "speech_duration_exceeded"
	ErrorCodeProviderUnavailable   ErrorCode = "speech_provider_unavailable"
	ErrorCodeRateLimited           ErrorCode = "speech_rate_limited"
	ErrorCodeAuthFailed            ErrorCode = "speech_auth_failed"
	ErrorCodeTimeout               ErrorCode = "speech_timeout"
	ErrorCodeInvalidAudio          ErrorCode = "speech_invalid_audio"
	ErrorCodeBudgetExceeded        ErrorCode = "speech_budget_exceeded"
	ErrorCodeSynthesisFailed       ErrorCode = "speech_synthesis_failed"
	ErrorCodeCapabilityUnavailable ErrorCode = "speech_capability_unavailable"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapf(code ErrorCode, cause error, msg string) error {
	return fault.Wrap(code, msg, cause)
}

func isTransientCode(code ErrorCode) bool {
	switch code {
	case ErrorCodeProviderUnavailable, ErrorCodeRateLimited, ErrorCodeTimeout:
		return true
	default:
		return false
	}
}
