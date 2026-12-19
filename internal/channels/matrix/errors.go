package matrix

type ErrorCode string

const (
	ErrorCodeInvalidArgument       ErrorCode = "matrix_invalid_argument"
	ErrorCodeCapabilityUnavailable ErrorCode = "matrix_capability_unavailable"
	ErrorCodeConfigInvalid         ErrorCode = "matrix_config_invalid"
	ErrorCodeMigrationInvalid      ErrorCode = "matrix_migration_invalid"
	ErrorCodeAuthFailed            ErrorCode = "matrix_auth_failed"
	ErrorCodeProtocolUnsupported   ErrorCode = "matrix_protocol_unsupported"
	ErrorCodeCryptoUnsupported     ErrorCode = "matrix_crypto_unsupported"
	ErrorCodeCryptoIntegrity       ErrorCode = "matrix_crypto_integrity"
	ErrorCodeUndecryptable         ErrorCode = "matrix_undecryptable"
	ErrorCodeReplayDetected        ErrorCode = "matrix_replay_detected"
	ErrorCodeUnverifiedDevice      ErrorCode = "matrix_unverified_device"
	ErrorCodeDeviceKeyChanged      ErrorCode = "matrix_device_key_changed"
	ErrorCodeRoomNotAllowed        ErrorCode = "matrix_room_not_allowed"
	ErrorCodeUserNotAllowed        ErrorCode = "matrix_user_not_allowed"
	ErrorCodeUnencryptedRejected   ErrorCode = "matrix_unencrypted_rejected"
	ErrorCodeOriginDenied          ErrorCode = "matrix_origin_denied"
	ErrorCodeRateLimited           ErrorCode = "matrix_rate_limited"
	ErrorCodeTransportFailed       ErrorCode = "matrix_transport_failed"
	ErrorCodeMediaIntegrity        ErrorCode = "matrix_media_integrity"
	ErrorCodeMediaSizeExceeded     ErrorCode = "matrix_media_size_exceeded"
	ErrorCodeMediaUnsupported      ErrorCode = "matrix_media_unsupported"
	ErrorCodeMediaQuotaExceeded    ErrorCode = "matrix_media_quota_exceeded"
	ErrorCodeStoreLocked           ErrorCode = "matrix_store_locked"
	ErrorCodeStorageFailed         ErrorCode = "matrix_storage_failed"
	ErrorCodeBackupInvalid         ErrorCode = "matrix_backup_invalid"
	ErrorCodeQueueFull             ErrorCode = "matrix_queue_full"
	ErrorCodeDeliveryAmbiguous     ErrorCode = "matrix_delivery_ambiguous"
)
