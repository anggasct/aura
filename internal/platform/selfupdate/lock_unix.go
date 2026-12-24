//go:build unix

package selfupdate

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	updateLockFilename = "update.lock"
	lockPollInterval   = 20 * time.Millisecond
)

func acquireUpdateLock(ctx context.Context, root *os.Root, nonBlocking bool, waitTimeout time.Duration) (func(), error) {
	if root == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "selfupdate state root must not be nil")
	}
	file, err := root.OpenFile(updateLockFilename, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeSwapFailed, "failed to open update lock file", err)
	}
	var deadline time.Time
	if !nonBlocking && waitTimeout > 0 {
		deadline = time.Now().Add(waitTimeout)
	}
	for {
		if err := ctx.Err(); err != nil {
			_ = file.Close()
			return nil, fault.Wrap(ErrorCodeSwapFailed, "update lock acquisition cancelled", err)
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
			return nil, fault.Wrap(ErrorCodeSwapFailed, "failed to acquire update lock", err)
		}
		if nonBlocking {
			_ = file.Close()
			return nil, fault.New(ErrorCodeInProgress, "another server update is already in progress")
		}
		if !deadline.IsZero() && time.Now().After(deadline) {
			_ = file.Close()
			return nil, fault.New(ErrorCodeInProgress, "timed out waiting for update lock")
		}
		timer := time.NewTimer(lockPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = file.Close()
			return nil, fault.Wrap(ErrorCodeSwapFailed, "update lock acquisition cancelled", ctx.Err())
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
