//go:build linux && integration

package sandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestMain(m *testing.M) {
	if IsChild(os.Args) {
		os.Exit(RunChild())
	}
	buildDir, err := buildProbeBinary()
	if err != nil {
		fmt.Fprintln(os.Stderr, "build the probe connector:", err)
		_ = os.RemoveAll(buildDir)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(buildDir)
	os.Exit(code)
}

func baseSpec(t *testing.T) Spec {
	t.Helper()
	return Spec{
		WorkingDir: t.TempDir(),
		AllowEnv:   []string{"PATH=" + os.Getenv("PATH")},
		Limits:     Limits{Timeout: 10 * time.Second},
	}
}

func TestIntegrationSessionInitFailureFailsClosed(t *testing.T) {
	req := sessionRequest(t)
	req.ReadOnlyPaths = []string{"/nonexistent-sandbox-probe-path"}
	_, err := Start(t.Context(), req)
	if !fault.HasCode(err, ErrorCodeSandboxInitFailed) {
		t.Fatalf("Start = %v, want sandbox_init_failed", err)
	}
}

func TestIntegrationRunBasicOutput(t *testing.T) {
	spec := baseSpec(t)
	result, err := Run(context.Background(), &spec, "printf", "hello-sandbox")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.ExitCode != 0 || result.Output != "hello-sandbox" {
		t.Fatalf("result=%+v, want exit 0 output hello-sandbox", result)
	}
}

func TestIntegrationEnvAllowlistExcludesParentSecrets(t *testing.T) {
	t.Setenv("AURA_SANDBOX_CANARY", "canary-zz9-6k2")
	spec := baseSpec(t)
	result, err := Run(context.Background(), &spec, "env")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.Contains(result.Output, "AURA_SANDBOX_CANARY") || strings.Contains(result.Output, "canary-zz9-6k2") {
		t.Fatalf("canary leaked into child:\n%s", result.Output)
	}
}

func TestIntegrationWorkingDirConfined(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "marker.txt"), []byte("inside"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	spec := baseSpec(t)
	spec.WorkingDir = dir
	result, err := Run(context.Background(), &spec, "sh", "-c", "test -f marker.txt && pwd")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.ExitCode != 0 {
		t.Fatalf("exit=%d out=%q", result.ExitCode, result.Output)
	}
	if strings.TrimSpace(result.Output) != dir {
		t.Fatalf("pwd=%q want %q", result.Output, dir)
	}
}

func TestIntegrationSubdirConfinedWithLandlock(t *testing.T) {
	ws := t.TempDir()
	nested := filepath.Join(ws, "pkg", "sub")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "ok.txt"), []byte("inside-sub"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(ws, "escape")); err != nil {
		t.Fatal(err)
	}

	spec := baseSpec(t)
	spec.WorkingDir = ws
	spec.Subdir = "pkg/sub"
	spec.ReadWritePaths = []string{ws}
	res, err := Run(t.Context(), &spec, "sh", "-c", "test -f ok.txt && pwd")
	if err != nil {
		t.Fatalf("Run subdir: %v", err)
	}
	if res.ExitCode != 0 || strings.TrimSpace(res.Output) != nested {
		t.Fatalf("subdir result = %+v, want exit 0 pwd=%q", res, nested)
	}

	denyRead, err := Run(t.Context(), &spec, "cat", filepath.Join(outside, "secret.txt"))
	if err != nil {
		t.Fatalf("Run outside read: %v", err)
	}
	if denyRead.ExitCode == 0 {
		t.Fatalf("landlock failed to block outside read from subdir: %+v", denyRead)
	}

	symSpec := baseSpec(t)
	symSpec.WorkingDir = ws
	symSpec.Subdir = "escape"
	symSpec.ReadWritePaths = []string{ws}
	if _, err := Run(t.Context(), &symSpec, "pwd"); !fault.HasCode(err, ErrorCodeSandboxInitFailed) {
		t.Fatalf("symlink subdir err = %v, want sandbox_init_failed", err)
	}
}

