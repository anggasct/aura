package relayproto

import "github.com/anggasct/aura/internal/platform/fault"

type ErrorCode string

const (
	ErrorCodeInvalidArgument   ErrorCode = "invalid_argument"
	ErrorCodeHandshakeFailed   ErrorCode = "handshake_failed"
	ErrorCodeDecryptFailed     ErrorCode = "decrypt_failed"
	ErrorCodeCounterExhausted  ErrorCode = "counter_exhausted"
	ErrorCodeProtocolViolation ErrorCode = "protocol_violation"
	ErrorCodeFrameTooLarge     ErrorCode = "frame_too_large"
	ErrorCodeInvalidSignature  ErrorCode = "invalid_signature"
	ErrorCodeInvalidPoW        ErrorCode = "invalid_pow"
	ErrorCodeStreamClosed      ErrorCode = "stream_closed"
	ErrorCodeStreamLimit       ErrorCode = "stream_limit"
	ErrorCodeFlowControl       ErrorCode = "flow_control"
	ErrorCodePayloadTooLarge   ErrorCode = "payload_too_large"
	ErrorCodeTokenGone         ErrorCode = "token_gone"
	ErrorCodeClockSkew         ErrorCode = "clock_skew"
	ErrorCodeRateLimited       ErrorCode = "rate_limited"
	ErrorCodeUnavailable       ErrorCode = "unavailable"
)

func errNew(code ErrorCode, msg string) error {
	return fault.New(code, msg)
}

func errWrap(code ErrorCode, msg string, err error) error {
	return fault.Wrap(code, msg, err)
}
