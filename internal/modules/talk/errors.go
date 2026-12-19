package talk

import (
	"errors"
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument   ErrorCode = "invalid_argument"
	ErrorCodeValidation        ErrorCode = "talk_validation"
	ErrorCodeNotFound          ErrorCode = "talk_session_not_found"
	ErrorCodeSpeechUnavailable ErrorCode = "talk_speech_unavailable"
	ErrorCodeUnavailable       ErrorCode = "talk_unavailable"
	ErrorCodeForbidden         ErrorCode = "talk_forbidden"
	ErrorCodeStorageFailed     ErrorCode = "storage_failed"
	ErrorCodeVisionNotEnabled  ErrorCode = "vision_not_enabled"
	ErrorCodeVideoInvalid      ErrorCode = "invalid_video_frame"
	ErrorCodeVisionRateLimited ErrorCode = "vision_rate_limited"
	ErrorCodeBudgetExceeded    ErrorCode = "budget_exceeded"
	ErrorCodeDurationExceeded  ErrorCode = "session_duration_exceeded"
)

var (
	ErrTalkSessionNotFound = errors.New("talk session not found")
	ErrTalkValidation      = errors.New("invalid talk request")
	ErrSpeechUnavailable   = errors.New("speech provider is unavailable")
)

func errorf(code ErrorCode, detail string) error {
	return fault.New(code, detail)
}

func wrapError(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}

func validationErr(format string, args ...any) error {
	return fault.Wrap(ErrorCodeValidation, fmt.Sprintf(format, args...), ErrTalkValidation)
}

func notFoundErr(detail string) error {
	return fault.Wrap(ErrorCodeNotFound, detail, ErrTalkSessionNotFound)
}

func speechUnavailableErr(detail string) error {
	return fault.Wrap(ErrorCodeSpeechUnavailable, detail, ErrSpeechUnavailable)
}
