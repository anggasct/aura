package privacy

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument        ErrorCode = "invalid_argument"
	ErrorCodeSecretBlocked          ErrorCode = "privacy_secret_blocked"
	ErrorCodeMediaBlocked           ErrorCode = "privacy_media_blocked"
	ErrorCodeNERUnavailable         ErrorCode = "privacy_ner_unavailable"
	ErrorCodeSinkRehydrationBlocked ErrorCode = "privacy_sink_rehydration_blocked"
	ErrorCodeSinkApprovalRequired   ErrorCode = "privacy_sink_approval_required"
	ErrorCodeLocalOnlyCloudBlocked  ErrorCode = "local_model_unavailable"
	ErrorCodeTriageInvalidSignature ErrorCode = "privacy_triage_invalid_signature"
	ErrorCodeTriageInvalidPayload   ErrorCode = "privacy_triage_invalid_payload"
)

func newError(code ErrorCode, detail string) error {
	return fault.New(code, detail)
}

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func wrapError(code ErrorCode, detail string, cause error) error {
	return fault.Wrap(code, detail, cause)
}
