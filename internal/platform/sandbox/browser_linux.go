//go:build linux

package sandbox

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	defaultBrowserSetupTimeout = 10 * time.Second
	browserProxyChildFD        = 5
	browserConfigFDFlag        = "--config-fd=6"
	browserErrFDFlag           = "--err-fd=7"
	browserKeepFDsEnd          = 5
	browserPollSliceMs         = 50
	browserMaxStderrBytes      = 64 << 10
)

type syncLimitedBuffer struct {
	mu  sync.Mutex
	buf limitedBuffer
}

func (b *syncLimitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLimitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func browserChildSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		Setpgid:     true,
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWPID | syscall.CLONE_NEWNET | syscall.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
	}
}

func cleanBrowserEnv(allowEnv []string) []string {
	if len(allowEnv) == 0 {
		return []string{}
	}
	return slices.Clone(allowEnv)
}

func launchBrowser(ctx context.Context, spec *BrowserSpec) (*BrowserProcess, error) {
	return launchBrowserWithCgroups(ctx, hostCgroups(), spec)
}

func launchBrowserWithCgroups(ctx context.Context, cgroups *cgroupHost, spec *BrowserSpec) (*BrowserProcess, error) {
	resolved, err := resolveExecutable(spec.Command)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, Errorf(ErrorCodeSandboxUnavailable, "start browser child: %v", err)
	}
	setupTimeout := spec.SetupTimeout
	if setupTimeout <= 0 {
		setupTimeout = defaultBrowserSetupTimeout
	}
	env := cleanBrowserEnv(spec.AllowEnv)
	payload, err := json.Marshal(childConfig{
		Profile:        ProfileBrowser,
		WorkingDir:     spec.WorkingDir,
		ReadOnlyPaths:  spec.ReadOnlyPaths,
		ReadWritePaths: spec.ReadWritePaths,
		AllowEnv:       env,
		Limits:         spec.Limits,
		Command:        resolved,
		Args:           spec.Args,
		BrowserProxyFD: browserProxyChildFD,
		KeepFDsEnd:     browserKeepFDsEnd,
	})
	if err != nil {
		return nil, Errorf(ErrorCodeSandboxInitFailed, "encode browser child config: %v", err)
	}

	cdpInR, cdpInW, err := os.Pipe()
	if err != nil {
		return nil, Errorf(ErrorCodeSandboxInitFailed, "cdp input pipe: %v", err)
	}
	cdpOutR, cdpOutW, err := os.Pipe()
	if err != nil {
		closeFiles(cdpInR, cdpInW)
		return nil, Errorf(ErrorCodeSandboxInitFailed, "cdp output pipe: %v", err)
	}
	sockPair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		closeFiles(cdpInR, cdpInW, cdpOutR, cdpOutW)
		return nil, Errorf(ErrorCodeSandboxInitFailed, "proxy socketpair: %v", err)
	}
	hostSock := os.NewFile(uintptr(sockPair[0]), "browser-proxy-host")
	childSock := os.NewFile(uintptr(sockPair[1]), "browser-proxy-child")

	configR, configW, err := os.Pipe()
	if err != nil {
		closeFiles(cdpInR, cdpInW, cdpOutR, cdpOutW, hostSock, childSock)
		return nil, Errorf(ErrorCodeSandboxInitFailed, "config pipe: %v", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		closeFiles(cdpInR, cdpInW, cdpOutR, cdpOutW, hostSock, childSock, configR, configW)
		return nil, Errorf(ErrorCodeSandboxInitFailed, "error pipe: %v", err)
	}

	cg, err := cgroups.newCgroup(&spec.Limits)
	if err == nil {
		if err = cg.killAsGroup(); err != nil {
			_ = cg.destroy()
		}
	}
	if err != nil {
		closeFiles(cdpInR, cdpInW, cdpOutR, cdpOutW, hostSock, childSock, configR, configW, errR, errW)
		return nil, err
	}

	cmd := exec.CommandContext(
		context.WithoutCancel(ctx),
		"/proc/self/exe",
		ChildSentinel,
		browserConfigFDFlag,
		browserErrFDFlag,
	)
	cmd.Dir = spec.WorkingDir
	cmd.Env = env
	cmd.ExtraFiles = []*os.File{cdpInR, cdpOutW, childSock, configR, errW}
	cmd.SysProcAttr = browserChildSysProcAttr()
	stderr := &syncLimitedBuffer{buf: limitedBuffer{limit: browserMaxStderrBytes}}
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		closeFiles(cdpInR, cdpInW, cdpOutR, cdpOutW, hostSock, childSock, configR, configW, errR, errW)
		_ = cg.destroy()
		return nil, Errorf(ErrorCodeSandboxUnavailable, "start browser child: %v", err)
	}
	closeFiles(cdpInR, cdpOutW, childSock, configR)

	abortLaunch := func(launchErr error) (*BrowserProcess, error) {
		closeFiles(configW, errW, errR, hostSock, cdpInW, cdpOutR)
		if killErr := cg.kill(); killErr != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		_ = cmd.Wait()
		_ = cg.destroy()
		return nil, launchErr
	}

	if err := cg.attach(cmd.Process.Pid); err != nil {
		return abortLaunch(Errorf(ErrorCodeSandboxInitFailed, "attach browser child to cgroup: %v", pathlessCause(err)))
	}
	_, _ = configW.Write(payload)
	_ = configW.Close()
	_ = errW.Close()

	listener, proxyPort, err := receiveProxyListener(ctx, hostSock, setupTimeout)
	_ = hostSock.Close()
	if err != nil {
		if ctx.Err() == nil {
			if setupErr := readChildSetupError(errR, time.Second); setupErr != nil {
				return abortLaunch(setupErr)
			}
		}
		return abortLaunch(err)
	}

	if err := awaitBridgeSetup(ctx, errR, setupTimeout); err != nil {
		_ = listener.Close()
		return abortLaunch(err)
	}

	watchCtx, watchCancel := context.WithCancel(context.WithoutCancel(ctx))
	var watcher *runDirWatcher
	var diskExceeded <-chan struct{}
	if spec.Limits.RunDirBytes > 0 {
		watcher = startRunDirWatcher(watchCtx, spec.WorkingDir, spec.Limits.RunDirBytes)
		diskExceeded = watcher.exceeded
	}

	done := make(chan struct{})
	waitDone := make(chan struct{})
	go func() {
		defer close(waitDone)
		_ = cmd.Wait()
	}()

	go func() {
		defer close(done)
		defer watchCancel()
		timer := time.NewTimer(spec.Limits.Timeout)
		defer timer.Stop()
		select {
		case <-waitDone:
		case <-diskExceeded:
			killLiveCgroup(cg, cmd.Process.Pid, waitDone)
			<-waitDone
		case <-timer.C:
			killLiveCgroup(cg, cmd.Process.Pid, waitDone)
			<-waitDone
		case <-watchCtx.Done():
			killLiveCgroup(cg, cmd.Process.Pid, waitDone)
			<-waitDone
		}
		if watcher != nil {
			watcher.stop()
		}
	}()

	proc := &BrowserProcess{
		cdpIn:     cdpInW,
		cdpOut:    cdpOutR,
		listener:  listener,
		proxyPort: proxyPort,
		done:      done,
		stderrFn:  stderr.String,
		closeFn: func() error {
			var errs []error
			for _, closeErr := range []error{listener.Close(), cdpInW.Close(), cdpOutR.Close()} {
				if closeErr != nil && !isAlreadyClosedErr(closeErr) {
					errs = append(errs, closeErr)
				}
			}
			watchCancel()
			if killErr := cg.kill(); killErr != nil {
				select {
				case <-waitDone:
				default:
					_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				}
				errs = append(errs, pathlessCause(killErr))
			}
			<-done
			if destroyErr := cg.destroy(); destroyErr != nil && !errors.Is(destroyErr, os.ErrNotExist) {
				errs = append(errs, pathlessCause(destroyErr))
			}
			return errors.Join(errs...)
		},
	}
	return proc, nil
}

