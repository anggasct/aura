//go:build !linux

package nodeclient

import (
	"context"
	"time"
)

func runPlatformExec(
	ctx context.Context,
	wsPath string,
	readOnly bool,
	timeout time.Duration,
	command string,
	args []string,
	registerKill func(func()),
) (processExecResult, error) {
	if readOnly {
		return processExecResult{exitCode: -1, posture: SandboxPostureHostOSCore}, newErr(ErrorCodePermissionDenied, "remote.exec on read-only workspace is denied under host_os_core containment")
	}
	out, hErr := runHostProcessExec(ctx, wsPath, timeout, command, args, registerKill)
	out.posture = SandboxPostureHostOSCore
	return out, hErr
}
