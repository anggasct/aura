//go:build !linux

package sandbox

import "context"

func launchDesktop(_ context.Context, _ *DesktopSpec) (*DesktopProcess, error) {
	return nil, Errorf(ErrorCodeSandboxUnavailable, "desktop sandbox is available only on Linux")
}
