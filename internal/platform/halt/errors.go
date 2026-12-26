package halt

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeAuraStopped     ErrorCode = "aura_stopped"
	ErrorCodeInvalidArgument ErrorCode = "invalid_argument"
	ErrorCodeStorageFailed   ErrorCode = "halt_storage_failed"
	ErrorCodeUnavailable     ErrorCode = "halt_unavailable"

	OwnerStoppedReply = "Aura is stopped. Resume it in Settings, Safety"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}
