//go:build unix

package plugin

import (
	"context"
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	lockFileName    = ".lock"
	lockRetryPeriod = 10 * time.Millisecond
)

func (s *Service) acquireLock(ctx context.Context) (func(), error) {
	if ctx == nil {
		return nil, Errorf(ErrInvalidArgument, "a context is required")
	}
	plugins, err := s.openPlugins()
	if err != nil {
		return nil, err
	}
	file, err := plugins.OpenFile(lockFileName, os.O_CREATE|os.O_RDWR, 0o600)
	_ = plugins.Close()
	if err != nil {
		return nil, fault.New(ErrStorage, "the plugin lock file cannot be opened")
	}
	for {
		if err := ctx.Err(); err != nil {
			_ = file.Close()
			return nil, err
		}
		err := tryFlock(file, unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return func() {
				_ = tryFlock(file, unix.LOCK_UN)
				_ = file.Close()
			}, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EAGAIN) && !errors.Is(err, unix.EINTR) {
			_ = file.Close()
			return nil, fault.New(ErrStorage, "the plugin lock cannot be acquired")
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
		lockErr = unix.Flock(int(fd), how)
	}); err != nil {
		return err
	}
	return lockErr
}
