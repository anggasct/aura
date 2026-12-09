package devices

import "github.com/anggasct/aura/internal/platform/fault"

type ErrorCode string

const (
	ErrorCodeInvalidArgument ErrorCode = "invalid_argument"
	ErrorCodeNotFound        ErrorCode = "device_not_found"
	ErrorCodeUnavailable     ErrorCode = "devices_unavailable"
)

func errorf(code ErrorCode, msg string) error {
	return fault.New(code, msg)
}