func TestIntegrationKillsWholeProcessGroupOnTimeout(t *testing.T) {
	spec := baseSpec(t)
	spec.Limits.Timeout = 400 * time.Millisecond
	result, err := Run(context.Background(), &spec, "sh", "-c", "sleep 60 & sleep 60")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !result.Terminated {
		t.Fatalf("Terminated=false (exit=%d)", result.ExitCode)
	}
}

func TestIntegrationCancelKillsProcessGroup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	spec := baseSpec(t)
	spec.Limits.Timeout = 30 * time.Second
	done := make(chan struct{})
	go func() {
		defer close(done)
		result, err := Run(ctx, &spec, "sleep", "60")
		if err != nil {
			t.Errorf("Run: %v", err)
		}
		if !result.Terminated {
			t.Errorf("Terminated=false")
		}
	}()
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

func TestIntegrationOutputCapped(t *testing.T) {
	spec := baseSpec(t)
	spec.Limits.MaxOutputBytes = 16
	result, err := Run(context.Background(), &spec, "sh", "-c", "printf '0123456789abcdefGHIJKLMNOP'")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !result.Truncated || len(result.Output) != 16 {
		t.Fatalf("Truncated=%v len=%d", result.Truncated, len(result.Output))
	}
}

func TestIntegrationLandlockDeniesEscape(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret")
	if err := os.WriteFile(secret, []byte("treasure"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	spec := baseSpec(t)
	result, _ := Run(context.Background(), &spec, "cat", secret)
	if strings.Contains(result.Output, "treasure") {
		t.Fatalf("Landlock escape: child read outside-declared file (%+v)", result)
	}
	if result.ExitCode == 0 {
		t.Fatalf("Landlock escape: cat succeeded outside declared roots")
	}
}

func TestIntegrationRlimitFileBytes(t *testing.T) {
	spec := baseSpec(t)
	spec.Limits.FileBytes = 16
	result, err := Run(context.Background(), &spec, "sh", "-c", "yes | head -c 4096 > big")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.ExitCode == 0 {
		t.Fatalf("rlimit FSIZE not enforced: child wrote past the bound (%+v)", result)
	}
}

func TestIntegrationInitFailureDeterministic(t *testing.T) {
	spec := baseSpec(t)
	spec.ReadOnlyPaths = []string{"/nonexistent-sandbox-probe-path"}
	before := runtime.NumGoroutine()
	for range 5 {
		_, err := Run(context.Background(), &spec, "true")
		if !fault.HasCode(err, ErrorCodeSandboxInitFailed) {
			t.Fatalf("Run = %v, want sandbox_init_failed", err)
		}
	}
	time.Sleep(100 * time.Millisecond)
	if got := runtime.NumGoroutine(); got > before+1 {
		t.Fatalf("goroutine leak: before=%d after=%d", before, got)
	}
}

func TestIntegrationLandlockDeniesSymlinkEscape(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret")
	if err := os.WriteFile(secret, []byte("treasure"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	dir := t.TempDir()
	if err := os.Symlink(secret, filepath.Join(dir, "link")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	spec := baseSpec(t)
	spec.WorkingDir = dir
	result, _ := Run(context.Background(), &spec, "cat", filepath.Join(dir, "link"))
	if strings.Contains(result.Output, "treasure") {
		t.Fatalf("symlink escape: child read outside file via link (%+v)", result)
	}
	if result.ExitCode == 0 {
		t.Fatalf("symlink escape: cat succeeded outside declared roots")
	}
}

func TestIntegrationRlimitCPUTime(t *testing.T) {
	spec := baseSpec(t)
	spec.Limits.CPUTime = 1 * time.Second
	result, err := Run(context.Background(), &spec, "sh", "-c", "while :; do :; done")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.ExitCode == 0 && !result.Terminated {
		t.Fatalf("rlimit CPU not enforced: child ran past the bound (%+v)", result)
	}
}

func TestIntegrationCgroupMemory(t *testing.T) {
	if _, err := hostCgroups().available(); err != nil {
		t.Skipf("cgroup controllers not delegated on this host: %v", err)
	}
	spec := baseSpec(t)
	spec.Limits.MemoryBytes = 4 << 20
	result, err := Run(context.Background(), &spec, "sh", "-c", "x=$(seq 3000000); echo ${#x}")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.ExitCode == 0 && !result.Terminated {
		t.Fatalf("cgroup memory not enforced: child allocated past the bound (%+v)", result)
	}
}

func TestIntegrationNetworkDenied(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available for the network-attempt fixture")
	}
	spec := baseSpec(t)
	result, _ := Run(context.Background(), &spec, "bash", "-c", "echo > /dev/tcp/203.0.113.1/1")
	if result.ExitCode == 0 {
		t.Fatalf("network not denied: child opened an external connection (%+v)", result)
	}
}

func TestIntegrationRlimitOpenFiles(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available for the open-files fixture")
	}
	spec := baseSpec(t)
	spec.Limits.MaxOpenFiles = 9
	result, _ := Run(context.Background(), &spec, "bash", "-c", "for i in {1..100}; do exec {fd}>f; done")
	if result.ExitCode == 0 {
		t.Fatalf("rlimit NOFILE not enforced: child opened past the bound (%+v)", result)
	}
}

func TestIntegrationCgroupPids(t *testing.T) {
	if _, err := hostCgroups().available(); err != nil {
		t.Skipf("cgroup controllers not delegated on this host: %v", err)
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available for the PID-exhaustion fixture")
	}
	spec := baseSpec(t)
	spec.Limits.MaxProcesses = 8
	spec.Limits.MaxOutputBytes = 1 << 20
	result, _ := Run(context.Background(), &spec, "bash", "-c", "for i in $(seq 1 200); do : & done; wait")
	if !strings.Contains(result.Output, "Resource temporarily unavailable") && result.ExitCode == 0 {
		t.Fatalf("cgroup pids not enforced: child forked past the bound (%+v)", result)
	}
}

func TestIntegrationFDNoLeak(t *testing.T) {
	tmp := t.TempDir()
	secretPath := filepath.Join(tmp, "secret")
	if err := os.WriteFile(secretPath, []byte("fd-canary-SECRET"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	fd, err := syscall.Open(secretPath, syscall.O_RDONLY, 0)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = syscall.Close(fd) }()
	const target = 9
	if err := syscall.Dup3(fd, target, 0); err != nil {
		t.Fatalf("dup3: %v", err)
	}
	_ = syscall.Close(fd)
	defer func() { _ = syscall.Close(target) }()
	spec := baseSpec(t)
	result, err := Run(context.Background(), &spec, "sh", "-c", fmt.Sprintf("cat <&%d", target))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.Contains(result.Output, "fd-canary-SECRET") {
		t.Fatalf("fd leaked secret into child:\n%s", result.Output)
	}
}

func TestIntegrationElevatedRunApproved(t *testing.T) {
	req := testRequest(t)
	req.Executable = "printf"
	req.Arguments = []string{"approved-run"}
	req.Limits.MemoryBytes = 0
	grant := mintTestGrant(t, "v1", time.Minute, req)
	registry := NewRegistry("v1", nil)
	if err := registry.Register(context.Background(), &grant, req); err != nil {
		t.Fatalf("Register: %v", err)
	}
	req.ApprovalGrantID = grant.GrantID
	result, err := registry.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if result.ExitCode != 0 || !strings.Contains(result.Output, "approved-run") {
		t.Fatalf("result=%+v", result)
	}
}

func TestIntegrationElevatedRunRejectsMutation(t *testing.T) {
	req := testRequest(t)
	req.Executable = "printf"
	req.Arguments = []string{"approved-run"}
	grant := mintTestGrant(t, "v1", time.Minute, req)
	registry := NewRegistry("v1", nil)
	if err := registry.Register(context.Background(), &grant, req); err != nil {
		t.Fatalf("Register: %v", err)
	}
	mutated := cloneRequest(req)
	mutated.ApprovalGrantID = grant.GrantID
	mutated.Arguments = []string{"tampered"}
	_, err := registry.Execute(context.Background(), mutated)
	if !fault.HasCode(err, ErrorCodeApprovalInvalid) {
		t.Fatalf("Execute mutated = %v, want approval_invalid", err)
	}
}

func TestIntegrationCancelNoLeak(t *testing.T) {
	goroutinesBefore := runtime.NumGoroutine()
	fdsBefore := countOpenFDs(t)
	cgroupBefore := countAuraCgroups(t)

	for range 5 {
		ctx, cancel := context.WithCancel(context.Background())
		spec := baseSpec(t)
		spec.Limits.Timeout = 30 * time.Second
		go func() {
			_, _ = Run(ctx, &spec, "sleep", "300")
		}()
		time.Sleep(150 * time.Millisecond)
		cancel()
	}
	time.Sleep(500 * time.Millisecond)

	if got := runtime.NumGoroutine(); got > goroutinesBefore+2 {
		t.Errorf("goroutine leak: before=%d after=%d", goroutinesBefore, got)
	}
	if got := countOpenFDs(t); got > fdsBefore+2 {
		t.Errorf("fd leak: before=%d after=%d", fdsBefore, got)
	}
	if got := countAuraCgroups(t); got > cgroupBefore {
		t.Errorf("cgroup leak: before=%d after=%d", cgroupBefore, got)
	}
	if orphans := countSleepOrphans(t.Context()); orphans != 0 {
		t.Errorf("orphan sleep processes: %d", orphans)
	}
}

func countSleepOrphans(ctx context.Context) int {
	out, err := exec.CommandContext(ctx, "pgrep", "-c", "-f", "sleep 300").Output()
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return 0
	}
	return n
}

func runBaseProbeReply(t *testing.T, spec *Spec, args ...string) probeReply {
	t.Helper()
	result, err := Run(t.Context(), spec, probeBinary(t), args...)
	if err != nil {
		t.Fatalf("Run probe %v: %v", args, err)
	}
	if result.Signal != 0 || result.ExitCode != 0 {
		t.Fatalf("probe %v exited with code=%d signal=%d output=%q", args, result.ExitCode, result.Signal, result.Output)
	}
	var out probeReply
	if err := json.Unmarshal([]byte(result.Output), &out); err != nil {
		t.Fatalf("decode probe reply %q: %v", result.Output, err)
	}
	return out
}

func requireFileContent(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(data) != want {
		t.Fatalf("content of %s = %q, want %q", path, string(data), want)
	}
}

func requireNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected %s not to exist: %v", path, err)
	}
}

func requireLandlockDeniedErrno(t *testing.T, label string, errno int) {
	t.Helper()
	got := syscall.Errno(errno)
	if got != syscall.EACCES && got != syscall.EXDEV {
		t.Fatalf("%s: errno = %v (%d), want EACCES or EXDEV", label, got, errno)
	}
}

func TestIntegrationBaseFileSyscallsSucceedInWorkspace(t *testing.T) {
	spec := baseSpec(t)
	spec.ReadOnlyPaths = []string{probeBinary(t)}
	dir := spec.WorkingDir

	createCmd := "mkdir sub && mkdir -p deep/nested && printf a > deep/nested/a.txt && printf c > deep/nested/c.txt && printf one > exch1.txt && printf two > exch2.txt"
	result, err := Run(t.Context(), &spec, "sh", "-c", createCmd)
	if err != nil {
		t.Fatalf("create in workspace: %v", err)
	}
	if result.ExitCode != 0 || result.Signal != 0 {
		t.Fatalf("create in workspace: exit=%d signal=%d out=%q", result.ExitCode, result.Signal, result.Output)
	}

	moveCmd := "mv deep/nested/a.txt deep/nested/b.txt && mv -f deep/nested/b.txt deep/nested/c.txt"
	result, err = Run(t.Context(), &spec, "sh", "-c", moveCmd)
	if err != nil {
		t.Fatalf("same-dir mv: %v", err)
	}
	if result.ExitCode != 0 || result.Signal != 0 {
		t.Fatalf("same-dir mv: exit=%d signal=%d out=%q", result.ExitCode, result.Signal, result.Output)
	}
	requireNotExist(t, filepath.Join(dir, "deep", "nested", "a.txt"))
	requireNotExist(t, filepath.Join(dir, "deep", "nested", "b.txt"))
	requireFileContent(t, filepath.Join(dir, "deep", "nested", "c.txt"), "a")

	exchReply := runBaseProbeReply(t, &spec, "rename-exchange", filepath.Join(dir, "exch1.txt"), filepath.Join(dir, "exch2.txt"))
	if exchReply.Errno != 0 {
		t.Fatalf("rename-exchange in workspace: %+v", exchReply)
	}
	requireFileContent(t, filepath.Join(dir, "exch1.txt"), "two")
	requireFileContent(t, filepath.Join(dir, "exch2.txt"), "one")

	abi, err := landlockABI()
	if err != nil {
		t.Fatalf("landlockABI: %v", err)
	}
	crossSrc := filepath.Join(dir, "deep", "nested", "c.txt")
	crossDst := filepath.Join(dir, "sub", "moved.txt")
	crossReply := runBaseProbeReply(t, &spec, "rename", crossSrc, crossDst)
	if abi >= 2 {
		if crossReply.Errno != 0 {
			t.Fatalf("cross-dir rename on ABI %d: %+v", abi, crossReply)
		}
		requireFileContent(t, crossDst, "a")
		requireNotExist(t, crossSrc)
	} else {
		if syscall.Errno(crossReply.Errno) != syscall.EXDEV {
			t.Fatalf("cross-dir rename on ABI %d = %+v, want EXDEV", abi, crossReply)
		}
		requireFileContent(t, crossSrc, "a")
		requireNotExist(t, crossDst)
	}

	cleanupCmd := "rm sub/moved.txt && rmdir sub && rm -rf deep"
	if abi < 2 {
		cleanupCmd = "rm deep/nested/c.txt && rmdir sub && rm -rf deep"
	}
	result, err = Run(t.Context(), &spec, "sh", "-c", cleanupCmd)
	if err != nil {
		t.Fatalf("cleanup in workspace: %v", err)
	}
	if result.ExitCode != 0 || result.Signal != 0 {
		t.Fatalf("cleanup in workspace: exit=%d signal=%d out=%q", result.ExitCode, result.Signal, result.Output)
	}
	requireNotExist(t, filepath.Join(dir, "sub"))
	requireNotExist(t, filepath.Join(dir, "deep"))
}

func TestIntegrationBaseFileSyscallsDeniedOutsideWorkspace(t *testing.T) {
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "keep.txt")
	outsideDir := filepath.Join(outside, "keepdir")
	if err := os.WriteFile(outsideFile, []byte("outside-keep"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	if err := os.Mkdir(outsideDir, 0o700); err != nil {
		t.Fatalf("mkdir outside dir: %v", err)
	}

	ro := t.TempDir()
	roFile := filepath.Join(ro, "ro.txt")
	roDir := filepath.Join(ro, "rodir")
	if err := os.WriteFile(roFile, []byte("ro-keep"), 0o600); err != nil {
		t.Fatalf("write ro file: %v", err)
	}
	if err := os.Mkdir(roDir, 0o700); err != nil {
		t.Fatalf("mkdir ro dir: %v", err)
	}

	spec := baseSpec(t)
	spec.ReadOnlyPaths = []string{ro, probeBinary(t)}
	insideFile := filepath.Join(spec.WorkingDir, "inside.txt")
	if err := os.WriteFile(insideFile, []byte("inside-keep"), 0o600); err != nil {
		t.Fatalf("write inside file: %v", err)
	}

	deniedCommands := []struct {
		name string
		bin  string
		args []string
	}{
		{"mkdir outside", "mkdir", []string{filepath.Join(outside, "denied")}},
		{"mkdir ro", "mkdir", []string{filepath.Join(ro, "denied")}},
		{"rm outside", "rm", []string{outsideFile}},
		{"rm ro", "rm", []string{roFile}},
		{"rmdir outside", "rmdir", []string{outsideDir}},
		{"rmdir ro", "rmdir", []string{roDir}},
		{"rmdir workspace root", "rmdir", []string{spec.WorkingDir}},
	}
	for _, tc := range deniedCommands {
		t.Run(tc.name, func(t *testing.T) {
			result, err := Run(t.Context(), &spec, tc.bin, tc.args...)
			if err != nil {
				t.Fatalf("Run %s: %v", tc.name, err)
			}
			if result.ExitCode == 0 || result.Signal != 0 {
				t.Fatalf("%s: exit=%d signal=%d out=%q, want non-zero exit without signal", tc.name, result.ExitCode, result.Signal, result.Output)
			}
		})
	}

	requireNotExist(t, filepath.Join(outside, "denied"))
	requireNotExist(t, filepath.Join(ro, "denied"))
	requireFileContent(t, outsideFile, "outside-keep")
	requireFileContent(t, roFile, "ro-keep")
	if _, err := os.Stat(outsideDir); err != nil {
		t.Fatalf("outsideDir removed: %v", err)
	}
	if _, err := os.Stat(roDir); err != nil {
		t.Fatalf("roDir removed: %v", err)
	}
	if _, err := os.Stat(spec.WorkingDir); err != nil {
		t.Fatalf("WorkingDir removed: %v", err)
	}

	forbiddenRenames := []struct {
		name string
		src  string
		dst  string
	}{
		{"within outside", outsideFile, filepath.Join(outside, "moved.txt")},
		{"within ro", roFile, filepath.Join(ro, "moved.txt")},
		{"inside to outside", insideFile, filepath.Join(outside, "from-inside.txt")},
		{"outside to inside", outsideFile, filepath.Join(spec.WorkingDir, "from-outside.txt")},
		{"ro to inside", roFile, filepath.Join(spec.WorkingDir, "from-ro.txt")},
	}
	for _, tc := range forbiddenRenames {
		t.Run("rename "+tc.name, func(t *testing.T) {
			reply := runBaseProbeReply(t, &spec, "rename", tc.src, tc.dst)
			requireLandlockDeniedErrno(t, tc.name, reply.Errno)
			requireNotExist(t, tc.dst)
		})
	}
	requireFileContent(t, insideFile, "inside-keep")
	requireFileContent(t, outsideFile, "outside-keep")
	requireFileContent(t, roFile, "ro-keep")

	forbiddenExchanges := []struct {
		name string
		a    string
		b    string
	}{
		{"inside and outside", insideFile, outsideFile},
		{"inside and ro", insideFile, roFile},
	}
	for _, tc := range forbiddenExchanges {
		t.Run("rename-exchange "+tc.name, func(t *testing.T) {
			reply := runBaseProbeReply(t, &spec, "rename-exchange", tc.a, tc.b)
			requireLandlockDeniedErrno(t, tc.name, reply.Errno)
		})
	}
	requireFileContent(t, insideFile, "inside-keep")
	requireFileContent(t, outsideFile, "outside-keep")
	requireFileContent(t, roFile, "ro-keep")
}

func TestIntegrationBaseDeniedLinkAndWhiteoutSyscallsKillWithSIGSYS(t *testing.T) {
	spec := baseSpec(t)
	spec.ReadOnlyPaths = []string{probeBinary(t)}
	target := filepath.Join(spec.WorkingDir, "target.txt")
	if err := os.WriteFile(target, []byte("target"), 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}

	cases := []struct {
		name    string
		bin     string
		args    []string
		created string
	}{
		{"ln -s", "ln", []string{"-s", target, filepath.Join(spec.WorkingDir, "sym-ln")}, filepath.Join(spec.WorkingDir, "sym-ln")},
		{"ln", "ln", []string{target, filepath.Join(spec.WorkingDir, "hard-ln")}, filepath.Join(spec.WorkingDir, "hard-ln")},
		{"probe symlink", probeBinary(t), []string{"symlink", target, filepath.Join(spec.WorkingDir, "sym-probe")}, filepath.Join(spec.WorkingDir, "sym-probe")},
		{"probe link", probeBinary(t), []string{"link", target, filepath.Join(spec.WorkingDir, "hard-probe")}, filepath.Join(spec.WorkingDir, "hard-probe")},
		{"probe rename-whiteout", probeBinary(t), []string{"rename-whiteout", target, filepath.Join(spec.WorkingDir, "whiteout-probe")}, filepath.Join(spec.WorkingDir, "whiteout-probe")},
		{"probe socket", probeBinary(t), []string{"socket"}, ""},
		{"probe kill", probeBinary(t), []string{"kill", "1"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := Run(t.Context(), &spec, tc.bin, tc.args...)
			if err != nil {
				t.Fatalf("Run %s: %v", tc.name, err)
			}
			if result.Signal != int(syscall.SIGSYS) || result.ExitCode != -1 {
				t.Fatalf("%s: exit=%d signal=%d out=%q, want exit=-1 signal=SIGSYS", tc.name, result.ExitCode, result.Signal, result.Output)
			}
			if tc.created != "" {
				requireNotExist(t, tc.created)
			}
		})
	}
	requireFileContent(t, target, "target")
}

func TestIntegrationExecFailureReportsKernelErrno(t *testing.T) {
	t.Run("slash path ENOENT returns sandbox_init_failed with errno", func(t *testing.T) {
		spec := baseSpec(t)
		_, err := Run(t.Context(), &spec, "/nonexistent/aura-missing-bin")
		if !fault.HasCode(err, ErrorCodeSandboxInitFailed) {
			t.Fatalf("err = %v, want %s", err, ErrorCodeSandboxInitFailed)
		}
		if !strings.Contains(err.Error(), "/nonexistent/aura-missing-bin") || !strings.Contains(err.Error(), "no such file or directory") {
			t.Fatalf("err = %q, want command path and ENOENT text", err.Error())
		}
	})

	t.Run("non-executable file EACCES returns sandbox_init_failed with errno", func(t *testing.T) {
		spec := baseSpec(t)
		nonExec := filepath.Join(spec.WorkingDir, "not-exec")
		if err := os.WriteFile(nonExec, []byte("#!/bin/sh\necho hi\n"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		_, err := Run(t.Context(), &spec, nonExec)
		if !fault.HasCode(err, ErrorCodeSandboxInitFailed) {
			t.Fatalf("err = %v, want %s", err, ErrorCodeSandboxInitFailed)
		}
		if !strings.Contains(err.Error(), nonExec) || !strings.Contains(err.Error(), "permission denied") {
			t.Fatalf("err = %q, want command path and EACCES text", err.Error())
		}
	})

	t.Run("bare missing command returns sandbox_unavailable before spawn", func(t *testing.T) {
		spec := baseSpec(t)
		_, err := Run(t.Context(), &spec, "definitely-missing-aura-cmd")
		if !fault.HasCode(err, ErrorCodeSandboxUnavailable) {
			t.Fatalf("err = %v, want %s", err, ErrorCodeSandboxUnavailable)
		}
	})

	t.Run("successful exec closes fd 4 cleanly", func(t *testing.T) {
		spec := baseSpec(t)
		res, err := Run(t.Context(), &spec, "/bin/sh", "-c", "test ! -e /proc/$$/fd/4")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if res.ExitCode != 0 {
			t.Fatalf("fd 4 leaked into exec'd child: exit=%d stderr=%q", res.ExitCode, res.Stderr)
		}
	})
}
