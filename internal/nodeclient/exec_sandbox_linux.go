//go:build linux

package nodeclient

import (
	"context"
	"os"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sandbox"
)

func linuxRuntimeReadOnlyPaths() []string {
	candidates := []string{"/usr", "/bin", "/lib", "/lib64", "/etc/alternatives", "/etc/ld.so.cache"}
	out := make([]string, 0, len(candidates))
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func runPlatformExec(
	ctx context.Context,
	wsPath string,
	readOnly bool,
	containment string,
	timeout time.Duration,
	command string,
	args []string,
	registerKill func(func()),
	runSandbox func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error),
) (processExecResult, error) {
	if runSandbox == nil {
		runSandbox = sandbox.Run
	}
	profile := sandbox.ProfileBase
	var rwPaths []string
	if readOnly {
		profile = sandbox.ProfileReadOnly
	} else {
		rwPaths = []string{wsPath}
	}
	spec := &sandbox.Spec{
		Profile:        profile,
		WorkingDir:     wsPath,
		ReadOnlyPaths:  linuxRuntimeReadOnlyPaths(),
		ReadWritePaths: rwPaths,
		AllowEnv:       sanitizedHostEnv(),
		Limits: sandbox.Limits{
			MemoryBytes:    512 << 20,
			CPUTime:        timeout,
			MaxOutputBytes: MaxTotalOutputBytes,
			MaxOpenFiles:   256,
			MaxProcesses:   64,
			FileBytes:      64 << 20,
			Timeout:        timeout,
			RunDirBytes:    64 << 20,
		},
	}
	res, sErr := runSandbox(ctx, spec, command, args...)
	if sErr == nil {
		out := processExecResult{
			stdout:    res.Stdout,
			stderr:    res.Stderr,
			exitCode:  res.ExitCode,
			timedOut:  res.TimedOut,
			truncated: res.Truncated,
			posture:   SandboxPostureLinuxLandlock,
		}
		if res.Terminated && !res.TimedOut {
			return out, context.Canceled
		}
		return out, nil
	}
	if ctx.Err() != nil {
		return processExecResult{exitCode: -1, posture: SandboxPostureLinuxLandlock}, ctx.Err()
	}
	if containment == ContainmentLocked {
		if fault.HasCode(sErr, sandbox.ErrorCodeSandboxUnavailable) || fault.HasCode(sErr, sandbox.ErrorCodeSandboxInitFailed) {
			return processExecResult{exitCode: -1, posture: SandboxPostureHostOSCore}, wrapErr(ErrorCodeContainmentUnavailable, "locked containment is unavailable on this node", sErr)
		}
		return processExecResult{
			stdout:    res.Stdout,
			stderr:    res.Stderr,
			exitCode:  res.ExitCode,
			timedOut:  res.TimedOut,
			truncated: res.Truncated,
			posture:   SandboxPostureLinuxLandlock,
		}, sErr
	}
	if fault.HasCode(sErr, sandbox.ErrorCodeSandboxUnavailable) {
		if readOnly {
			return processExecResult{exitCode: -1, posture: SandboxPostureHostOSCore}, newErr(ErrorCodePermissionDenied, "remote.exec on read-only workspace requires Linux Landlock sandbox")
		}
		out, hErr := runHostProcessExec(ctx, wsPath, timeout, command, args, registerKill)
		out.posture = SandboxPostureHostOSCore
		return out, hErr
	}
	return processExecResult{
		stdout:    res.Stdout,
		stderr:    res.Stderr,
		exitCode:  res.ExitCode,
		timedOut:  res.TimedOut,
		truncated: res.Truncated,
		posture:   SandboxPostureLinuxLandlock,
	}, sErr
}
