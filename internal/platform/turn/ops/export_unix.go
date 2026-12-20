//go:build unix

package turnops

import (
	"os"
	"syscall"
)

func openExportTempFile(root *os.Root, tmpName string) (*os.File, error) {
	return root.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
}
