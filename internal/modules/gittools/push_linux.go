//go:build linux

package gittools

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"syscall"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const pushWaitDelay = 5 * time.Second

type cappedBuffer struct {
	buf       bytes.Buffer
	limit     int64
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if c.limit <= 0 {
		return n, nil
	}
	remaining := c.limit - int64(c.buf.Len())
	if remaining <= 0 {
		c.truncated = true
		return n, nil
	}
	if int64(len(p)) > remaining {
		_, _ = c.buf.Write(p[:remaining])
		c.truncated = true
		return n, nil
	}
	_, _ = c.buf.Write(p)
	return n, nil
}

func (r *defaultGitRunner) RunPush(ctx context.Context, req *pushRunRequest) (runOutput, error) {
	if req == nil {
		return runOutput{}, Errorf(ErrorCodeInvalidArgument, "push git request must not be nil")
	}
	relSubdir := req.Subdir
	if relSubdir == "" {
		relSubdir = "."
	}
	if !req.Unconfined && req.Workspace != "" {
		opened, err := workspace.OpenDir(req.Workspace, relSubdir)
		if err != nil {
			if fault.HasCode(err, workspace.ErrorCodeUnsupported) {
				return runOutput{}, Errorf(ErrorCodeCapabilityUnavailable, "workspace git confinement requires Linux")
			}
			return runOutput{}, Errorf(ErrorCodeOutsideWorkspace, "repository directory failed workspace confinement check")
		}
		_ = opened.Close()
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultPushTimeout
	}
	maxOut := req.MaxOutputBytes
	if maxOut <= 0 {
		maxOut = defaultMaxOutputBytes
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if err := validateSSHIdentityFile(req.SSHIdentityFile); err != nil {
		return runOutput{}, err
	}
	fullArgs := gitHardeningArgs(true, true, false, req.SSHIdentityFile)
	fullArgs = append(fullArgs, req.ExtraConfig...)
	fullArgs = append(fullArgs, req.Args...)

	cmd := exec.CommandContext(runCtx, "git", fullArgs...)
	cmd.Dir = req.RepoDir
	cmd.Env = gitBaseEnv(req.CeilingDir)
	cmd.WaitDelay = pushWaitDelay
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}

	stdout := &cappedBuffer{limit: maxOut}
	stderr := &cappedBuffer{limit: maxOut}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err := cmd.Run()
	out := runOutput{
		Stdout:          stdout.buf.String(),
		Stderr:          stderr.buf.String(),
		StdoutTruncated: stdout.truncated,
		StderrTruncated: stderr.truncated,
		Truncated:       stdout.truncated || stderr.truncated,
	}
	if err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			out.TimedOut = true
			out.ExitCode = -1
			return out, nil
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			out.ExitCode = exitErr.ExitCode()
			return out, nil
		}
		return runOutput{}, Errorf(ErrorCodeGitFailed, "failed to run git push")
	}
	return out, nil
}
