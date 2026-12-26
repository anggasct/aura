//go:build linux

package main

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func verifyConnectorSandbox() error {
	if len(os.Environ()) != 0 {
		return errors.New("connector must run with an empty environment")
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
