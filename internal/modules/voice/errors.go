package voice

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/speech"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument       ErrorCode = "voice_invalid_argument"
	ErrorCodeNotConfigured         ErrorCode = "voice_not_configured"
	ErrorCodeCapabilityUnavailable ErrorCode = "voice_capability_unavailable"
	ErrorCodeNotAllowed            ErrorCode = "voice_not_allowed"
	ErrorCodeAlreadyJoined         ErrorCode = "voice_already_joined"
	ErrorCodeStorage               ErrorCode = "voice_storage_error"
	ErrorCodeBudgetExceeded        ErrorCode = "voice_budget_exceeded"
	ErrorCodeAuthFailed            ErrorCode = "voice_auth_failed"
	ErrorCodeProviderUnavailable   ErrorCode = "voice_provider_unavailable"
	ErrorCodeTranscriptionFailed   ErrorCode = "voice_transcription_failed"
	ErrorCodeSynthesisFailed       ErrorCode = "voice_synthesis_failed"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapf(code ErrorCode, err error, format string, args ...any) error {
	return fault.Wrap(code, fmt.Sprintf(format, args...), err)
}

func translateSpeechError(err error, fallback ErrorCode) error {
	if err == nil {
		return nil
	}
	if _, ok := fault.CodeOf[ErrorCode](err); ok {
		return err
	}
	code, ok := fault.CodeOf[speech.ErrorCode](err)
	if !ok {
		return wrapf(fallback, err, "speech operation failed")
	}
	switch code {
	case speech.ErrorCodeBudgetExceeded:
		return wrapf(ErrorCodeBudgetExceeded, err, "speech budget exceeded")
	case speech.ErrorCodeAuthFailed:
		return wrapf(ErrorCodeAuthFailed, err, "speech provider authentication failed")
	case speech.ErrorCodeCapabilityUnavailable:
		return wrapf(ErrorCodeNotConfigured, err, "speech capability is not configured")
	case speech.ErrorCodeInvalidArgument, speech.ErrorCodeInvalidAudio, speech.ErrorCodeUnsupportedMedia, speech.ErrorCodeAudioTooLarge, speech.ErrorCodeDurationExceeded:
		return wrapf(ErrorCodeInvalidArgument, err, "invalid audio or speech request")
	case speech.ErrorCodeProviderUnavailable, speech.ErrorCodeRateLimited, speech.ErrorCodeTimeout:
		return wrapf(ErrorCodeProviderUnavailable, err, "speech provider unavailable")
	default:
		return wrapf(fallback, err, "speech operation failed")
	}
}
