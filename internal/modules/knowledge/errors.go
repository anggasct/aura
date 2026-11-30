package knowledge

import (
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument   ErrorCode = "invalid_argument"
	ErrorCodeSourceTooLarge    ErrorCode = "kb_source_too_large"
	ErrorCodeSourceUnsupported ErrorCode = "kb_source_unsupported"
	ErrorCodeSourceNotRegular  ErrorCode = "kb_source_not_regular"
	ErrorCodeSourceNotUTF8     ErrorCode = "kb_source_not_utf8"
	ErrorCodeURLRefused        ErrorCode = "kb_url_refused"
	ErrorCodeFetchFailed       ErrorCode = "kb_fetch_failed"
	ErrorCodeSecretInvalid     ErrorCode = "kb_secret_invalid"
	ErrorCodeSecretUnavailable ErrorCode = "kb_secret_unavailable"
	ErrorCodeCapExceeded       ErrorCode = "kb_cap_exceeded"
	ErrorCodeCollectionInvalid ErrorCode = "kb_collection_invalid"
	ErrorCodeSourceNotFound    ErrorCode = "kb_source_not_found"
	ErrorCodeIndexDamaged      ErrorCode = "kb_index_damaged"
	ErrorCodeNothingRefreshed  ErrorCode = "kb_nothing_refreshed"
	ErrorCodeUnavailable       ErrorCode = "kb_unavailable"

	ErrorCodeEmbeddingUnavailable ErrorCode = "kb_embedding_unavailable"
	ErrorCodeEmbeddingFailed      ErrorCode = "kb_embedding_failed"
	ErrorCodeReembedRequired      ErrorCode = "kb_reembed_required"

	ErrorCodeFolderNotFound ErrorCode = "kb_folder_not_found"
	ErrorCodeFolderExists   ErrorCode = "kb_folder_exists"
	ErrorCodeFolderInvalid  ErrorCode = "kb_folder_invalid"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}
