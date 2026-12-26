//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/internal/platform/sandbox"
	builtinplugins "github.com/anggasct/aura/plugins"
	"golang.org/x/sys/unix"
)

const testConnectorJailArg = "__aura_connector_test_jail__"

func TestMain(m *testing.M) {
	if sandbox.IsChild(os.Args) {
		os.Exit(sandbox.RunChild())
	}
	if len(os.Args) >= 5 && os.Args[1] == testConnectorJailArg {
		os.Exit(runTestConnectorJail(os.Args[2], os.Args[3], os.Args[4], os.Args[5:]))
	}
	os.Exit(m.Run())
}

type testLandlockRulesetAttr struct {
	handledAccessFS uint64
}

type testLandlockPathBeneathAttr struct {
	allowedAccess uint64
	parentFd      int32
}

func runTestConnectorJail(workDir, scratchDir, exe string, args []string) int {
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
	attr := testLandlockRulesetAttr{handledAccessFS: handled}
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
		pb := testLandlockPathBeneathAttr{allowedAccess: access, parentFd: int32(fd)}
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

func buildAuraForConnectorTest(t *testing.T) string {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("find go: %v", err)
	}
	outPath := filepath.Join(t.TempDir(), "aura")
	cmd := exec.CommandContext(t.Context(), goBin, "build", "-trimpath", "-ldflags", "-s -w", "-o", outPath, ".")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build aura: %v\n%s", err, out)
	}
	resolved, err := filepath.EvalSymlinks(outPath)
	if err != nil {
		t.Fatalf("eval symlinks: %v", err)
	}
	return resolved
}

func makeEmptyReadOnlyDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "connector-empty")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	return dir
}

func makeTestScratchDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), sandbox.ConnectorScratchPrefix+"test")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("mkdir scratch dir: %v", err)
	}
	return dir
}

func runJailedConnectorDescribe(t *testing.T, workDir, exe string, args []string, payload []byte) (line []byte, exitCode int, err error) {
	t.Helper()
	prims, err := sandbox.Negotiate()
	if err == nil && len(sandbox.MissingMandatory(prims)) == 0 {
		session, startErr := sandbox.Start(t.Context(), &sandbox.SessionRequest{
			RequestID:     "desc",
			SessionID:     "test-connector",
			PrincipalID:   "test-owner",
			ToolName:      "connector-test",
			Profile:       sandbox.ProfileConnector,
			Executable:    exe,
			Arguments:     args,
			WorkingDir:    workDir,
			ReadOnlyPaths: []string{exe},
			SetupTimeout:  5 * time.Second,
			Environment:   map[string]string{},
			Limits: sandbox.Limits{
				Timeout:        5 * time.Second,
				MaxOutputBytes: 4 << 20,
				MemoryBytes:    512 << 20,
				MaxProcesses:   256,
				MaxOpenFiles:   256,
				FileBytes:      64 << 20,
			},
		})
		if startErr != nil {
			return nil, 1, startErr
		}
		line, reqErr := session.Request(t.Context(), payload)
		_ = session.Close(context.Background())
		return line, 0, reqErr
	}

	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	scratchDir := makeTestScratchDir(t)
	cmdArgs := append([]string{testConnectorJailArg, workDir, scratchDir, exe}, args...)
	cmd := exec.CommandContext(t.Context(), selfExe, cmdArgs...)
	cmd.Stdin = bytes.NewReader(append(bytes.Clone(payload), '\n'))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	exitCode = 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		}
	}
	line, _ = bufio.NewReader(&stdout).ReadBytes('\n')
	if len(line) == 0 && runErr != nil {
		return nil, exitCode, errors.New(stderr.String() + ": " + runErr.Error())
	}
	return line, exitCode, runErr
}

func TestConnectorDispatchFailsClosedOutsideSandbox(t *testing.T) {
	t.Parallel()
	exe := buildAuraForConnectorTest(t)

	scratchDir := makeTestScratchDir(t)

	cases := []struct {
		name string
		env  []string
	}{
		{name: "inherited_env", env: os.Environ()},
		{name: "empty_env_unsandboxed", env: []string{}},
		{name: "scratch_tmpdir_unsandboxed", env: []string{"TMPDIR=" + scratchDir}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), exe, "connector", "gmail")
			cmd.Env = tc.env
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			err := cmd.Run()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
				t.Fatalf("err = %v, stdout = %q, stderr = %q; want exit code 2", err, stdout.String(), stderr.String())
			}
			if stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want empty", stdout.String())
			}
		})
	}
}

