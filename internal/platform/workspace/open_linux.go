//go:build linux

package workspace

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/anggasct/aura/internal/platform/fault"
)

const resolveBeneath = unix.RESOLVE_BENEATH | unix.RESOLVE_NO_MAGICLINKS | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV

func OpenRoot(path string) (int, error) {
	return unix.Open(path, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
}

func OpenBeneath(root int, path string, flags, mode uint64) (int, error) {
	return unix.Openat2(root, path, &unix.OpenHow{Flags: flags, Mode: mode, Resolve: resolveBeneath})
}

func Escapes(err error) bool {
	return errors.Is(err, unix.ELOOP) || errors.Is(err, unix.EXDEV) || errors.Is(err, unix.EPERM) || errors.Is(err, unix.EEXIST)
}

func OpenRead(workspace, relative string) (*os.File, error) {
	if err := ValidateRelative(relative); err != nil {
		return nil, err
	}
	root, err := OpenRoot(workspace)
	if err != nil {
		return nil, fmt.Errorf("open the workspace: %w", err)
	}
	defer func() { _ = unix.Close(root) }()
	fd, err := OpenBeneath(root, relative, uint64(unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK), 0)
	if err != nil {
		if Escapes(err) {
			return nil, fault.Wrap(ErrorCodeOutside, "path is outside the workspace", err)
		}
		return nil, fmt.Errorf("open a workspace file: %w", err)
	}
	return os.NewFile(uintptr(fd), "workspace-file"), nil
}

func OpenDir(workspace, relative string) (*os.Root, error) {
	if err := ValidateRelative(relative); err != nil {
		return nil, err
	}
	rootFD, err := OpenRoot(workspace)
	if err != nil {
		return nil, fmt.Errorf("open the workspace: %w", err)
	}
	defer func() { _ = unix.Close(rootFD) }()
	dirFD, err := OpenBeneath(rootFD, relative, uint64(unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC), 0)
	if err != nil {
		if Escapes(err) {
			return nil, fault.Wrap(ErrorCodeOutside, "path is outside the workspace", err)
		}
		return nil, fmt.Errorf("open a workspace directory: %w", err)
	}
	defer func() { _ = unix.Close(dirFD) }()
	var expected unix.Stat_t
	if err := unix.Fstat(dirFD, &expected); err != nil {
		return nil, fmt.Errorf("stat a workspace directory: %w", err)
	}
	wsRoot, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, fmt.Errorf("open the workspace: %w", err)
	}
	defer func() { _ = wsRoot.Close() }()
	child, err := wsRoot.OpenRoot(relative)
	if err != nil {
		return nil, fmt.Errorf("open a workspace directory: %w", err)
	}
	info, err := child.Stat(".")
	if err != nil {
		_ = child.Close()
		return nil, fmt.Errorf("stat a workspace directory: %w", err)
	}
	actual, ok := info.Sys().(*syscall.Stat_t)
	if !ok || actual.Dev != expected.Dev || actual.Ino != expected.Ino {
		_ = child.Close()
		return nil, fault.New(ErrorCodeOutside, "workspace directory changed while opening")
	}
	return child, nil
}
