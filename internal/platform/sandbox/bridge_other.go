//go:build !linux

package sandbox

import "context"

func startBridge(_ context.Context, _ *Spec, _ BridgeOptions, _ string, _ ...string) (*Bridge, error) {
	return nil, Errorf(ErrorCodeSandboxUnavailable, "sandbox requires Linux")
}
