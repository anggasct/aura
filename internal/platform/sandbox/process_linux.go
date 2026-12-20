//go:build linux

package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	defaultProcessSetupTimeout = 10 * time.Second
	defaultProcessStopGrace    = 2 * time.Second
	maxProcessInitErrBytes     = 4096
)

type stopRequest struct {
	grace time.Duration
}

type linuxProcess struct {
	pid     int
	cmd     *exec.Cmd
	cg      *cgroup
	scratch string
	doneCh  chan struct{}
	stopCh  chan stopRequest
	once    sync.Once

	mu     sync.Mutex
	result Result
}

func startProcess(ctx context.Context, spec *Spec, opts ProcessOptions, command string, args ...string) (processImpl, error) {
	primitives, err := Negotiate()
	if err != nil {
		return nil, err
	}
	if err := Require(primitives); err != nil {
		return nil, err
	}
	cgroups := hostCgroups()
	if _, err := cgroups.available(); err != nil {
		return nil, err
	}
	resolved, err := resolveExecutable(command)
	if err != nil {
		return nil, Errorf(ErrorCodeSandboxUnavailable, "start child: %v", err)
	}
	preparedSpec, scratch, err := withScratch(spec)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(childConfig{
		Profile:            preparedSpec.Profile,
		WorkingDir:         preparedSpec.WorkingDir,
		WorkingDirReadOnly: preparedSpec.WorkingDirReadOnly,
		Subdir:             preparedSpec.Subdir,
		ReadOnlyPaths:      preparedSpec.ReadOnlyPaths,
		ReadWritePaths:     preparedSpec.ReadWritePaths,
		AllowEnv:           preparedSpec.AllowEnv,
		Limits:             preparedSpec.Limits,
		Command:            resolved,
		Args:               args,
	})
	if err != nil {
		removeScratch(scratch)
		return nil, Errorf(ErrorCodeSandboxInitFailed, "encode child config: %v", err)
	}

	configR, configW, err := os.Pipe()
	if err != nil {
		removeScratch(scratch)
		return nil, Errorf(ErrorCodeSandboxInitFailed, "config pipe: %v", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		_ = configR.Close()
		_ = configW.Close()
		removeScratch(scratch)
		return nil, Errorf(ErrorCodeSandboxInitFailed, "error pipe: %v", err)
	}

	cg, err := cgroups.newCgroup(&preparedSpec.Limits)
	if err == nil {
		if err = cg.killAsGroup(); err != nil {
			_ = cg.destroy()
		}
	}
	if err != nil {
		_ = configR.Close()
		_ = configW.Close()
		_ = errR.Close()
		_ = errW.Close()
		removeScratch(scratch)
		return nil, err
	}

	cmd := exec.CommandContext(context.WithoutCancel(ctx), "/proc/self/exe", ChildSentinel)
	cmd.Dir = preparedSpec.WorkingDir
	cmd.Env = slices.Clone(preparedSpec.AllowEnv)
	cmd.Stdin = nil
	cmd.Stdout = opts.Stdout
	cmd.Stderr = opts.Stderr
	cmd.ExtraFiles = []*os.File{configR, errW}
	cmd.SysProcAttr = childSysProcAttr()

	if err := cmd.Start(); err != nil {
		_ = configR.Close()
		_ = configW.Close()
		_ = errW.Close()
		_ = errR.Close()
		_ = cg.destroy()
		removeScratch(scratch)
		return nil, Errorf(ErrorCodeSandboxUnavailable, "start child: %v", err)
	}
	_ = configR.Close()
	_ = errW.Close()

	pid := cmd.Process.Pid
	if err := cg.attach(pid); err != nil {
		_ = configW.Close()
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = cg.kill()
		_ = cmd.Wait()
		_ = errR.Close()
		_ = cg.destroy()
		removeScratch(scratch)
		return nil, Errorf(ErrorCodeSandboxInitFailed, "attach child to cgroup: %v", pathlessCause(err))
	}
	_, _ = configW.Write(payload)
	_ = configW.Close()

	setupTimeout := opts.SetupTimeout
	if setupTimeout <= 0 {
		setupTimeout = defaultProcessSetupTimeout
	}
	setupErr := awaitProcessSetup(errR, setupTimeout)
	_ = errR.Close()
	if setupErr != nil {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = cg.kill()
		_ = cmd.Wait()
		_ = cg.destroy()
		removeScratch(scratch)
		return nil, setupErr
	}

	lp := &linuxProcess{
		pid:     pid,
		cmd:     cmd,
		cg:      &cg,
		scratch: scratch,
		doneCh:  make(chan struct{}),
		stopCh:  make(chan stopRequest, 1),
	}
	go lp.supervise(ctx, preparedSpec.Limits.Timeout)
	return lp, nil
}

func awaitProcessSetup(errR *os.File, limit time.Duration) error {
	_ = errR.SetReadDeadline(time.Now().Add(limit))
	initErr, readErr := io.ReadAll(io.LimitReader(errR, maxProcessInitErrBytes))
	if len(initErr) > 0 {
		return Errorf(ErrorCodeSandboxInitFailed, "child setup: %s", strings.TrimSpace(string(initErr)))
	}
	if readErr != nil {
		return Errorf(ErrorCodeSandboxInitFailed, "child setup did not complete: %v", readErr)
	}
	return nil
}

func (p *linuxProcess) supervise(ctx context.Context, limit time.Duration) {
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
		grace = defaultProcessStopGrace
	case req := <-p.stopCh:
		terminated = true
		grace = req.grace
	case <-ctx.Done():
		terminated = true
		timedOut = errors.Is(ctx.Err(), context.DeadlineExceeded)
		grace = defaultProcessStopGrace
	}

	if terminated {
		waitErr = p.terminate(waitDone, grace)
	}

	events := p.cg.events()
	_ = p.cg.destroy()
	removeScratch(p.scratch)

	res := Result{
		Terminated:  terminated,
		TimedOut:    timedOut,
		OOMKilled:   events.oomKills > 0,
		PidsLimited: events.pidsMax > 0,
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

func (p *linuxProcess) terminate(waitDone <-chan error, grace time.Duration) error {
	_ = syscall.Kill(-p.pid, syscall.SIGTERM)
	effectiveGrace := grace
	if effectiveGrace <= 0 || sigtermDroppedByInit(p.pid) {
		effectiveGrace = 0
	}
	if effectiveGrace > 0 {
		timer := time.NewTimer(effectiveGrace)
		defer timer.Stop()
		select {
		case err := <-waitDone:
			return err
		case <-timer.C:
		}
	}
	_ = syscall.Kill(-p.pid, syscall.SIGKILL)
	_ = p.cg.kill()
	return <-waitDone
}

func (p *linuxProcess) done() <-chan struct{} {
	return p.doneCh
}

func (p *linuxProcess) wait() Result {
	<-p.doneCh
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.result
}

func (p *linuxProcess) stop(ctx context.Context, grace time.Duration) Result {
	if grace < 0 {
		grace = defaultProcessStopGrace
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
		case p.stopCh <- stopRequest{grace: grace}:
		default:
		}
	})
	return p.wait()
}
