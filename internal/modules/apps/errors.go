package apps

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrInvalidArgument  ErrorCode = "apps_invalid_argument"
	ErrNotFound         ErrorCode = "apps_not_found"
	ErrUnavailable      ErrorCode = "apps_unavailable"
	ErrAppUnavailable   ErrorCode = "app_unavailable"
	ErrSRIMismatch      ErrorCode = "apps_sri_mismatch"
	ErrArchiveUnsafe    ErrorCode = "apps_archive_unsafe"
	ErrStorage          ErrorCode = "apps_storage_failed"
	ErrValidationFailed ErrorCode = "apps_validation_failed"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}
