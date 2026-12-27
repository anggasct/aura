//go:build unix

package workspace

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/anggasct/aura/internal/platform/fault"
)

func OpenHost(path string) (*os.File, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve a host path: %w", err)
	}
	fd, err := unix.Open(absolute, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, unix.ELOOP) {
			return nil, fault.Wrap(ErrorCodeSymlink, "path is a symbolic link", err)
		}
		return nil, fmt.Errorf("open a host file: %w", err)
	}
	return os.NewFile(uintptr(fd), filepath.Base(absolute)), nil
}

func OpenHostDir(path string) (*os.Root, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve a host path: %w", err)
	}
	fd, err := unix.Open(absolute, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, unix.ELOOP) {
			return nil, fault.Wrap(ErrorCodeSymlink, "path is a symbolic link", err)
		}
		if errors.Is(err, unix.ENOTDIR) {
			if info, statErr := os.Lstat(absolute); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
				return nil, fault.Wrap(ErrorCodeSymlink, "path is a symbolic link", err)
			}
		}
		return nil, fmt.Errorf("open a host directory: %w", err)
	}
	defer func() { _ = unix.Close(fd) }()
	var expected unix.Stat_t
	if err := unix.Fstat(fd, &expected); err != nil {
		return nil, fmt.Errorf("stat a host directory: %w", err)
	}
	root, err := os.OpenRoot(absolute)
	if err != nil {
		return nil, fmt.Errorf("open a host directory: %w", err)
	}
	info, err := root.Stat(".")
	if err != nil {
		_ = root.Close()
		return nil, fmt.Errorf("stat a host directory: %w", err)
	}
	actual, ok := info.Sys().(*syscall.Stat_t)
	if !ok || actual.Dev != expected.Dev || actual.Ino != expected.Ino {
		_ = root.Close()
		return nil, fault.New(ErrorCodeSymlink, "host directory changed while opening")
	}
	return root, nil
}

func stationRootIdentity(info os.FileInfo) string {
	if info == nil {
		return ""
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return ""
	}
	return fmt.Sprintf("%d:%d", st.Dev, st.Ino)
}

func freeDiskBytes(path string) (int64, error) {
	var stats unix.Statfs_t
	if err := unix.Statfs(path, &stats); err != nil {
		return 0, err
	}
	if stats.Bavail <= 0 || stats.Bsize <= 0 {
		return 0, nil
	}
	free := float64(stats.Bavail) * float64(stats.Bsize)
	if free >= math.MaxInt64 {
		return math.MaxInt64, nil
	}
	return int64(free), nil
}

func isNoSpaceSysError(err error) bool {
	return errors.Is(err, syscall.ENOSPC)
}
