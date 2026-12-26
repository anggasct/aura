//go:build linux

package sandbox

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"golang.org/x/sys/unix"
)

const sessionCloseGrace = 2 * time.Second

const sessionSetupWait = 10 * time.Second

const sessionDefaultOutputLimit = 1 << 20

const sessionIODeadline = 5 * time.Second

func startSession(ctx context.Context, req *SessionRequest, spec *Spec) (*Session, error) {
	return startSessionWithCgroups(ctx, hostCgroups(), req, spec)
}

func startSessionWithCgroups(ctx context.Context, cgroups *cgroupHost, req *SessionRequest, spec *Spec) (*Session, error) {
	scoped, scratch, err := withScratch(spec)
	if err != nil {
		return nil, err
	}
	session, err := launchSession(ctx, cgroups, req, scoped, scratch)
	if err != nil {
		removeScratch(scratch)
		return nil, err
	}
	return session, nil
}

func launchSession(ctx context.Context, cgroups *cgroupHost, req *SessionRequest, spec *Spec, scratch string) (*Session, error) {
	resolved, err := resolveExecutable(req.Executable)
	if err != nil {
		return nil, err
	}
	var hostProxySock, childProxySock *os.File
	mcpProxyFD := 0
	keepFDsEnd := uint(defaultKeepFDsEnd)
	if req.ProxyHandler != nil {
		pair, spErr := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		if spErr != nil {
			return nil, Errorf(ErrorCodeSandboxInitFailed, "create proxy socketpair: %v", spErr)
		}
		hostProxySock = os.NewFile(uintptr(pair[0]), "mcp-proxy-host")
		childProxySock = os.NewFile(uintptr(pair[1]), "mcp-proxy-child")
		mcpProxyFD = 5
		keepFDsEnd = 6
	}
	payload, err := json.Marshal(childConfig{
		Profile:            spec.Profile,
		WorkingDir:         spec.WorkingDir,
		WorkingDirReadOnly: spec.WorkingDirReadOnly,
		ReadOnlyPaths:      spec.ReadOnlyPaths,
		ReadWritePaths:     spec.ReadWritePaths,
		AllowEnv:           spec.AllowEnv,
		Limits:             spec.Limits,
		Command:            resolved,
		Args:               req.Arguments,
		MCPProxyFD:         mcpProxyFD,
		KeepFDsEnd:         keepFDsEnd,
	})
	if err != nil {
		closeFiles(hostProxySock, childProxySock)
		return nil, Errorf(ErrorCodeSandboxInitFailed, "encode child config: %v", err)
	}
	configR, configW, err := os.Pipe()
	if err != nil {
		closeFiles(hostProxySock, childProxySock)
		return nil, Errorf(ErrorCodeSandboxInitFailed, "config pipe: %v", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		closeFiles(hostProxySock, childProxySock)
		_ = configR.Close()
		_ = configW.Close()
		return nil, Errorf(ErrorCodeSandboxInitFailed, "error pipe: %v", err)
	}
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		closeFiles(hostProxySock, childProxySock)
		_ = configR.Close()
		_ = configW.Close()
		_ = errR.Close()
		_ = errW.Close()
		return nil, Errorf(ErrorCodeSandboxInitFailed, "stdin pipe: %v", err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		closeFiles(hostProxySock, childProxySock)
		_ = configR.Close()
		_ = configW.Close()
		_ = errR.Close()
		_ = errW.Close()
		_ = stdinR.Close()
		_ = stdinW.Close()
		return nil, Errorf(ErrorCodeSandboxInitFailed, "stdout pipe: %v", err)
	}
	created, err := cgroups.newCgroup(&spec.Limits)
	if err != nil {
		closeFiles(hostProxySock, childProxySock)
		closeAll(configR, configW, errR, errW, stdinR, stdinW, stdoutR, stdoutW)
		return nil, err
	}
	cg := &created

	cmd := exec.CommandContext(context.WithoutCancel(ctx), "/proc/self/exe", ChildSentinel)
	cmd.Dir = spec.WorkingDir
	cmd.Env = append([]string(nil), spec.AllowEnv...)
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.ExtraFiles = []*os.File{configR, errW}
	if childProxySock != nil {
		cmd.ExtraFiles = append(cmd.ExtraFiles, childProxySock)
	}
	cmd.SysProcAttr = childSysProcAttr()

	ls := &linuxSession{
		req:       *req,
		pid:       -1,
		cmd:       cmd,
		cg:        cg,
		stdin:     stdinW,
		stdout:    stdoutR,
		scratch:   scratch,
		reader:    bufio.NewReader(stdoutR),
		reapDone:  make(chan struct{}),
		brokenTap: make(chan struct{}),
	}
	abort := func(setupErr error) (*Session, error) {
		if ls.proxyStop != nil {
			ls.proxyStop()
			ls.proxyStop = nil
		}
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-ls.reapDone
		}
		closeFiles(hostProxySock, childProxySock)
		closeAll(configR, configW, errR, errW, stdinR, stdinW, stdoutR, stdoutW)
		_ = cg.destroy()
		return nil, setupErr
	}
	if err := cmd.Start(); err != nil {
		return abort(Errorf(ErrorCodeSandboxUnavailable, "start child: %v", err))
	}
	ls.pid = cmd.Process.Pid
	go func() {
		ls.reapErr = cmd.Wait()
		close(ls.reapDone)
	}()
	_ = configR.Close()
	closeFiles(childProxySock)
	childProxySock = nil
	_, _ = configW.Write(payload)
	_ = configW.Close()
	_ = errW.Close()
	_ = stdinR.Close()
	_ = stdoutW.Close()

	if err := cg.attach(ls.pid); err != nil {
		return abort(Errorf(ErrorCodeSandboxInitFailed, "attach child to cgroup: %v", pathlessCause(err)))
	}

	if hostProxySock != nil {
		ln, _, recvErr := receiveProxyListener(ctx, hostProxySock, setupWait(req))
		closeFiles(hostProxySock)
		hostProxySock = nil
		if recvErr != nil {
			return abort(recvErr)
		}
		stopFn, startErr := req.ProxyHandler(ln)
		if startErr != nil {
			_ = ln.Close()
			return abort(startErr)
		}
		ls.proxyStop = stopFn
	}

	if err := awaitChildSetup(errR, setupWait(req)); err != nil {
		return abort(err)
	}
	closeAll(errR)
	ls.armWatch(ctx)
	return &Session{sessionAPI: ls}, nil
}

