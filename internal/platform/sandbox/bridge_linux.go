//go:build linux

package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

const (
	defaultBridgeSetupTimeout = 10 * time.Second
	maxBridgeSetupErrBytes    = 4096
)

type bridgeStopRequest struct {
	cancelDone <-chan struct{}
	grace      time.Duration
}

type teeLimitedWriter struct {
	buf *limitedBuffer
	dst io.Writer
}

func (t *teeLimitedWriter) Write(p []byte) (int, error) {
	prevLen := t.buf.buffer.Len()
	n, err := t.buf.Write(p)
	if t.dst != nil {
		written := t.buf.buffer.Len() - prevLen
		if written > 0 {
			_, _ = t.dst.Write(p[:written])
		}
	}
	return n, err
}

func awaitBridgeSetup(ctx context.Context, errR *os.File, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = defaultBridgeSetupTimeout
	}
	type setupOutcome struct {
		data []byte
	}
	ch := make(chan setupOutcome, 1)
	go func() {
		data, _ := io.ReadAll(io.LimitReader(errR, maxBridgeSetupErrBytes))
		_ = errR.Close()
		ch <- setupOutcome{data: data}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case out := <-ch:
		if len(out.data) > 0 {
			return Errorf(ErrorCodeSandboxInitFailed, "child setup: %s", strings.TrimSpace(string(out.data)))
		}
		return nil
	case <-timer.C:
		_ = errR.Close()
		return Errorf(ErrorCodeSandboxInitFailed, "child setup timed out")
	case <-ctx.Done():
		_ = errR.Close()
		return Errorf(ErrorCodeSandboxInitFailed, "child setup cancelled: %v", ctx.Err())
	}
}

func startBridge(ctx context.Context, spec *Spec, opts BridgeOptions, command string, args ...string) (*Bridge, error) {
	return startBridgeWithCgroups(ctx, hostCgroups(), spec, opts, command, args...)
}

