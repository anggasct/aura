//go:build linux

package sandbox

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"golang.org/x/sys/unix"
)

func TestParseChildFDsDefaultsAndOverrides(t *testing.T) {
	t.Parallel()
	cfgFD, errFD := parseChildFDs(nil)
	if cfgFD != 3 || errFD != 4 {
		t.Fatalf("defaults = (%d, %d), want (3, 4)", cfgFD, errFD)
	}
	cfgFD, errFD = parseChildFDs([]string{"--config-fd=6", "--err-fd=7"})
	if cfgFD != 6 || errFD != 7 {
		t.Fatalf("overrides = (%d, %d), want (6, 7)", cfgFD, errFD)
	}
	cfgFD, errFD = parseChildFDs([]string{"--config-fd=1", "--err-fd=bad"})
	if cfgFD != 3 || errFD != 4 {
		t.Fatalf("invalid overrides = (%d, %d), want (3, 4)", cfgFD, errFD)
	}
}

func TestBrowserSpecValidation(t *testing.T) {
	t.Parallel()
	valid := func() BrowserSpec {
		return BrowserSpec{
			WorkingDir: t.TempDir(),
			Command:    "/usr/bin/true",
			Limits: Limits{
				MemoryBytes:     512 << 20,
				MaxProcesses:    128,
				FileBytes:       64 << 20,
				MaxOpenFiles:    512,
				RunDirBytes:     128 << 20,
				CPUQuotaPercent: 200,
				Timeout:         30 * time.Second,
			},
		}
	}
	if err := (*BrowserSpec)(nil).validate(); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("nil spec err = %v, want %s", err, ErrorCodeInvalidArgument)
	}
	spec := valid()
	if err := spec.validate(); err != nil {
		t.Fatalf("valid spec err = %v", err)
	}
	lowMem := valid()
	lowMem.Limits.MemoryBytes = 64 << 20
	if err := lowMem.validate(); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("low memory err = %v, want %s", err, ErrorCodeInvalidArgument)
	}
	badCPU := valid()
	badCPU.Limits.CPUQuotaPercent = 9999
	if err := badCPU.validate(); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("bad cpu quota err = %v, want %s", err, ErrorCodeInvalidArgument)
	}
}

func TestReceiveProxyListenerSCMRightsHandoff(t *testing.T) {
	t.Parallel()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("Socketpair: %v", err)
	}
	hostSock := os.NewFile(uintptr(pair[0]), "host")
	childFD := pair[1]
	defer func() { _ = hostSock.Close() }()

	lfd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		_ = unix.Close(childFD)
		t.Fatalf("Socket: %v", err)
	}
	if err := unix.Bind(lfd, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}, Port: 0}); err != nil {
		_ = unix.Close(lfd)
		_ = unix.Close(childFD)
		t.Fatalf("Bind: %v", err)
	}
	if err := unix.Listen(lfd, 8); err != nil {
		_ = unix.Close(lfd)
		_ = unix.Close(childFD)
		t.Fatalf("Listen: %v", err)
	}
	sa, err := unix.Getsockname(lfd)
	if err != nil {
		_ = unix.Close(lfd)
		_ = unix.Close(childFD)
		t.Fatalf("Getsockname: %v", err)
	}
	inet4, ok := sa.(*unix.SockaddrInet4)
	if !ok {
		_ = unix.Close(lfd)
		_ = unix.Close(childFD)
		t.Fatalf("unexpected sockaddr type %T", sa)
	}
	wantPort := inet4.Port
	var portBuf [2]byte
	binary.BigEndian.PutUint16(portBuf[:], uint16(wantPort))
	if err := unix.Sendmsg(childFD, portBuf[:], unix.UnixRights(lfd), nil, 0); err != nil {
		_ = unix.Close(lfd)
		_ = unix.Close(childFD)
		t.Fatalf("Sendmsg: %v", err)
	}
	_ = unix.Close(lfd)
	_ = unix.Close(childFD)

	listener, gotPort, err := receiveProxyListener(t.Context(), hostSock, time.Second)
	if err != nil {
		t.Fatalf("receiveProxyListener: %v", err)
	}
	defer func() { _ = listener.Close() }()
	if gotPort != wantPort {
		t.Fatalf("port = %d, want %d", gotPort, wantPort)
	}

	errCh := make(chan error, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			errCh <- acceptErr
			return
		}
		_, _ = io.WriteString(conn, "pong")
		errCh <- conn.Close()
	}()
	dialer := &net.Dialer{Timeout: time.Second}
	client, err := dialer.DialContext(t.Context(), "tcp", listener.Addr().String())
	if err != nil {
		t.Fatalf("Dial received listener: %v", err)
	}
	defer func() { _ = client.Close() }()
	got, err := io.ReadAll(client)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(got) != "pong" {
		t.Fatalf("got %q, want pong", string(got))
	}
	if acceptErr := <-errCh; acceptErr != nil {
		t.Fatalf("accept goroutine: %v", acceptErr)
	}
}

func TestReceiveProxyListenerRespectsCancellation(t *testing.T) {
	t.Parallel()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("Socketpair: %v", err)
	}
	hostSock := os.NewFile(uintptr(pair[0]), "host")
	defer func() {
		_ = hostSock.Close()
		_ = unix.Close(pair[1])
	}()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := receiveProxyListener(ctx, hostSock, time.Second); !fault.HasCode(err, ErrorCodeSandboxInitFailed) {
		t.Fatalf("cancelled handoff err = %v, want %s", err, ErrorCodeSandboxInitFailed)
	}
}

func TestBrowserLandlockPolicyIncludesDevicesAndRuntimeRoots(t *testing.T) {
	t.Parallel()
	devices := landlockDeviceRules(ProfileBrowser, 4)
	if len(devices) != 3 {
		t.Fatalf("browser device rules = %d, want 3 (/dev/urandom, /dev/null, /proc)", len(devices))
	}
	roots := landlockRuntimeRoots(ProfileBrowser)
	if len(roots) == 0 {
		t.Fatal("browser runtime roots must not be empty on Linux")
	}
}

func TestBrowserChildIsolationHelpers(t *testing.T) {
	t.Parallel()
	attr := browserChildSysProcAttr()
	for _, flag := range []uintptr{syscall.CLONE_NEWUSER, syscall.CLONE_NEWPID, syscall.CLONE_NEWNET, syscall.CLONE_NEWNS} {
		if attr.Cloneflags&flag == 0 {
			t.Fatalf("browserChildSysProcAttr missing clone flag %#x", flag)
		}
	}
	if !attr.Setpgid {
		t.Fatal("browserChildSysProcAttr must set Setpgid")
	}
	env := cleanBrowserEnv(nil)
	if env == nil || len(env) != 0 {
		t.Fatalf("cleanBrowserEnv(nil) = %#v, want non-nil empty slice", env)
	}
	var nilCtx context.Context
	if _, err := LaunchBrowser(nilCtx, &BrowserSpec{}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("LaunchBrowser(nil) err = %v, want %s", err, ErrorCodeInvalidArgument)
	}
}

func TestSyncLimitedBufferConcurrentWriteAndRead(t *testing.T) {
	t.Parallel()
	buf := &syncLimitedBuffer{buf: limitedBuffer{limit: 1024}}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				_, _ = buf.Write([]byte("stderr-line\n"))
				_ = buf.String()
			}
		}()
	}
	wg.Wait()
	if buf.String() == "" {
		t.Fatal("expected captured stderr output")
	}
}
