//go:build linux

package app

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"unsafe"

	"github.com/anggasct/aura/internal/modules/plugin/connector"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"golang.org/x/sys/unix"
)

const appConnectorTestJailArg = "__aura_app_connector_test_jail__"

type appLandlockRulesetAttr struct {
	handledAccessFS uint64
}

type appLandlockPathBeneathAttr struct {
	allowedAccess uint64
	parentFd      int32
}

func runAppConnectorTestJail(workDir, scratchDir, exe string, args []string) int {
	runtime.LockOSThread()
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return 11
	}
	handled := uint64(
		unix.LANDLOCK_ACCESS_FS_EXECUTE |
			unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
			unix.LANDLOCK_ACCESS_FS_READ_FILE |
			unix.LANDLOCK_ACCESS_FS_READ_DIR |
			unix.LANDLOCK_ACCESS_FS_REMOVE_DIR |
			unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
			unix.LANDLOCK_ACCESS_FS_MAKE_CHAR |
			unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
			unix.LANDLOCK_ACCESS_FS_MAKE_REG |
			unix.LANDLOCK_ACCESS_FS_MAKE_SOCK |
			unix.LANDLOCK_ACCESS_FS_MAKE_FIFO |
			unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
			unix.LANDLOCK_ACCESS_FS_MAKE_SYM,
	)
	attr := appLandlockRulesetAttr{handledAccessFS: handled}
	ruleset, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0)
	if errno != 0 {
		return 12
	}
	defer func() { _ = unix.Close(int(ruleset)) }()

	addRule := func(path string, access uint64) error {
		fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		defer func() { _ = unix.Close(fd) }()
		pb := appLandlockPathBeneathAttr{allowedAccess: access, parentFd: int32(fd)}
		if _, _, e := unix.Syscall(unix.SYS_LANDLOCK_ADD_RULE, ruleset, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&pb))); e != 0 {
			return e
		}
		return nil
	}
	if err := addRule(exe, uint64(unix.LANDLOCK_ACCESS_FS_EXECUTE|unix.LANDLOCK_ACCESS_FS_READ_FILE)); err != nil {
		return 13
	}
	if err := addRule(workDir, uint64(unix.LANDLOCK_ACCESS_FS_EXECUTE|unix.LANDLOCK_ACCESS_FS_READ_FILE|unix.LANDLOCK_ACCESS_FS_READ_DIR)); err != nil {
		return 14
	}
	if err := addRule(scratchDir, handled); err != nil {
		return 19
	}
	if _, _, e := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, ruleset, 0, 0); e != 0 {
		return 15
	}
	filter := []unix.SockFilter{
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: 0},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jt: 0, Jf: 1, K: uint32(unix.SYS_PRCTL)},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ERRNO | uint32(syscall.EPERM)},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW},
	}
	prog := unix.SockFprog{
		Len:    uint16(len(filter)),
		Filter: &filter[0],
	}
	if err := unix.Prctl(unix.PR_SET_SECCOMP, unix.SECCOMP_MODE_FILTER, uintptr(unsafe.Pointer(&prog)), 0, 0); err != nil {
		return 16
	}
	if err := unix.Chdir(workDir); err != nil {
		return 17
	}
	if err := unix.Exec(exe, append([]string{exe}, args...), []string{"TMPDIR=" + scratchDir}); err != nil {
		return 18
	}
	return 0
}

type cachedConnectorEntry struct {
	once sync.Once
	path string
	err  error
}

var (
	connectorCacheMu  sync.Mutex
	connectorCacheDir string
	connectorCacheMap = map[string]*cachedConnectorEntry{}
)

func ensureConnectorCacheDir() (string, error) {
	connectorCacheMu.Lock()
	defer connectorCacheMu.Unlock()
	if connectorCacheDir != "" {
		return connectorCacheDir, nil
	}
	dir, err := os.MkdirTemp("", "aura-connector-cache-*")
	if err != nil {
		return "", fmt.Errorf("create connector cache dir: %w", err)
	}
	connectorCacheDir = dir
	return dir, nil
}