func awaitChildSetup(errR *os.File, limit time.Duration) error {
	_ = errR.SetReadDeadline(time.Now().Add(limit))
	initErr, readErr := io.ReadAll(io.LimitReader(errR, maxChildInitErrBytes))
	if len(initErr) > 0 {
		return Errorf(ErrorCodeSandboxInitFailed, "child setup: %s", strings.TrimSpace(string(initErr)))
	}
	if readErr != nil {
		return Errorf(ErrorCodeSandboxInitFailed, "child setup did not complete: %v", readErr)
	}
	return nil
}

type linuxSession struct {
	mu          sync.Mutex
	req         SessionRequest
	pid         int
	cmd         *exec.Cmd
	cg          *cgroup
	stdin       *os.File
	scratch     string
	stdout      *os.File
	reader      *bufio.Reader
	reapDone    chan struct{}
	reapErr     error
	closed      bool
	watchStop   context.CancelFunc
	proxyStop   func()
	pendingLine bool
	brokenFlag  atomic.Bool
	brokenTap   chan struct{}
	brokeOnce   sync.Once
}

var _ sessionAPI = (*linuxSession)(nil)

func (ls *linuxSession) markBroken() {
	ls.brokeOnce.Do(func() {
		ls.brokenFlag.Store(true)
		close(ls.brokenTap)
	})
}

func (ls *linuxSession) isBroken() bool {
	return ls.brokenFlag.Load()
}

