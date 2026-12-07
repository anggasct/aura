package dist

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/anggasct/aura/internal/platform/fault"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument  ErrorCode = "browser_invalid_argument"
	ErrorCodeManifestInvalid  ErrorCode = "browser_manifest_invalid"
	ErrorCodeChecksumMismatch ErrorCode = "browser_checksum_mismatch"
	ErrorCodeNotInstalled     ErrorCode = "browser_capability_unavailable"
	ErrorCodeNotFound         ErrorCode = "browser_not_found"
	ErrorCodeInstallFailed    ErrorCode = "browser_process_failed"
	ErrorCodeResourceExceeded ErrorCode = "browser_resource_exhausted"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func Wrapf(code ErrorCode, err error, format string, args ...any) error {
	return fault.Wrap(code, fmt.Sprintf(format, args...), pathFree(err))
}

func pathFree(err error) error {
	if err == nil {
		return nil
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) && pathErr.Err != nil {
		return pathErr.Err
	}
	var linkErr *os.LinkError
	if errors.As(err, &linkErr) && linkErr.Err != nil {
		return linkErr.Err
	}
	return err
}
