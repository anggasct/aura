//go:build !linux

package nodeclient

import (
	"context"
	"time"

	"github.com/anggasct/aura/internal/platform/sandbox"
)

func runPlatformExec(
	ctx context.Context,
	wsPath string,
	readOnly bool,
	containment string,
	timeout time.Duration,
	command string,
	args []string,
	registerKill func(func()),
	_ func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error),
) (processExecResult, error) {
	if containment == ContainmentLocked {
		return processExecResult{exitCode: -1, posture: SandboxPostureHostOSCore}, newErr(ErrorCodeContainmentUnavailable, "locked containment is unavailable on this operating system")
	}
	if readOnly {
		return processExecResult{exitCode: -1, posture: SandboxPostureHostOSCore}, newErr(ErrorCodePermissionDenied, "remote.exec on read-only workspace is denied under host_os_core containment")
	}
	out, hErr := runHostProcessExec(ctx, wsPath, timeout, command, args, registerKill)
	out.posture = SandboxPostureHostOSCore
	return out, hErr
}
