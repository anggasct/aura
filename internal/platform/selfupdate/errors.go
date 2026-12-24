package selfupdate

type ErrorCode string

const (
	ErrorCodeInvalidArgument     ErrorCode = "selfupdate_invalid_argument"
	ErrorCodeUnsupportedPlatform ErrorCode = "selfupdate_unsupported_platform"
	ErrorCodeReleaseNotFound     ErrorCode = "selfupdate_release_not_found"
	ErrorCodeNetworkFailed       ErrorCode = "selfupdate_network_failed"
	ErrorCodeChecksumMismatch    ErrorCode = "selfupdate_checksum_mismatch"
	ErrorCodeArchiveInvalid      ErrorCode = "selfupdate_archive_invalid"
	ErrorCodeBinaryInvalid       ErrorCode = "selfupdate_binary_invalid"
	ErrorCodeSwapFailed          ErrorCode = "selfupdate_swap_failed"
	ErrorCodeRollbackUnavailable ErrorCode = "selfupdate_rollback_unavailable"
	ErrorCodeHealthCheckFailed   ErrorCode = "selfupdate_health_check_failed"
	ErrorCodeSignatureInvalid    ErrorCode = "selfupdate_signature_invalid"
	ErrorCodeModeUnsupported     ErrorCode = "selfupdate_mode_unsupported"
	ErrorCodeInProgress          ErrorCode = "selfupdate_in_progress"
	ErrorCodeTargetChanged       ErrorCode = "selfupdate_target_changed"
	ErrorCodeBackupFailed        ErrorCode = "selfupdate_backup_failed"
	ErrorCodeDowngradeRejected   ErrorCode = "selfupdate_downgrade_rejected"
	ErrorCodeProfileMismatch     ErrorCode = "selfupdate_profile_mismatch"
)
