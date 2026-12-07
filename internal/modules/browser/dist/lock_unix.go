//go:build unix

package dist

import (
	"math"
	"os"

	"golang.org/x/sys/unix"
)

func acquireInstallLock(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, Wrapf(ErrorCodeInstallFailed, err, "prepare browser store directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, Wrapf(ErrorCodeInstallFailed, err, "open browser store root")
	}
	f, err := root.OpenFile(".install.lock", os.O_CREATE|os.O_RDWR, 0o600)
	_ = root.Close()
	if err != nil {
		return nil, Wrapf(ErrorCodeInstallFailed, err, "open browser install lock")
	}
	rawFD := f.Fd()
	if rawFD > math.MaxInt {
		_ = f.Close()
		return nil, Errorf(ErrorCodeInstallFailed, "invalid browser install lock descriptor")
	}
	if err := unix.Flock(int(rawFD), unix.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, Wrapf(ErrorCodeInstallFailed, err, "lock browser store")
	}
	return func() {
		_ = unix.Flock(int(rawFD), unix.LOCK_UN)
		_ = f.Close()
	}, nil
}