func TestConnectorDispatchAllNineServeDescribeInsideSandbox(t *testing.T) {
	t.Parallel()
	exe := buildAuraForConnectorTest(t)
	emptyDir := makeEmptyReadOnlyDir(t)

	ids := builtinplugins.BuiltInIDs()
	if len(ids) != 9 {
		t.Fatalf("built-in connector count = %d, want 9", len(ids))
	}

	describeReq, err := json.Marshal(map[string]string{
		"v":    wire.Version,
		"type": "describe",
	})
	if err != nil {
		t.Fatalf("marshal describe: %v", err)
	}

	var totalWarm time.Duration
	warmCount := 0
	for idx, id := range ids {
		args := []string{"connector", id}
		if id == "caldav" || id == "carddav" {
			args = append(args, "--base-url", "https://dav.example.com")
		}
		start := time.Now()
		line, _, reqErr := runJailedConnectorDescribe(t, emptyDir, exe, args, describeReq)
		elapsed := time.Since(start)
		if reqErr != nil {
			t.Fatalf("describe(%s): %v", id, reqErr)
		}
		var resp struct {
			Type  string `json:"type"`
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(line), &resp); err != nil {
			t.Fatalf("unmarshal describe(%s): %v (raw=%q)", id, err, string(line))
		}
		if resp.Type != "tools" || len(resp.Tools) == 0 {
			t.Fatalf("describe(%s) = %+v, want non-empty tools", id, resp)
		}
		if idx > 0 {
			totalWarm += elapsed
			warmCount++
		}
	}
	avgWarm := totalWarm / time.Duration(warmCount)
	t.Logf("warm built-in connector sandboxed startup average = %s across %d connectors", avgWarm, warmCount)
}

func TestConnectorDispatchUnknownIDExitsCode2InsideSandbox(t *testing.T) {
	t.Parallel()
	exe := buildAuraForConnectorTest(t)
	emptyDir := makeEmptyReadOnlyDir(t)

	describeReq, marshalErr := json.Marshal(map[string]string{"v": wire.Version, "type": "describe"})
	if marshalErr != nil {
		t.Fatalf("marshal describe: %v", marshalErr)
	}
	line, exitCode, err := runJailedConnectorDescribe(t, emptyDir, exe, []string{"connector", "unknown-connector-id"}, describeReq)
	if err == nil || len(bytes.TrimSpace(line)) != 0 {
		t.Fatalf("unknown connector unexpectedly succeeded: line=%q err=%v", string(line), err)
	}
	if exitCode != 0 && exitCode != 2 {
		t.Fatalf("unknown connector exit code = %d, want 2", exitCode)
	}
}

func TestValidateConnectorEnv(t *testing.T) {
	t.Parallel()

	validScratch := makeTestScratchDir(t)

	root := t.TempDir()
	wrongPrefix := filepath.Join(root, "other-dir")
	if err := os.Mkdir(wrongPrefix, 0o700); err != nil {
		t.Fatalf("mkdir wrongPrefix: %v", err)
	}
	tooPermissive := filepath.Join(root, sandbox.ConnectorScratchPrefix+"wide")
	if err := os.Mkdir(tooPermissive, 0o755); err != nil {
		t.Fatalf("mkdir tooPermissive: %v", err)
	}
	if err := os.Chmod(tooPermissive, 0o755); err != nil {
		t.Fatalf("chmod tooPermissive: %v", err)
	}
	regularFile := filepath.Join(root, sandbox.ConnectorScratchPrefix+"file")
	if err := os.WriteFile(regularFile, []byte("x"), 0o600); err != nil {
		t.Fatalf("write regularFile: %v", err)
	}
	symlinkScratch := filepath.Join(root, sandbox.ConnectorScratchPrefix+"link")
	if err := os.Symlink(validScratch, symlinkScratch); err != nil {
		t.Fatalf("symlink scratch: %v", err)
	}
	barePrefix := filepath.Join(root, sandbox.ConnectorScratchPrefix)
	if err := os.Mkdir(barePrefix, 0o700); err != nil {
		t.Fatalf("mkdir barePrefix: %v", err)
	}
	missingScratch := filepath.Join(root, sandbox.ConnectorScratchPrefix+"missing")

	cases := []struct {
		name    string
		env     []string
		wantErr bool
	}{
		{name: "empty", env: nil, wantErr: false},
		{name: "valid_sandbox_scratch", env: []string{"TMPDIR=" + validScratch}, wantErr: false},
		{name: "extra_env_with_scratch", env: []string{"TMPDIR=" + validScratch, "PATH=/usr/bin"}, wantErr: true},
		{name: "non_tmpdir_var", env: []string{"PATH=/usr/bin"}, wantErr: true},
		{name: "empty_tmpdir", env: []string{"TMPDIR="}, wantErr: true},
		{name: "wrong_prefix", env: []string{"TMPDIR=" + wrongPrefix}, wantErr: true},
		{name: "bare_prefix", env: []string{"TMPDIR=" + barePrefix}, wantErr: true},
		{name: "relative_path", env: []string{"TMPDIR=" + sandbox.ConnectorScratchPrefix + "rel"}, wantErr: true},
		{name: "unclean_path", env: []string{"TMPDIR=" + validScratch + "/"}, wantErr: true},
		{name: "too_permissive_mode", env: []string{"TMPDIR=" + tooPermissive}, wantErr: true},
		{name: "regular_file", env: []string{"TMPDIR=" + regularFile}, wantErr: true},
		{name: "symlink", env: []string{"TMPDIR=" + symlinkScratch}, wantErr: true},
		{name: "nonexistent", env: []string{"TMPDIR=" + missingScratch}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := validateConnectorEnv(tc.env)
			if tc.wantErr && got == nil {
				t.Fatalf("validateConnectorEnv(%v) = nil, want error", tc.env)
			}
			if !tc.wantErr && got != nil {
				t.Fatalf("validateConnectorEnv(%v) = %v, want nil", tc.env, got)
			}
		})
	}
}
