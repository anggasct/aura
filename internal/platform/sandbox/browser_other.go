//go:build !linux

package sandbox

import "context"

func launchBrowser(_ context.Context, _ *BrowserSpec) (*BrowserProcess, error) {
	return nil, Errorf(ErrorCodeSandboxUnavailable, "browser sandbox is available only on Linux")
}
