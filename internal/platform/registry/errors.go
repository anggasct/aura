package registry

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeRegistryDisabled    ErrorCode = "registry_disabled"
	ErrorCodeInvalidConfig       ErrorCode = "registry_invalid_config"
	ErrorCodeRefInvalid          ErrorCode = "registry_ref_invalid"
	ErrorCodeSignatureInvalid    ErrorCode = "registry_signature_invalid"
	ErrorCodeKeyUnknown          ErrorCode = "registry_key_unknown"
	ErrorCodeIndexInvalid        ErrorCode = "registry_index_invalid"
	ErrorCodeIndexExpired        ErrorCode = "registry_index_expired"
	ErrorCodeIndexRollback       ErrorCode = "registry_index_rollback"
	ErrorCodeIndexTooLarge       ErrorCode = "registry_index_too_large"
	ErrorCodeArtifactNotFound    ErrorCode = "registry_artifact_not_found"
	ErrorCodeArtifactYanked      ErrorCode = "registry_artifact_yanked"
	ErrorCodePlatformUnsupported ErrorCode = "registry_platform_unsupported"
	ErrorCodeArchiveTooLarge     ErrorCode = "registry_archive_too_large"
	ErrorCodeDigestMismatch      ErrorCode = "registry_digest_mismatch"
	ErrorCodeExtractInvalid      ErrorCode = "registry_extract_invalid"
	ErrorCodeFetchFailed         ErrorCode = "registry_fetch_failed"
	ErrorCodeStorageFailed       ErrorCode = "registry_storage_failed"
)

func errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}