func killLiveCgroup(cg cgroup, pid int, waitDone <-chan struct{}) {
	if err := cg.kill(); err != nil {
		select {
		case <-waitDone:
		default:
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
	}
}

func isAlreadyClosedErr(err error) bool {
	return errors.Is(err, os.ErrClosed) || errors.Is(err, net.ErrClosed)
}

func readChildSetupError(errR *os.File, timeout time.Duration) error {
	ch := make(chan []byte, 1)
	go func() {
		data, _ := io.ReadAll(io.LimitReader(errR, maxChildInitErrBytes))
		_ = errR.Close()
		ch <- data
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case data := <-ch:
		msg := strings.TrimSpace(string(data))
		if msg == "" {
			return nil
		}
		return Errorf(ErrorCodeSandboxInitFailed, "child setup: %s", msg)
	case <-timer.C:
		_ = errR.Close()
		return nil
	}
}

func receiveProxyListener(ctx context.Context, hostSock *os.File, timeout time.Duration) (net.Listener, int, error) {
	rawFD := hostSock.Fd()
	if rawFD > math.MaxInt32 {
		return nil, 0, Errorf(ErrorCodeSandboxInitFailed, "invalid proxy socket descriptor")
	}
	pollFD := int32(rawFD)
	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			return nil, 0, Errorf(ErrorCodeSandboxInitFailed, "proxy listener handoff cancelled: %v", err)
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, 0, Errorf(ErrorCodeSandboxInitFailed, "proxy listener handoff timed out")
		}
		sliceMs := browserPollSliceMs
		if remMs := int(remaining.Milliseconds()); remMs < sliceMs {
			sliceMs = max(remMs, 1)
		}
		fds := []unix.PollFd{{Fd: pollFD, Events: unix.POLLIN}}
		n, err := unix.Poll(fds, sliceMs)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return nil, 0, Errorf(ErrorCodeSandboxInitFailed, "poll proxy socketpair: %v", err)
		}
		if n == 0 {
			continue
		}
		break
	}

	var portBuf [2]byte
	oob := make([]byte, unix.CmsgSpace(4))
	n, oobn, _, _, err := unix.Recvmsg(int(pollFD), portBuf[:], oob, unix.MSG_CMSG_CLOEXEC)
	if err != nil {
		return nil, 0, Errorf(ErrorCodeSandboxInitFailed, "receive proxy listener fd: %v", err)
	}
	if n != len(portBuf) {
		return nil, 0, Errorf(ErrorCodeSandboxInitFailed, "invalid proxy port payload length %d", n)
	}
	msgs, err := unix.ParseSocketControlMessage(oob[:oobn])
	if err != nil {
		return nil, 0, Errorf(ErrorCodeSandboxInitFailed, "parse proxy socket control message: %v", err)
	}
	var receivedFDs []int
	for _, msg := range msgs {
		fds, parseErr := unix.ParseUnixRights(&msg)
		if parseErr != nil {
			closeRawFDs(receivedFDs)
			return nil, 0, Errorf(ErrorCodeSandboxInitFailed, "parse proxy unix rights: %v", parseErr)
		}
		receivedFDs = append(receivedFDs, fds...)
	}
	if len(receivedFDs) != 1 {
		closeRawFDs(receivedFDs)
		return nil, 0, Errorf(ErrorCodeSandboxInitFailed, "expected 1 proxy listener fd, got %d", len(receivedFDs))
	}
	lfd := receivedFDs[0]
	file := os.NewFile(uintptr(lfd), "browser-proxy-listener")
	if file == nil {
		_ = unix.Close(lfd)
		return nil, 0, Errorf(ErrorCodeSandboxInitFailed, "wrap proxy listener fd")
	}
	listener, err := net.FileListener(file)
	_ = file.Close()
	if err != nil {
		return nil, 0, Errorf(ErrorCodeSandboxInitFailed, "construct proxy listener: %v", err)
	}
	return listener, int(binary.BigEndian.Uint16(portBuf[:])), nil
}

func closeFiles(files ...*os.File) {
	for _, f := range files {
		if f != nil {
			_ = f.Close()
		}
	}
}

func closeRawFDs(fds []int) {
	for _, fd := range fds {
		if fd >= 0 {
			_ = unix.Close(fd)
		}
	}
}
