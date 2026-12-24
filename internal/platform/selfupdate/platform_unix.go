//go:build unix

package selfupdate

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/anggasct/aura/internal/platform/fault"
)

func defaultDirOwnedBy(dir string, uid int) bool {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	return int64(stat.Uid) == int64(uid)
}

func defaultDirWritable(dir string) bool {
	return unix.Access(dir, unix.W_OK) == nil
}

func verifyStateFileMode(info os.FileInfo) error {
	if info.Mode().Perm() != 0o600 {
		return fault.New(ErrorCodeInvalidArgument, "update state file permissions must be 0600")
	}
	return nil
}

func verifyFileOwnerUID(info os.FileInfo) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fault.New(ErrorCodeInvalidArgument, "failed to verify update state file owner")
	}
	if int64(stat.Uid) != int64(os.Geteuid()) {
		return fault.New(ErrorCodeInvalidArgument, "update state file owner does not match process UID")
	}
	return nil
}

func isTextFileBusy(err error) bool {
	return errors.Is(err, syscall.ETXTBSY)
}
