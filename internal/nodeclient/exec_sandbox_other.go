//go:build !linux

package nodeclient

import (
	"context"
	"time"
)

func runPlatformExec(
	ctx context.Context,
	wsPath string,
	_ bool,
	timeout time.Duration,
	command string,
	args []string,
	registerKill func(func()),
) (processExecResult, error) {
	out, hErr := runHostProcessExec(ctx, wsPath, timeout, command, args, registerKill)
	out.posture = SandboxPostureHostOSCore
	return out, hErr
}
