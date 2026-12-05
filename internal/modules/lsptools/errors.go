package lsptools

import "github.com/anggasct/aura/internal/platform/fault"

type ErrorCode string

const (
	ErrorCodeInvalidArgument       ErrorCode = "invalid_argument"
	ErrorCodePolicyDenied          ErrorCode = "policy_denied"
	ErrorCodeCapabilityUnavailable ErrorCode = "capability_unavailable"
	ErrorCodeServerUnavailable     ErrorCode = "lsp_server_unavailable"
	ErrorCodeProtocolInvalid       ErrorCode = "lsp_protocol_invalid"
	ErrorCodeRequestTimeout        ErrorCode = "lsp_request_timeout"
	ErrorCodeResultTooLarge        ErrorCode = "lsp_result_too_large"
	ErrorCodeResultInvalid         ErrorCode = "lsp_result_invalid"
)

func (c ErrorCode) ErrorCode() string {
	return string(c)
}

func errLSP(code ErrorCode, detail string) error {
	return fault.New(code, detail)
}

func wrapLSP(code ErrorCode, detail string, err error) error {
	return fault.Wrap(code, detail, err)
}
