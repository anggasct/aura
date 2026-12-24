package relayserver

import "github.com/anggasct/aura/internal/platform/fault"

type ErrorCode string

const (
	ErrorCodeInvalidArgument ErrorCode = "invalid_argument"
	ErrorCodeListenFailed    ErrorCode = "listen_failed"
	ErrorCodeShutdownFailed  ErrorCode = "shutdown_failed"
)

func errNew(code ErrorCode, msg string) error {
	return fault.New(code, msg)
}

func errWrap(code ErrorCode, msg string, err error) error {
	return fault.Wrap(code, msg, err)
}
