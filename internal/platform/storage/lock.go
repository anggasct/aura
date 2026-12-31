package storage

import (
	"os"
	"path/filepath"
	"strings"
)

const DatabaseLockFilename = "aura.db.lock"

type DBLock struct {
	file *os.File
	path string
}

func DatabaseLockPath(dataRoot string) string {
	return filepath.Join(strings.TrimSpace(dataRoot), DatabaseLockFilename)
}

func AcquireDBLock(dataRoot string) (*DBLock, error) {
	return acquireDBLock(dataRoot, true)
}

func AcquireFileLock(dir, filename string) (*DBLock, error) {
	return acquireFileLock(dir, filename, true)
}

func TryAcquireFileLock(dir, filename string) (*DBLock, error) {
	return acquireFileLock(dir, filename, false)
}

func TryAcquireDBLock(dataRoot string) (*DBLock, error) {
	return acquireDBLock(dataRoot, false)
}

func ProbeDBLock(dataRoot string) (bool, error) {
	if strings.TrimSpace(dataRoot) == "" {
		return false, nil
	}
	lockPath := DatabaseLockPath(dataRoot)
	if _, err := os.Stat(lockPath); os.IsNotExist(err) {
		return false, nil
	}
	lock, err := tryAcquireSharedDBLock(dataRoot)
	if err != nil {
		if isLockWouldBlock(err) {
			return true, nil
		}
		return false, err
	}
	if err := lock.Release(); err != nil {
		return false, err
	}
	return false, nil
}
