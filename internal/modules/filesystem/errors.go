package filesystem

type ErrorCode string

const (
	ErrorCodeInvalidArgument      ErrorCode = "invalid_argument"
	ErrorCodePathOutsideWorkspace ErrorCode = "path_outside_workspace"
	ErrorCodeSymlinkRefused       ErrorCode = "symlink_refused"
	ErrorCodeFileExists           ErrorCode = "file_exists"
	ErrorCodeFileNotFound         ErrorCode = "file_not_found"
	ErrorCodeIsDirectory          ErrorCode = "is_directory"
	ErrorCodeNotRegularFile       ErrorCode = "not_regular_file"
	ErrorCodeHardLinkRefused      ErrorCode = "hard_link_refused"
	ErrorCodeFileTooLarge         ErrorCode = "file_too_large"
	ErrorCodePermissionDenied     ErrorCode = "permission_denied"
	ErrorCodeBinaryFile           ErrorCode = "binary_file"
	ErrorCodeTargetNotFound       ErrorCode = "target_not_found"
	ErrorCodeTargetAmbiguous      ErrorCode = "target_ambiguous"
	ErrorCodeWorkspaceUnavailable ErrorCode = "workspace_unavailable"
)
