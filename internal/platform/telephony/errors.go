package telephony

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument         ErrorCode = "invalid_argument"
	ErrorCodeInvalidPhoneNumber      ErrorCode = "invalid_phone_number"
	ErrorCodeEmergencyNumberBlocked  ErrorCode = "telephony_emergency_number_blocked"
	ErrorCodeBlockedNumber           ErrorCode = "telephony_number_blocked"
	ErrorCodeWebhookInvalidSignature ErrorCode = "telephony_webhook_invalid_signature"
	ErrorCodeWebhookReplayRejected   ErrorCode = "telephony_webhook_replay_rejected"
	ErrorCodeStreamNonceMismatch     ErrorCode = "telephony_stream_nonce_mismatch"
	ErrorCodeProviderFailed          ErrorCode = "telephony_provider_failed"
	ErrorCodeAudioDecodeFailed       ErrorCode = "telephony_audio_decode_failed"
	ErrorCodeEgressBlocked           ErrorCode = "telephony_egress_blocked"
	ErrorCodeCredentialsMissing      ErrorCode = "telephony_credentials_missing"
)

func CodedError(code ErrorCode, detail string, cause error) error {
	if cause != nil {
		return fault.Wrap(code, detail, cause)
	}
	return fault.New(code, detail)
}

func CodedErrorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}
