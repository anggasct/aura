package shellexec

type ErrorCode string

const (
	ErrorCodeInvalidArgument     ErrorCode = "invalid_argument"
	ErrorCodeAllowInvalidPattern ErrorCode = "exec_allow_invalid_pattern"
	ErrorCodeAllowNotFound       ErrorCode = "exec_allow_not_found"
	ErrorCodeAllowLimitExceeded  ErrorCode = "exec_allow_limit_exceeded"
	ErrorCodeAllowStorageFailed  ErrorCode = "exec_allow_storage_failed"
	ErrorCodeExecOOMKilled       ErrorCode = "exec_oom_killed"
	ErrorCodeExecDiskLimited     ErrorCode = "exec_disk_limited"
	ErrorCodeExecFileLimited     ErrorCode = "exec_file_limited"
	ErrorCodeExecPidsLimited     ErrorCode = "exec_pids_limited"
	ErrorCodeExecTimedOut        ErrorCode = "exec_timed_out"
	ErrorCodeExecSeccompDenied   ErrorCode = "exec_seccomp_sigsys"
	ErrorCodeExecCPULimited      ErrorCode = "exec_cpu_limited"
	ErrorCodeExecTerminated      ErrorCode = "exec_terminated"
	ErrorCodeExecSignalKilled    ErrorCode = "exec_signal_killed"
	ErrorCodeExecCommandNotFound ErrorCode = "exec_command_not_found"
	ErrorCodeExecNotExecutable   ErrorCode = "exec_not_executable"
	ErrorCodeExecAbnormalExit    ErrorCode = "exec_abnormal_exit"
	ErrorCodeExecNonZeroExit     ErrorCode = "exec_nonzero_exit"
	ErrorCodeRemoteCommandDenied ErrorCode = "exec_remote_command_denied"
	ErrorCodeCwdOutsideWorkspace ErrorCode = "exec_cwd_outside_workspace"
	ErrorCodeCwdNotFound         ErrorCode = "exec_cwd_not_found"
	ErrorCodeCwdUnavailable      ErrorCode = "exec_cwd_unavailable"
)
