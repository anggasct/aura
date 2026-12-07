//go:build !unix

package dist

import "os"

func acquireInstallLock(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, Wrapf(ErrorCodeInstallFailed, err, "prepare browser store directory")
	}
	return func() {}, nil
}
