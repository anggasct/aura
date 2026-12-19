//go:build linux

package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	defaultDesktopSetupTimeout = 10 * time.Second
	desktopProxyChildFD        = 5
	desktopConfigFDFlag        = "--config-fd=6"
	desktopErrFDFlag           = "--err-fd=7"
	desktopKeepFDsEnd          = 5
	desktopMaxStderrBytes      = 64 << 10
)

func desktopChildSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		Setpgid:     true,
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWPID | syscall.CLONE_NEWNET | syscall.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
	}
}

func launchDesktop(ctx context.Context, spec *DesktopSpec) (*DesktopProcess, error) {
	return launchDesktopWithCgroups(ctx, hostCgroups(), spec)
}

func launchDesktopWithCgroups(ctx context.Context, cgroups *cgroupHost, spec *DesktopSpec) (*DesktopProcess, error) {
	resolved, err := resolveExecutable(spec.Command)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, Errorf(ErrorCodeSandboxUnavailable, "start desktop child: %v", err)
	}
	setupTimeout := spec.SetupTimeout
	if setupTimeout <= 0 {
		setupTimeout = defaultDesktopSetupTimeout
	}
	env := cleanBrowserEnv(spec.AllowEnv)
	payload, err := json.Marshal(childConfig{
		Profile:        ProfileDesktop,
		WorkingDir:     spec.WorkingDir,
		ReadOnlyPaths:  spec.ReadOnlyPaths,
		ReadWritePaths: spec.ReadWritePaths,
		AllowEnv:       env,
		Limits:         spec.Limits,
		Command:        resolved,
		Args:           spec.Args,
		BrowserProxyFD: desktopProxyChildFD,
		KeepFDsEnd:     desktopKeepFDsEnd,
	})
	if err != nil {
		return nil, Errorf(ErrorCodeSandboxInitFailed, "encode desktop child config: %v", err)
	}

	ctrlInR, ctrlInW, err := os.Pipe()
	if err != nil {
		return nil, Errorf(ErrorCodeSandboxInitFailed, "desktop control input pipe: %v", err)
	}
	ctrlOutR, ctrlOutW, err := os.Pipe()
	if err != nil {
		closeFiles(ctrlInR, ctrlInW)
		return nil, Errorf(ErrorCodeSandboxInitFailed, "desktop control output pipe: %v", err)
	}
	sockPair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		closeFiles(ctrlInR, ctrlInW, ctrlOutR, ctrlOutW)
		return nil, Errorf(ErrorCodeSandboxInitFailed, "desktop proxy socketpair: %v", err)
	}
	hostSock := os.NewFile(uintptr(sockPair[0]), "desktop-proxy-host")
	childSock := os.NewFile(uintptr(sockPair[1]), "desktop-proxy-child")

	configR, configW, err := os.Pipe()
	if err != nil {
		closeFiles(ctrlInR, ctrlInW, ctrlOutR, ctrlOutW, hostSock, childSock)
		return nil, Errorf(ErrorCodeSandboxInitFailed, "desktop config pipe: %v", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		closeFiles(ctrlInR, ctrlInW, ctrlOutR, ctrlOutW, hostSock, childSock, configR, configW)
		return nil, Errorf(ErrorCodeSandboxInitFailed, "desktop error pipe: %v", err)
	}

	cg, err := cgroups.newCgroup(&spec.Limits)
	if err == nil {
		if err = cg.killAsGroup(); err != nil {
			_ = cg.destroy()
		}
	}
	if err != nil {
		closeFiles(ctrlInR, ctrlInW, ctrlOutR, ctrlOutW, hostSock, childSock, configR, configW, errR, errW)
		return nil, err
	}

	cmd := exec.CommandContext(
		context.WithoutCancel(ctx),
		"/proc/self/exe",
		ChildSentinel,
		desktopConfigFDFlag,
		desktopErrFDFlag,
	)
	cmd.Dir = spec.WorkingDir
	cmd.Env = env
	cmd.ExtraFiles = []*os.File{ctrlInR, ctrlOutW, childSock, configR, errW}
	cmd.SysProcAttr = desktopChildSysProcAttr()
	stderr := &syncLimitedBuffer{buf: limitedBuffer{limit: desktopMaxStderrBytes}}
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		closeFiles(ctrlInR, ctrlInW, ctrlOutR, ctrlOutW, hostSock, childSock, configR, configW, errR, errW)
		_ = cg.destroy()
		return nil, Errorf(ErrorCodeSandboxUnavailable, "start desktop child: %v", err)
	}
	closeFiles(ctrlInR, ctrlOutW, childSock, configR)

	abortLaunch := func(launchErr error) (*DesktopProcess, error) {
		closeFiles(configW, errW, errR, hostSock, ctrlInW, ctrlOutR)
		if killErr := cg.kill(); killErr != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		_ = cmd.Wait()
		_ = cg.destroy()
		return nil, launchErr
	}

	if err := cg.attach(cmd.Process.Pid); err != nil {
		return abortLaunch(Errorf(ErrorCodeSandboxInitFailed, "attach desktop child to cgroup: %v", pathlessCause(err)))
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

	return &DesktopProcess{
		controlIn:  ctrlInW,
		controlOut: ctrlOutR,
		listener:   listener,
		proxyPort:  proxyPort,
		done:       done,
		stderrFn:   stderr.String,
		closeFn: func() error {
			var errs []error
			for _, closeErr := range []error{listener.Close(), ctrlInW.Close(), ctrlOutR.Close()} {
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
	}, nil
}
