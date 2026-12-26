//go:build linux || darwin

package storage

import (
	"errors"
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/anggasct/aura/internal/platform/fault"
)

func acquireDBLock(dataRoot string, blocking bool) (*DBLock, error) {
	return acquireDBLockMode(dataRoot, unix.LOCK_EX, blocking)
}

func tryAcquireSharedDBLock(dataRoot string) (*DBLock, error) {
	return acquireDBLockMode(dataRoot, unix.LOCK_SH, false)
}

func acquireDBLockMode(dataRoot string, mode int, blocking bool) (*DBLock, error) {
	if strings.TrimSpace(dataRoot) == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "data root is required for database lock")
	}
	if err := os.MkdirAll(dataRoot, 0o700); err != nil {
		return nil, backupFail("create data root for database lock", err, dataRoot)
	}
	lockPath := DatabaseLockPath(dataRoot)
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, backupFail("open database lock", err, lockPath)
	}
	how := mode
	if !blocking {
		how |= unix.LOCK_NB
	}
	for {
		err = unix.Flock(int(f.Fd()), how)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		break
	}
	if err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, fault.Wrap(ErrorCodeRestoreBusy, "database lock is held by another operation", err)
		}
		return nil, backupFail("acquire database lock", err, lockPath)
	}
	return &DBLock{file: f, path: lockPath}, nil
}

func (l *DBLock) DowngradeShared() error {
	if l == nil || l.file == nil {
		return errNilArgument("database lock")
	}
	for {
		err := unix.Flock(int(l.file.Fd()), unix.LOCK_SH)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return backupFail("downgrade database lock to shared", err, l.path)
		}
		return nil
	}
}

func (l *DBLock) UpgradeExclusive() error {
	if l == nil || l.file == nil {
		return errNilArgument("database lock")
	}
	for {
		err := unix.Flock(int(l.file.Fd()), unix.LOCK_EX)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return backupFail("upgrade database lock to exclusive", err, l.path)
		}
		return nil
	}
}

func (l *DBLock) Release() error {
	if l == nil {
		return errNilArgument("database lock")
	}
	if l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	unlockErr := unix.Flock(int(f.Fd()), unix.LOCK_UN)
	closeErr := f.Close()
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}

func isLockWouldBlock(err error) bool {
	return fault.HasCode(err, ErrorCodeRestoreBusy) || errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)
}