func (ls *linuxSession) armWatch(ctx context.Context) {
	if ctx == nil {
		return
	}
	watchC, watchStop := context.WithCancel(ctx)
	ls.mu.Lock()
	if ls.closed {
		ls.mu.Unlock()
		watchStop()
		return
	}
	ls.watchStop = watchStop
	ls.mu.Unlock()
	go func() {
		<-watchC.Done()
		watchStop() // release the child context's plumbing either way
		_ = ls.close(watchC)
	}()
}

func (ls *linuxSession) close(_ context.Context) error {
	ls.mu.Lock()
	if ls.closed || ls.pid <= 0 {
		ls.mu.Unlock()
		return nil
	}
	ls.closed = true
	pid := ls.pid
	watchStop := ls.watchStop
	ls.watchStop = nil
	proxyStop := ls.proxyStop
	ls.proxyStop = nil
	ls.mu.Unlock()
	if watchStop != nil {
		watchStop()
	}
	if proxyStop != nil {
		proxyStop()
	}

	_ = syscall.Kill(-pid, syscall.SIGTERM)
	grace := sessionCloseGrace
	if sigtermDroppedByInit(pid) {
		grace = 0
	}
	select {
	case <-ls.reapDone:
	case <-time.After(grace):
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		<-ls.reapDone
	}
	closeAll(ls.stdin, ls.stdout)
	removeScratch(ls.scratch)
	ls.markBroken()
	_ = ls.cg.destroy()
	return nil
}

func (ls *linuxSession) request(ctx context.Context, payload []byte) ([]byte, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()

	if ls.closed {
		return nil, Errorf(ErrorCodeSessionClosed, "session is closed")
	}
	if ls.isBroken() {
		return nil, Errorf(ErrorCodeSessionBroken, "session child is gone")
	}

	exchange, cancel := context.WithTimeout(ctx, ls.exchangeTimeout(ctx))
	defer cancel()

	if ls.pendingLine {
		if err := ls.stdout.SetReadDeadline(ioDeadline(exchange)); err != nil {
			ls.markBroken()
			return nil, Errorf(ErrorCodeSessionBroken, "arm recovery drain: %v", err)
		}
		err := ls.drainLine()
		_ = ls.stdout.SetReadDeadline(time.Time{})
		if err != nil {
			if isDeadline(err) {
				return nil, Errorf(ErrorCodeSandboxTimeout, "recovery drain past deadline: %v", err)
			}
			ls.markBroken()
			return nil, Errorf(ErrorCodeSessionBroken, "recovery drain: %v", err)
		}
		ls.pendingLine = false
	}

	sent, err := writeFrame(exchange, ls.stdin, payload)
	if err != nil {
		if sent > 0 || !isDeadline(err) {
			ls.markBroken()
			return nil, Errorf(ErrorCodeSessionBroken, "write to session child: %v", err)
		}
		return nil, Errorf(ErrorCodeSandboxTimeout, "request not sent before deadline: %v", err)
	}

	response, err := ls.readLine(exchange)
	switch {
	case err == nil:
		return response, nil
	case isDeadline(err):
		ls.pendingLine = true
		return nil, Errorf(ErrorCodeSandboxTimeout, "response past deadline: %v", err)
	case isOutputExceeded(err):
		if derr := ls.stdout.SetReadDeadline(ioDeadline(exchange)); derr == nil {
			derr = ls.drainLine()
			_ = ls.stdout.SetReadDeadline(time.Time{})
			if derr != nil {
				if isDeadline(derr) {
					ls.pendingLine = true
					return nil, err
				}
				ls.markBroken()
				return nil, Errorf(ErrorCodeSessionBroken, "drain oversized response: %v", derr)
			}
		} else {
			ls.markBroken()
			return nil, Errorf(ErrorCodeSessionBroken, "arm response drain: %v", derr)
		}
		return nil, err
	default:
		ls.markBroken()
		return nil, Errorf(ErrorCodeSessionBroken, "read from session child: %v", err)
	}
}

