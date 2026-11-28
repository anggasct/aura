package rerank

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeConfigInvalid     ErrorCode = "rerank_config_invalid"
	ErrorCodeRequestInvalid    ErrorCode = "rerank_request_invalid"
	ErrorCodeDestinationDenied ErrorCode = "rerank_destination_denied"
	ErrorCodeRedirectRefused   ErrorCode = "rerank_redirect_refused"
	ErrorCodeRequestFailed     ErrorCode = "rerank_request_failed"
	ErrorCodeStatusRejected    ErrorCode = "rerank_status_rejected"
	ErrorCodeResponseInvalid   ErrorCode = "rerank_response_invalid"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}
