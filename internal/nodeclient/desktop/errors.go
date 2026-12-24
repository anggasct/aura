package desktop

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument        ErrorCode = "invalid_argument"
	ErrorCodePanicAborted           ErrorCode = "desktop_panic_aborted"
	ErrorCodeAppNotAllowed          ErrorCode = "desktop_app_not_allowed"
	ErrorCodeDeviceLocked           ErrorCode = "desktop_device_locked"
	ErrorCodePermissionDenied       ErrorCode = "desktop_permission_denied"
	ErrorCodeInvalidEnvelope        ErrorCode = "desktop_invalid_envelope"
	ErrorCodeBackendFailed          ErrorCode = "desktop_backend_failed"
	ErrorCodeIPCUnauthorized        ErrorCode = "astral_ipc_unauthorized"
	ErrorCodeGuideModeReadOnly      ErrorCode = "astral_guide_mode_readonly"
	ErrorCodeOverlayExclusionFailed ErrorCode = "astral_overlay_exclusion_failed"
	ErrorCodePrivacyMaskFailed      ErrorCode = "astral_privacy_mask_failed"
	ErrorCodeNotPasswordField       ErrorCode = "astral_not_password_field"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func Wrapf(code ErrorCode, cause error, format string, args ...any) error {
	return fault.Wrap(code, fmt.Sprintf(format, args...), cause)
}