func startBridgeWithCgroups(ctx context.Context, cgroups *cgroupHost, spec *Spec, opts BridgeOptions, command string, args ...string) (*Bridge, error) {
	if spec.AllowNetwork {
		return nil, Errorf(ErrorCodeSandboxUnavailable, "network access is not available in this sandbox")
	}
	resolved, err := resolveExecutable(command)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, Errorf(ErrorCodeSandboxUnavailable, "start child: %v", err)
	}
	payload, err := json.Marshal(childConfig{
		Profile:        spec.Profile,
		WorkingDir:     spec.WorkingDir,
		Subdir:         spec.Subdir,
		ReadOnlyPaths:  spec.ReadOnlyPaths,
		ReadWritePaths: spec.ReadWritePaths,
		AllowEnv:       spec.AllowEnv,
		Limits:         spec.Limits,
		Command:        resolved,
		Args:           args,
	})
	if err != nil {
		return nil, Errorf(ErrorCodeSandboxInitFailed, "encode child config: %v", err)
	}
	configR, configW, err := os.Pipe()
	if err != nil {
		return nil, Errorf(ErrorCodeSandboxInitFailed, "config pipe: %v", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		_ = configR.Close()
		_ = configW.Close()
		return nil, Errorf(ErrorCodeSandboxInitFailed, "error pipe: %v", err)
	}
	cg, err := cgroups.newCgroup(&spec.Limits)
	if err == nil && spec.Profile == ProfileInterpreter {
		if err = cg.killAsGroup(); err != nil {
			_ = cg.destroy()
		}
	}
	if err != nil {
		_ = configR.Close()
		_ = configW.Close()
		_ = errR.Close()
		_ = errW.Close()
		return nil, err
	}

	cmd := exec.CommandContext(context.WithoutCancel(ctx), "/proc/self/exe", ChildSentinel)
	cmd.Dir = spec.WorkingDir
	cmd.Env = append([]string(nil), spec.AllowEnv...)
	cmd.ExtraFiles = []*os.File{configR, errW}
	cmd.SysProcAttr = childSysProcAttr()

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		_ = configR.Close()
		_ = configW.Close()
		_ = errR.Close()
		_ = errW.Close()
		_ = cg.destroy()
		return nil, Errorf(ErrorCodeSandboxInitFailed, "stdin pipe: %v", err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = configR.Close()
		_ = configW.Close()
		_ = errR.Close()
		_ = errW.Close()
		_ = cg.destroy()
		return nil, Errorf(ErrorCodeSandboxInitFailed, "stdout pipe: %v", err)
	}
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	var stderr limitedBuffer
	if spec.Limits.MaxOutputBytes > 0 {
		stderr.limit = spec.Limits.MaxOutputBytes
	}
	if opts.Stderr != nil {
		cmd.Stderr = &teeLimitedWriter{buf: &stderr, dst: opts.Stderr}
	} else {
		cmd.Stderr = &stderr
	}

	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = configR.Close()
		_ = configW.Close()
		_ = errR.Close()
		_ = errW.Close()
		_ = cg.destroy()
		return nil, Errorf(ErrorCodeSandboxUnavailable, "start child: %v", err)
	}
	_ = stdinR.Close()
	_ = stdoutW.Close()
	_ = configR.Close()

	if err := cg.attach(cmd.Process.Pid); err != nil {
		_ = configW.Close()
		_ = errW.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = errR.Close()
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cg.kill()
		_ = cmd.Wait()
		_ = cg.destroy()
		return nil, Errorf(ErrorCodeSandboxInitFailed, "attach child to cgroup: %v", pathlessCause(err))
	}

	_, _ = configW.Write(payload)
	_ = configW.Close()
	_ = errW.Close()

	if err := awaitBridgeSetup(ctx, errR, opts.SetupTimeout); err != nil {
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cg.kill()
		_ = cmd.Wait()
		_ = cg.destroy()
		return nil, err
	}

	var watcher *runDirWatcher
	var diskExceeded <-chan struct{}
	if spec.Limits.RunDirBytes > 0 {
		watcher = startRunDirWatcher(ctx, spec.WorkingDir, spec.Limits.RunDirBytes)
		diskExceeded = watcher.exceeded
	}

	stopCh := make(chan bridgeStopRequest, 1)
	b := &Bridge{
		stdin:  stdinW,
		stdout: stdoutR,
		done:   make(chan struct{}),
		stopFn: func(stopCtx context.Context, grace time.Duration) {
			var cancelDone <-chan struct{}
			if stopCtx != nil {
				cancelDone = stopCtx.Done()
			}
			select {
			case stopCh <- bridgeStopRequest{cancelDone: cancelDone, grace: grace}:
			default:
			}
		},
	}

	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()

	go func() {
		defer close(b.done)
		timeout := time.NewTimer(spec.Limits.Timeout)
		defer timeout.Stop()

		var end runEnd
		var waitErr error
		select {
		case waitErr = <-waitDone:
		case <-timeout.C:
			end = runEnd{terminated: true, timedOut: true}
			_ = stdinW.Close()
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cg.kill()
			waitErr = <-waitDone
		case <-ctx.Done():
			end = runEnd{terminated: true, timedOut: errors.Is(ctx.Err(), context.DeadlineExceeded)}
			_ = stdinW.Close()
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cg.kill()
			waitErr = <-waitDone
		case <-diskExceeded:
			end = runEnd{terminated: true, diskLimited: true}
			_ = stdinW.Close()
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cg.kill()
			waitErr = <-waitDone
		case req := <-stopCh:
			_ = stdinW.Close()
			if req.grace > 0 && !sigtermDroppedByInit(cmd.Process.Pid) {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
				graceTimer := time.NewTimer(req.grace)
				select {
				case waitErr = <-waitDone:
					graceTimer.Stop()
				case <-graceTimer.C:
					end = runEnd{terminated: true}
					_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
					_ = cg.kill()
					waitErr = <-waitDone
				case <-req.cancelDone:
					graceTimer.Stop()
					end = runEnd{terminated: true}
					_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
					_ = cg.kill()
					waitErr = <-waitDone
				}
			} else {
				end = runEnd{terminated: true}
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				_ = cg.kill()
				waitErr = <-waitDone
			}
		}

		events := cg.events()
		_ = cg.destroy()
		if watcher != nil {
			watcher.stop()
			usage := measureRunDir(context.WithoutCancel(ctx), spec.WorkingDir, defaultRunDirBounds())
			end.diskLimited = end.diskLimited || usage.exceeds(spec.Limits.RunDirBytes)
			end.fileLimited = spec.Limits.FileBytes > 0 && usage.largest >= spec.Limits.FileBytes
		}
		var emptyStdout limitedBuffer
		if end.terminated {
			b.result = terminatedResult(&emptyStdout, &stderr, cmd, events, end)
		} else {
			b.result = exitedResult(&emptyStdout, &stderr, cmd, events, end, waitErr)
		}
	}()

	return b, nil
}
