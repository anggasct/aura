//go:build unix

package skills

import (
	"os"
	"syscall"
)

func isHardLinked(handle *os.File) bool {
	info, err := handle.Stat()
	if err != nil {
		return true
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink > 1
}
