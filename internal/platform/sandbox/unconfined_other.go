//go:build !unix

package sandbox

import "context"

func runUnconfined(_ context.Context, _ *Spec, _ string, _ ...string) (Result, error) {
	return Result{}, Errorf(ErrorCodeSandboxUnavailable, "unconfined process execution requires Unix")
}

func startProcessUnconfined(_ context.Context, _ *Spec, _ ProcessOptions, _ string, _ ...string) (processImpl, error) {
	return nil, Errorf(ErrorCodeSandboxUnavailable, "unconfined process execution requires Unix")
}
