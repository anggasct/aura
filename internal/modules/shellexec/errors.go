package shellexec

type ErrorCode string

const (
	ErrorCodeInvalidArgument     ErrorCode = "invalid_argument"
	ErrorCodeAllowInvalidPattern ErrorCode = "exec_allow_invalid_pattern"
	ErrorCodeAllowNotFound       ErrorCode = "exec_allow_not_found"
	ErrorCodeAllowLimitExceeded  ErrorCode = "exec_allow_limit_exceeded"
	ErrorCodeAllowStorageFailed  ErrorCode = "exec_allow_storage_failed"
)
