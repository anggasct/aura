//go:build !unix

package workspace

import (
	"os"

	"github.com/anggasct/aura/internal/platform/fault"
)

func OpenHost(string) (*os.File, error) {
	return nil, fault.New(ErrorCodeUnsupported, "host files require a Unix platform")
}

func OpenHostDir(string) (*os.Root, error) {
	return nil, fault.New(ErrorCodeUnsupported, "host directories require a Unix platform")
}

func stationRootIdentity(os.FileInfo) string {
	return ""
}

func freeDiskBytes(string) (int64, error) {
	return 0, fault.New(ErrorCodeUnsupported, "disk space check requires a Unix platform")
}

func isNoSpaceSysError(error) bool {
	return false
}
