//go:build unix

package sandbox

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

const unconfinedStopGrace = 2 * time.Second

func unconfinedWorkDir(spec *Spec) string {
	if spec.Subdir == "" {
		return spec.WorkingDir
	}
	if filepath.IsAbs(spec.Subdir) {
		return spec.Subdir
	}
	return filepath.Join(spec.WorkingDir, filepath.FromSlash(spec.Subdir))
}

func resolveUnconfinedExecutable(command string) (string, error) {
	if strings.Contains(command, "/") {
		return command, nil
	}
	resolved, err := exec.LookPath(command)
	if err != nil {
		return "", Errorf(ErrorCodeSandboxUnavailable, "resolve %q: %v", command, err)
	}
	return resolved, nil
}

type unconfinedBuffer struct {
	limit     int64
	buffer    bytes.Buffer
	truncated bool
}

func (b *unconfinedBuffer) Write(p []byte) (int, error) {
	if b.limit > 0 && int64(b.buffer.Len())+int64(len(p)) > b.limit {
		remaining := int(b.limit) - b.buffer.Len()
		if remaining > 0 {
			_, _ = b.buffer.Write(p[:remaining])
		}
		b.truncated = true
		return len(p), nil
	}
	return b.buffer.Write(p)
}

func (b *unconfinedBuffer) String() string {
	return b.buffer.String()
}

func runUnconfined(ctx context.Context, spec *Spec, command string, args ...string) (Result, error) {
	resolved, err := resolveUnconfinedExecutable(command)
	if err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, Errorf(ErrorCodeSandboxUnavailable, "start child: %v", err)
	}

	cmd := exec.CommandContext(context.WithoutCancel(ctx), resolved, args...)
	cmd.Dir = unconfinedWorkDir(spec)
	if len(spec.AllowEnv) > 0 {
		cmd.Env = slices.Clone(spec.AllowEnv)
	} else {
		cmd.Env = []string{"PATH=/usr/bin:/bin"}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if len(spec.Stdin) > 0 {
		cmd.Stdin = bytes.NewReader(spec.Stdin)
	}
	var stdout, stderr unconfinedBuffer
	if spec.Limits.MaxOutputBytes > 0 {
		stdout.limit = spec.Limits.MaxOutputBytes
		stderr.limit = spec.Limits.MaxOutputBytes
	}
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return Result{}, Errorf(ErrorCodeSandboxUnavailable, "start child: %v", err)
	}

	timeout := time.NewTimer(spec.Limits.Timeout)
	defer timeout.Stop()
	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()

	var waitErr error
	var terminated, timedOut bool
	select {
	case waitErr = <-waitDone:
	case <-timeout.C:
		terminated = true
		timedOut = true
	case <-ctx.Done():
		terminated = true
		timedOut = errors.Is(ctx.Err(), context.DeadlineExceeded)
	}
	if terminated {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		waitErr = <-waitDone
	}

	var result Result
	if terminated {
		result = Result{
			Stdout:          stdout.String(),
			Stderr:          stderr.String(),
			Output:          stdout.String() + stderr.String(),
			Terminated:      true,
			TimedOut:        timedOut,
			StdoutTruncated: stdout.truncated,
			StderrTruncated: stderr.truncated,
			Truncated:       stdout.truncated || stderr.truncated,
		}
	} else {
		var exitErr *exec.ExitError
		if waitErr != nil && !errors.As(waitErr, &exitErr) {
			return Result{}, waitErr
		}
		out := strings.TrimRight(stdout.String(), "\n")
		errOut := strings.TrimRight(stderr.String(), "\n")
		result = Result{
			Output:          strings.TrimRight(out+errOut, "\n"),
			Stdout:          out,
			Stderr:          errOut,
			StdoutTruncated: stdout.truncated,
			StderrTruncated: stderr.truncated,
			Truncated:       stdout.truncated || stderr.truncated,
		}
		if exitErr != nil {
			result.ExitCode = exitErr.ExitCode()
		}
	}
	if state := cmd.ProcessState; state != nil {
		result.CPUTime = state.UserTime() + state.SystemTime()
		if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			result.Signal = int(status.Signal())
			result.ExitCode = -1
		}
	}
	return result, nil
}

