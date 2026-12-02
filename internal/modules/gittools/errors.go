package gittools

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument       ErrorCode = "invalid_argument"
	ErrorCodeOutsideWorkspace      ErrorCode = "outside_workspace"
	ErrorCodeRepoNotFound          ErrorCode = "repo_not_found"
	ErrorCodeCapabilityUnavailable ErrorCode = "capability_unavailable"
	ErrorCodeEgressDenied          ErrorCode = "egress_denied"
	ErrorCodePreviewDrift          ErrorCode = "preview_drift"
	ErrorCodeGitFailed             ErrorCode = "git_failed"
	ErrorCodeGitTimedOut           ErrorCode = "git_timed_out"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func Wrap(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
