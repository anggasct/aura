//go:build !unix

package shellexec

import "os"

func fileDevIno(os.FileInfo) (dev, ino int64) {
	return -1, -1
}
