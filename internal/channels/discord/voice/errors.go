package voice

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument       ErrorCode = "discord_voice_invalid_argument"
	ErrorCodeCapabilityUnavailable ErrorCode = "discord_voice_capability_unavailable"
	ErrorCodeNotAllowed            ErrorCode = "discord_voice_not_allowed"
	ErrorCodeAlreadyJoined         ErrorCode = "discord_voice_already_joined"
	ErrorCodeNotJoined             ErrorCode = "discord_voice_not_joined"
	ErrorCodeGatewayFailed         ErrorCode = "discord_voice_gateway_failed"
	ErrorCodeDAVEFailed            ErrorCode = "discord_voice_dave_failed"
	ErrorCodeTransportFailed       ErrorCode = "discord_voice_transport_failed"
	ErrorCodePermissionLost        ErrorCode = "discord_voice_permission_lost"
	ErrorCodeSessionClosed         ErrorCode = "discord_voice_session_closed"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapf(code ErrorCode, err error, format string, args ...any) error {
	return fault.Wrap(code, fmt.Sprintf(format, args...), err)
}
