//go:build unix

package registry

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

const (
	lockFileName    = ".lock"
	lockRetryPeriod = 10 * time.Millisecond
)

func acquireStateLock(ctx context.Context, root *os.Root) (func(), error) {
	if ctx == nil {
		return nil, errorf(ErrorCodeStorageFailed, "context is required for registry state lock")
	}
	file, err := root.OpenFile(lockFileName, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, errorf(ErrorCodeStorageFailed, "cannot open registry lock file: %v", err)
	}
	for {
		if err := ctx.Err(); err != nil {
			_ = file.Close()
			return nil, err
		}
		err := tryFlock(file, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = tryFlock(file, syscall.LOCK_UN)
				_ = file.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EINTR) {
			_ = file.Close()
			return nil, errorf(ErrorCodeStorageFailed, "cannot acquire registry lock: %v", err)
		}
		timer := time.NewTimer(lockRetryPeriod)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = file.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func tryFlock(file *os.File, how int) error {
	conn, err := file.SyscallConn()
	if err != nil {
		return err
	}
	var lockErr error
	if err := conn.Control(func(fd uintptr) {
		lockErr = syscall.Flock(int(fd), how)
	}); err != nil {
		return err
	}
	return lockErr
}