type unconfinedStopReq struct {
	grace time.Duration
}

type unixProcess struct {
	pid    int
	cmd    *exec.Cmd
	doneCh chan struct{}
	stopCh chan unconfinedStopReq
	once   sync.Once

	mu     sync.Mutex
	result Result
}

func startProcessUnconfined(ctx context.Context, spec *Spec, opts ProcessOptions, command string, args ...string) (processImpl, error) {
	resolved, err := resolveUnconfinedExecutable(command)
	if err != nil {
		return nil, Errorf(ErrorCodeSandboxUnavailable, "start child: %v", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, Errorf(ErrorCodeSandboxUnavailable, "start child: %v", err)
	}

	cmd := exec.CommandContext(context.WithoutCancel(ctx), resolved, args...)
	cmd.Dir = unconfinedWorkDir(spec)
	if len(spec.AllowEnv) > 0 {
		cmd.Env = slices.Clone(spec.AllowEnv)
	} else {
		cmd.Env = []string{"PATH=/usr/bin:/bin"}
	}
	cmd.Stdin = nil
	cmd.Stdout = opts.Stdout
	cmd.Stderr = opts.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		return nil, Errorf(ErrorCodeSandboxUnavailable, "start child: %v", err)
	}

	up := &unixProcess{
		pid:    cmd.Process.Pid,
		cmd:    cmd,
		doneCh: make(chan struct{}),
		stopCh: make(chan unconfinedStopReq, 1),
	}
	go up.supervise(ctx, spec.Limits.Timeout)
	return up, nil
}

func (p *unixProcess) supervise(ctx context.Context, limit time.Duration) {
	defer close(p.doneCh)

	waitDone := make(chan error, 1)
	go func() { waitDone <- p.cmd.Wait() }()

	var timer *time.Timer
	var timeoutCh <-chan time.Time
	if limit > 0 {
		timer = time.NewTimer(limit)
		defer timer.Stop()
		timeoutCh = timer.C
	}

	var waitErr error
	var terminated, timedOut bool
	var grace time.Duration

	select {
	case waitErr = <-waitDone:
	case <-timeoutCh:
		terminated = true
		timedOut = true
		grace = unconfinedStopGrace
	case req := <-p.stopCh:
		terminated = true
		grace = req.grace
	case <-ctx.Done():
		terminated = true
		timedOut = errors.Is(ctx.Err(), context.DeadlineExceeded)
		grace = unconfinedStopGrace
	}

	if terminated {
		waitErr = p.terminate(waitDone, grace)
	}

	res := Result{
		Terminated: terminated,
		TimedOut:   timedOut,
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		res.ExitCode = exitErr.ExitCode()
	}
	if state := p.cmd.ProcessState; state != nil {
		res.CPUTime = state.UserTime() + state.SystemTime()
		if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			res.Signal = int(status.Signal())
			res.ExitCode = -1
		}
	}

	p.mu.Lock()
	p.result = res
	p.mu.Unlock()
}

func (p *unixProcess) terminate(waitDone <-chan error, grace time.Duration) error {
	_ = syscall.Kill(-p.pid, syscall.SIGTERM)
	if grace > 0 {
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case err := <-waitDone:
			return err
		case <-timer.C:
		}
	}
	_ = syscall.Kill(-p.pid, syscall.SIGKILL)
	return <-waitDone
}

func (p *unixProcess) done() <-chan struct{} {
	return p.doneCh
}

func (p *unixProcess) wait() Result {
	<-p.doneCh
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.result
}

func (p *unixProcess) stop(ctx context.Context, grace time.Duration) Result {
	if grace < 0 {
		grace = unconfinedStopGrace
	}
	if ctx != nil {
		if deadline, ok := ctx.Deadline(); ok {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				grace = 0
			} else if remaining < grace {
				grace = remaining
			}
		}
	}
	p.once.Do(func() {
		select {
		case p.stopCh <- unconfinedStopReq{grace: grace}:
		default:
		}
	})
	return p.wait()
}
