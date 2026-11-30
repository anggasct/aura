package googleapi

const (
	CodeInvalidArguments        = "invalid_arguments"
	CodeUnknownTool             = "unknown_tool"
	CodeEgressDenied            = "egress_denied"
	CodeUnauthorized            = "unauthorized"
	CodeForbidden               = "forbidden"
	CodeNotFound                = "not_found"
	CodeConflict                = "conflict"
	CodeETagMismatch            = "etag_mismatch"
	CodeRateLimited             = "rate_limited"
	CodePayloadTooLarge         = "payload_too_large"
	CodeRangeTooLarge           = "range_too_large"
	CodeFileTooLarge            = "file_too_large"
	CodeResponseTooLarge        = "response_too_large"
	CodeUnsupportedMediaType    = "unsupported_media_type"
	CodeSensitiveFileBlocked    = "sensitive_file_blocked"
	CodeUpstreamError           = "upstream_error"
	CodeInvalidUpstreamResponse = "invalid_upstream_response"
	CodeRequestFailed           = "request_failed"
)

type Error struct {
	code string
}

func Fail(code string) error {
	return &Error{code: code}
}

func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	return e.code
}

func (e *Error) ErrorCode() string {
	if e == nil {
		return ""
	}
	return e.code
}
