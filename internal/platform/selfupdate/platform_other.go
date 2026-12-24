//go:build !unix

package selfupdate

import (
	"os"

	"github.com/anggasct/aura/internal/platform/fault"
)

func defaultDirOwnedBy(string, int) bool {
	return false
}

func defaultDirWritable(string) bool {
	return false
}

func verifyStateFileMode(os.FileInfo) error {
	return fault.New(ErrorCodeUnsupportedPlatform, "update state file permission verification is not supported on this platform")
}

func verifyFileOwnerUID(os.FileInfo) error {
	return fault.New(ErrorCodeUnsupportedPlatform, "update state file ownership verification is not supported on this platform")
}

func isTextFileBusy(error) bool {
	return false
}
