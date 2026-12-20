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
	timeout time.Duration,
	command string,
	args []string,
	registerKill func(func()),
) (processExecResult, error) {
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
		AllowEnv:       []string{"PATH", "HOME", "LANG", "LC_ALL"},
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
	res, sErr := sandbox.Run(ctx, spec, command, args...)
	if sErr == nil {
		return processExecResult{
			stdout:    res.Stdout,
			stderr:    res.Stderr,
			exitCode:  res.ExitCode,
			timedOut:  res.TimedOut,
			truncated: res.Truncated,
			posture:   SandboxPostureLinuxLandlock,
		}, nil
	}
	if fault.HasCode(sErr, sandbox.ErrorCodeSandboxUnavailable) {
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
