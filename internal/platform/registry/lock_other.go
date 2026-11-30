//go:build !unix

package registry

import (
	"context"
	"errors"
	"io/fs"
	"os"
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
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file, err := root.OpenFile(lockFileName, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if err == nil {
			_ = file.Close()
			return func() {
				_ = root.Remove(lockFileName)
			}, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, errorf(ErrorCodeStorageFailed, "cannot acquire registry lock: %v", err)
		}
		timer := time.NewTimer(lockRetryPeriod)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
