//go:build !linux

package sandbox

import "context"

func startProcess(_ context.Context, _ *Spec, _ ProcessOptions, _ string, _ ...string) (processImpl, error) {
	return nil, Errorf(ErrorCodeSandboxUnavailable, "sandbox requires Linux")
}
