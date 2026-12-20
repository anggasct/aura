//go:build unix

package shellexec

import (
	"math"
	"os"
	"syscall"
)

func fileDevIno(info os.FileInfo) (dev, ino int64) {
	raw, ok := info.Sys().(*syscall.Stat_t)
	if !ok || raw == nil {
		return -1, -1
	}
	return statToInt64(raw.Dev), statToInt64(raw.Ino)
}

func statToInt64[T ~int32 | ~uint32 | ~int64 | ~uint64](v T) int64 {
	if v < 0 {
		return -1
	}
	u := uint64(v)
	if u > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(u)
}
