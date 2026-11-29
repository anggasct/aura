//go:build linux

package coding

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"

	"github.com/anggasct/aura/internal/platform/workspace"
)

type linuxRepoRoot struct {
	fd int
}

func openRepoRoot(hostPath string) (repoRoot, error) {
	fd, err := workspace.OpenRoot(hostPath)
	if err != nil {
		if errors.Is(err, unix.ELOOP) {
			return nil, errorf(ErrorCodePolicyDenied, "repository root must not be a symbolic link")
		}
		if errors.Is(err, unix.ENOTDIR) {
			if info, statErr := os.Lstat(hostPath); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
				return nil, errorf(ErrorCodePolicyDenied, "repository root must not be a symbolic link")
			}
		}
		return nil, errorf(ErrorCodeUnavailable, "repository root is unavailable")
	}
	return &linuxRepoRoot{fd: fd}, nil
}

func (r *linuxRepoRoot) openFile(relPath string) (*os.File, error) {
	fd, err := workspace.OpenBeneath(r.fd, relPath, uint64(unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK), 0)
	if err != nil {
		switch {
		case workspace.Escapes(err):
			return nil, errorf(ErrorCodePolicyDenied, "path escapes repository or traverses a symbolic link")
		case errors.Is(err, unix.ENOENT):
			return nil, errorf(ErrorCodeNotFound, "file not found")
		case errors.Is(err, unix.ENOTDIR), errors.Is(err, unix.EISDIR):
			return nil, errorf(ErrorCodeInvalidArgument, "path is not a regular file")
		default:
			return nil, errorf(ErrorCodeUnavailable, "file could not be opened")
		}
	}
	file := os.NewFile(uintptr(fd), "repo-file")
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, errorf(ErrorCodeUnavailable, "file could not be inspected")
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, errorf(ErrorCodeInvalidArgument, "path is not a regular file")
	}
	return file, nil
}

func (r *linuxRepoRoot) openDir(relPath string) (*os.File, error) {
	target := relPath
	if target == "" {
		target = "."
	}
	fd, err := workspace.OpenBeneath(r.fd, target, uint64(unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC), 0)
	if err != nil {
		switch {
		case workspace.Escapes(err):
			return nil, errorf(ErrorCodePolicyDenied, "path escapes repository or traverses a symbolic link")
		case errors.Is(err, unix.ENOENT):
			return nil, errorf(ErrorCodeNotFound, "directory not found")
		case errors.Is(err, unix.ENOTDIR):
			return nil, errorf(ErrorCodeInvalidArgument, "path is not a directory")
		default:
			return nil, errorf(ErrorCodeUnavailable, "directory could not be opened")
		}
	}
	return os.NewFile(uintptr(fd), "repo-dir"), nil
}

func (r *linuxRepoRoot) close() error {
	return unix.Close(r.fd)
}
