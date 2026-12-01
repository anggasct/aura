package config

type ErrorCode string

const (
	ErrorCodeVersionUnsupported  ErrorCode = "config_version_unsupported"
	ErrorCodeOwnerSecret         ErrorCode = "owner_secret_invalid"
	ErrorCodeConfigExists        ErrorCode = "config_exists"
	ErrorCodeInvalidInitInput    ErrorCode = "config_init_invalid_input"
	ErrorCodeInvalidInspectInput ErrorCode = "config_inspect_invalid_input"
)