func cleanupCachedConnectors() {
	connectorCacheMu.Lock()
	dir := connectorCacheDir
	connectorCacheDir = ""
	connectorCacheMu.Unlock()
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

func cachedConnectorBinaryPath(name, pkg string) (string, error) {
	connectorCacheMu.Lock()
	entry, ok := connectorCacheMap[name]
	if !ok {
		entry = &cachedConnectorEntry{}
		connectorCacheMap[name] = entry
	}
	connectorCacheMu.Unlock()

	entry.once.Do(func() {
		goBinary, err := exec.LookPath("go")
		if err != nil {
			entry.err = fmt.Errorf("find go toolchain: %w", err)
			return
		}
		dir, err := ensureConnectorCacheDir()
		if err != nil {
			entry.err = err
			return
		}
		outPath := filepath.Join(dir, name)
		build := exec.CommandContext(context.Background(), goBinary, "build", "-trimpath", "-ldflags", "-s -w", "-o", outPath, pkg)
		build.Env = append(os.Environ(), "CGO_ENABLED=0")
		if output, err := build.CombinedOutput(); err != nil {
			entry.err = fmt.Errorf("build %s: %w\n%s", name, err, output)
			return
		}
		if err := os.Chmod(outPath, 0o700); err != nil {
			entry.err = fmt.Errorf("chmod %s: %w", name, err)
			return
		}
		resolved, err := filepath.EvalSymlinks(outPath)
		if err != nil {
			resolved = outPath
		}
		entry.path = resolved
	})
	return entry.path, entry.err
}

func cachedAuraBinaryPath(t *testing.T) string {
	t.Helper()
	path, err := cachedConnectorBinaryPath("aura", "github.com/anggasct/aura/cmd/aura")
	if err != nil {
		t.Fatalf("%v", err)
	}
	return path
}

func emptyConnectorWorkDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "connector-empty")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir empty connector workdir: %v", err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("chmod empty connector workdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	return dir
}

func configureBuiltInConnectorLaunch(t *testing.T, cfg *connector.Config, extraArgs ...string) {
	t.Helper()
	exe := cachedAuraBinaryPath(t)
	cfg.Executable = exe
	cfg.Arguments = append([]string{"connector", cfg.ID}, extraArgs...)
	cfg.WorkingDir = emptyConnectorWorkDir(t)
	cfg.ReadOnlyPaths = []string{exe}
}

type countingSandboxStarter struct {
	mu       sync.Mutex
	inner    connector.Starter
	requests []connector.SessionRequest
}

func newCountingSandboxStarter() *countingSandboxStarter {
	return &countingSandboxStarter{inner: connector.NewSandboxStarter(sandbox.Start)}
}

func (s *countingSandboxStarter) StartSession(ctx context.Context, req *connector.SessionRequest) (connector.Session, error) {
	s.mu.Lock()
	s.requests = append(s.requests, *req)
	s.mu.Unlock()
	if prims, err := sandbox.Negotiate(); err == nil && len(sandbox.MissingMandatory(prims)) == 0 {
		return s.inner.StartSession(ctx, req)
	}
	selfExe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	baseTmp, err := filepath.Abs(os.TempDir())
	if err != nil {
		return nil, err
	}
	scratchDir, err := os.MkdirTemp(baseTmp, sandbox.ConnectorScratchPrefix)
	if err != nil {
		return nil, err
	}
	cmdArgs := append([]string{appConnectorTestJailArg, req.WorkingDir, scratchDir, req.Executable}, req.Arguments...)
	cmd := exec.CommandContext(ctx, selfExe, cmdArgs...)
	cmd.Dir = req.WorkingDir
	cmd.Env = []string{}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = os.RemoveAll(scratchDir)
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = os.RemoveAll(scratchDir)
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(scratchDir)
		return nil, err
	}
	session := &processSession{cmd: cmd, stdin: stdin, lines: make(chan []byte), done: make(chan struct{}), scratchDir: scratchDir}
	go func() {
		defer close(session.lines)
		reader := bufio.NewReaderSize(stdout, 4<<20)
		for {
			line, readErr := reader.ReadBytes('\n')
			if readErr != nil {
				return
			}
			select {
			case session.lines <- bytes.TrimSuffix(line, []byte("\n")):
			case <-session.done:
				return
			}
		}
	}()
	return session, nil
}

func linkCachedConnector(t *testing.T, name, pkg, dstPath string) {
	t.Helper()
	if name == "aura" && pkg == "github.com/anggasct/aura/cmd/aura" {
		if err := os.WriteFile(dstPath, []byte("#!/bin/sh\nexit 2\n"), 0o700); err != nil {
			t.Fatalf("write placeholder bundle binary %s: %v", dstPath, err)
		}
		return
	}
	srcPath, err := cachedConnectorBinaryPath(name, pkg)
	if err != nil {
		t.Fatalf("%v", err)
	}
	if err := os.Link(srcPath, dstPath); err != nil {
		if symErr := os.Symlink(srcPath, dstPath); symErr != nil {
			t.Fatalf("link %s: %v (symlink: %v)", name, err, symErr)
		}
	}
}
