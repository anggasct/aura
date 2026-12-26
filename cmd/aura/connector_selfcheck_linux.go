//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/anggasct/aura/internal/platform/sandbox"
	"golang.org/x/sys/unix"
)

func verifyConnectorSandbox() error {
	if err := validateConnectorEnv(os.Environ()); err != nil {
		return err
	}
	noNewPrivs, err := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	if err != nil {
		if !errors.Is(err, unix.EPERM) && !errors.Is(err, syscall.EPERM) {
			return errors.New("no_new_privs check failed")
		}
	} else if noNewPrivs != 1 {
		return errors.New("no_new_privs is not active")
	}
	seccompMode, err := unix.PrctlRetInt(unix.PR_GET_SECCOMP, 0, 0, 0, 0)
	if err != nil {
		if !errors.Is(err, unix.EPERM) && !errors.Is(err, syscall.EPERM) {
			return errors.New("seccomp check failed")
		}
	} else if seccompMode != 2 {
		return errors.New("seccomp filter is not active")
	}
	f, openErr := os.Open("/proc/self/status")
	if openErr == nil {
		_ = f.Close()
		return errors.New("proc filesystem is readable inside connector")
	}
	if !errors.Is(openErr, os.ErrPermission) && !errors.Is(openErr, syscall.EACCES) && !errors.Is(openErr, os.ErrNotExist) && !errors.Is(openErr, syscall.ENOENT) {
		return errors.New("proc confinement check returned unexpected error")
	}
	return nil
}

func validateConnectorEnv(env []string) error {
	if len(env) == 0 {
		return nil
	}
	if len(env) != 1 {
		return errors.New("connector must run with an empty environment or sandbox scratch TMPDIR only")
	}
	tmpDir, ok := strings.CutPrefix(env[0], "TMPDIR=")
	if !ok {
		return errors.New("connector environment may only contain sandbox scratch TMPDIR")
	}
	if tmpDir == "" || !filepath.IsAbs(tmpDir) || filepath.Clean(tmpDir) != tmpDir {
		return errors.New("connector TMPDIR must be a clean absolute path")
	}
	base := filepath.Base(tmpDir)
	if !strings.HasPrefix(base, sandbox.ConnectorScratchPrefix) || len(base) <= len(sandbox.ConnectorScratchPrefix) {
		return errors.New("connector TMPDIR must point to a sandbox scratch directory")
	}
	fd, err := unix.Open(tmpDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return errors.New("connector TMPDIR must be an accessible private scratch directory")
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return errors.New("connector TMPDIR stat failed")
	}
	euid := os.Geteuid()
	if (st.Mode&0o777) != 0o700 || euid < 0 || int64(st.Uid) != int64(euid) {
		return errors.New("connector TMPDIR must be an owned private scratch directory")
	}
	return nil
}