func (ls *linuxSession) readLine(exchange context.Context) ([]byte, error) {
	if err := ls.stdout.SetReadDeadline(ioDeadline(exchange)); err != nil {
		return nil, err
	}
	defer func() { _ = ls.stdout.SetReadDeadline(time.Time{}) }()
	limit := ls.outputLimit()
	var out []byte
	for {
		frag, err := ls.reader.ReadSlice('\n')
		out = append(out, frag...)
		if int64(len(out)) > limit {
			return nil, Errorf(ErrorCodeSandboxOutputExceeded, "response exceeds %d bytes", limit)
		}
		if err == nil {
			return bytes.TrimSuffix(out, []byte("\n")), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			msg := "child closed stdout mid-exchange"
			if cause := ls.exitCause(); cause != "" {
				msg += "; " + cause
			}
			return nil, Errorf(ErrorCodeSessionBroken, "%s", msg)
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return nil, Errorf(ErrorCodeSandboxTimeout, "response read past deadline")
		}
		return nil, err
	}
}

func (ls *linuxSession) drainLine() error {
	for {
		_, err := ls.reader.ReadSlice('\n')
		if err == nil {
			return nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			return Errorf(ErrorCodeSessionBroken, "child closed stdout during drain")
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return Errorf(ErrorCodeSandboxTimeout, "drain past deadline")
		}
		return err
	}
}

func (ls *linuxSession) outputLimit() int64 {
	if ls.req.Limits.MaxOutputBytes > 0 {
		return ls.req.Limits.MaxOutputBytes
	}
	return sessionDefaultOutputLimit
}

func (ls *linuxSession) exitCause() string {
	select {
	case <-ls.reapDone:
	default:
		return ""
	}
	var exitErr *exec.ExitError
	if errors.As(ls.reapErr, &exitErr) {
		return fmt.Sprintf("child exit: %v", exitErr)
	}
	if ls.reapErr != nil {
		return fmt.Sprintf("child wait: %v", ls.reapErr)
	}
	return "child exited cleanly"
}

func (ls *linuxSession) exchangeTimeout(ctx context.Context) time.Duration {
	timeout := ls.req.Limits.Timeout
	deadline, ok := ctx.Deadline()
	if !ok {
		return timeout
	}
	return min(time.Until(deadline), timeout)
}

func setupWait(req *SessionRequest) time.Duration {
	if req.SetupTimeout > 0 {
		return req.SetupTimeout
	}
	return min(req.Limits.Timeout, sessionSetupWait)
}

func closeAll(files ...*os.File) {
	for _, f := range files {
		_ = f.Close()
	}
}

func writeFrame(exchange context.Context, stdin *os.File, payload []byte) (int, error) {
	if err := stdin.SetWriteDeadline(ioDeadline(exchange)); err != nil {
		return 0, err
	}
	defer func() { _ = stdin.SetWriteDeadline(time.Time{}) }()
	frame := make([]byte, 0, len(payload)+1)
	frame = append(frame, payload...)
	frame = append(frame, '\n')
	return stdin.Write(frame)
}

func ioDeadline(exchange context.Context) time.Time {
	if deadline, ok := exchange.Deadline(); ok {
		return deadline
	}
	return time.Now().Add(sessionIODeadline)
}

func isDeadline(err error) bool {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	return fault.HasCode(err, ErrorCodeSandboxTimeout)
}

func isOutputExceeded(err error) bool {
	return fault.HasCode(err, ErrorCodeSandboxOutputExceeded)
}

func sigtermDroppedByInit(pid int) bool {
	status, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return false
	}
	caught, okCaught := signalMask(string(status), "SigCgt:")
	ignored, okIgnored := signalMask(string(status), "SigIgn:")
	if !okCaught || !okIgnored {
		return false
	}
	bit := uint64(1) << (syscall.SIGTERM - 1)
	return caught&bit == 0 && ignored&bit == 0
}

func signalMask(status, field string) (uint64, bool) {
	for line := range strings.SplitSeq(status, "\n") {
		if value, found := strings.CutPrefix(line, field); found {
			mask, err := strconv.ParseUint(strings.TrimSpace(value), 16, 64)
			return mask, err == nil
		}
	}
	return 0, false
}
