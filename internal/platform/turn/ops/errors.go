package turnops

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeReplayModeUnsupported  ErrorCode = "replay_mode_unsupported"
	ErrorCodeTranscriptTooLarge     ErrorCode = "transcript_too_large"
	ErrorCodeTranscriptExportExists ErrorCode = "transcript_export_exists"
	ErrorCodeInvalidArgument        ErrorCode = "invalid_argument"
	ErrorCodeRewindConflict         ErrorCode = "command_conflict"
	ErrorCodeRewindUnavailable      ErrorCode = "rewind_unavailable"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}
