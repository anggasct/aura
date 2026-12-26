//go:build windows

package storage

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"github.com/anggasct/aura/internal/platform/fault"
)

func acquireDBLock(dataRoot string, blocking bool) (*DBLock, error) {
	return acquireFileLockMode(dataRoot, DatabaseLockFilename, true, blocking)
}

func acquireFileLock(dir, filename string, blocking bool) (*DBLock, error) {
	return acquireFileLockMode(dir, filename, true, blocking)
}

func tryAcquireSharedDBLock(dataRoot string) (*DBLock, error) {
	return acquireFileLockMode(dataRoot, DatabaseLockFilename, false, false)
}

func acquireFileLockMode(dir, filename string, exclusive, blocking bool) (*DBLock, error) {
	dir = strings.TrimSpace(dir)
	filename = strings.TrimSpace(filename)
	if dir == "" || filename == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "directory and filename are required for file lock")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, backupFail("create directory for file lock", err, dir)
	}
	lockPath := filepath.Join(dir, filename)
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, backupFail("open file lock", err, lockPath)
	}
	var flags uint32
	if exclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	if !blocking {
		flags |= windows.LOCKFILE_FAIL_IMMEDIATELY
	}
	var ol windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &ol); err != nil {
		_ = f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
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
	var ol windows.Overlapped
	if err := windows.UnlockFileEx(windows.Handle(l.file.Fd()), 0, 1, 0, &ol); err != nil {
		return backupFail("unlock exclusive database lock for downgrade", err, l.path)
	}
	if err := windows.LockFileEx(windows.Handle(l.file.Fd()), 0, 0, 1, 0, &ol); err != nil {
		return backupFail("acquire shared database lock", err, l.path)
	}
	return nil
}

func (l *DBLock) UpgradeExclusive() error {
	if l == nil || l.file == nil {
		return errNilArgument("database lock")
	}
	var ol windows.Overlapped
	if err := windows.UnlockFileEx(windows.Handle(l.file.Fd()), 0, 1, 0, &ol); err != nil {
		return backupFail("unlock shared database lock for upgrade", err, l.path)
	}
	if err := windows.LockFileEx(windows.Handle(l.file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &ol); err != nil {
		return backupFail("acquire exclusive database lock", err, l.path)
	}
	return nil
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
	var ol windows.Overlapped
	unlockErr := windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ol)
	closeErr := f.Close()
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}

func isLockWouldBlock(err error) bool {
	return fault.HasCode(err, ErrorCodeRestoreBusy)
}
