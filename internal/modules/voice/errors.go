package voice

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument     ErrorCode = "voice_invalid_argument"
	ErrorCodeNotConfigured       ErrorCode = "voice_not_configured"
	ErrorCodeStorage             ErrorCode = "voice_storage_error"
	ErrorCodeTranscriptionFailed ErrorCode = "voice_transcription_failed"
	ErrorCodeSynthesisFailed     ErrorCode = "speech_synthesis_failed"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapf(code ErrorCode, err error, format string, args ...any) error {
	return fault.Wrap(code, fmt.Sprintf(format, args...), err)
}
