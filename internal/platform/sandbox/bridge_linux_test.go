//go:build linux && integration

package sandbox

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func bridgeTestRuntimeRoots() []string {
	var roots []string
	for _, dir := range []string{"/usr", "/bin", "/lib", "/lib64", "/sbin"} {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			roots = append(roots, dir)
		}
	}
	return roots
}

func bridgeTestSpec(scratch string, ro []string, timeout time.Duration) *Spec {
	return &Spec{
		Profile:       ProfileInterpreter,
		WorkingDir:    scratch,
		ReadOnlyPaths: append(append([]string(nil), ro...), bridgeTestRuntimeRoots()...),
		AllowEnv:      []string{"PATH=/usr/bin:/bin", "HOME=" + scratch, "TMPDIR=" + scratch},
		AllowNetwork:  false,
		Limits: Limits{
			MemoryBytes:     256 << 20,
			CPUTime:         max(time.Second, timeout),
			MaxOutputBytes:  16 << 10,
			MaxOpenFiles:    128,
			MaxProcesses:    16,
			MaxCoreSize:     0,
			FileBytes:       8 << 20,
			Timeout:         timeout,
			NoProcessRlimit: true,
			RunDirBytes:     16 << 20,
		},
	}
}

func delegatedBridgeCgroups(t *testing.T) *cgroupHost {
	t.Helper()
	host, _ := newFixture(t, fixtureOwn, map[string]string{
		fixtureOwn + "/cgroup.controllers":     "cpu memory pids",
		fixtureOwn + "/cgroup.subtree_control": "memory pids",
	})
	return host
}

func TestStartBridgeEchoAndConfinement(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Fatalf("python3 not found: %v", err)
	}
	scratch := t.TempDir()
	secretDir := t.TempDir()
	secretFile := filepath.Join(secretDir, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("top-secret"), 0o600); err != nil {
		t.Fatalf("write secret file: %v", err)
	}
	var stderrBuf bytes.Buffer
	spec := bridgeTestSpec(scratch, nil, 15*time.Second)

	bridge, err := startBridgeWithCgroups(t.Context(), delegatedBridgeCgroups(t), spec, BridgeOptions{Stderr: &stderrBuf}, py, "-I", "-B", "-c", `
import json, socket, sys
for line in sys.stdin:
    req = json.loads(line)
    if req["op"] == "echo":
        print(json.dumps({"echo": req["v"]}), flush=True)
    elif req["op"] == "net":
        try:
            s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
            s.close()
            print(json.dumps({"net": "allowed"}), flush=True)
        except OSError as e:
            print(json.dumps({"net": "denied", "errno": e.errno}), flush=True)
    elif req["op"] == "read_outside":
        try:
            open(req["path"]).read()
            print(json.dumps({"read": "allowed"}), flush=True)
        except OSError as e:
            print(json.dumps({"read": "denied", "errno": e.errno}), flush=True)
    elif req["op"] == "quit":
        print("stderr-note", file=sys.stderr, flush=True)
        break
`)
	if err != nil {
		t.Fatalf("StartBridge: %v", err)
	}
	defer func() {
		_ = bridge.Stdout().Close()
		bridge.Stop(t.Context(), time.Second)
	}()

	reader := bufio.NewReader(bridge.Stdout())
	call := func(req string) string {
		t.Helper()
		if _, err := bridge.Stdin().Write([]byte(req + "\n")); err != nil {
			t.Fatalf("write stdin: %v", err)
		}
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read stdout: %v", err)
		}
		return strings.TrimSpace(line)
	}

	if got := call(`{"op":"echo","v":"hello"}`); got != `{"echo": "hello"}` {
		t.Fatalf("echo = %q", got)
	}
	if got := call(`{"op":"net"}`); !strings.Contains(got, `"denied"`) {
		t.Fatalf("network probe = %q, want denied", got)
	}
	if got := call(`{"op":"read_outside","path":"` + secretFile + `"}`); !strings.Contains(got, `"denied"`) {
		t.Fatalf("outside read = %q, want denied", got)
	}
	if _, err := bridge.Stdin().Write([]byte("{\"op\":\"quit\"}\n")); err != nil {
		t.Fatalf("write quit: %v", err)
	}
	_ = bridge.Stdin().Close()
	res := bridge.Wait()
	if res.ExitCode != 0 || res.Terminated {
		t.Fatalf("Wait() = %+v, want clean exit 0", res)
	}
	if !strings.Contains(stderrBuf.String(), "stderr-note") {
		t.Errorf("stderr = %q, want stderr-note", stderrBuf.String())
	}
}

func TestStartBridgeStopAndBadCommand(t *testing.T) {
	scratch := t.TempDir()
	spec := bridgeTestSpec(scratch, nil, 15*time.Second)
	cgroups := delegatedBridgeCgroups(t)

	badSpec := bridgeTestSpec(scratch, nil, 15*time.Second)
	badSpec.Subdir = "nonexistent-subdir"
	if _, err := startBridgeWithCgroups(t.Context(), cgroups, badSpec, BridgeOptions{}, "/bin/true"); !fault.HasCode(err, ErrorCodeSandboxInitFailed) {
		t.Fatalf("bad subdir error = %v, want %q", err, ErrorCodeSandboxInitFailed)
	}

	py, err := exec.LookPath("python3")
	if err != nil {
		t.Fatalf("python3 not found: %v", err)
	}
	bridge, err := startBridgeWithCgroups(t.Context(), cgroups, spec, BridgeOptions{}, py, "-I", "-B", "-c", `
import time
print("ready", flush=True)
time.sleep(60)
`)
	if err != nil {
		t.Fatalf("StartBridge(sleep): %v", err)
	}
	defer func() { _ = bridge.Stdout().Close() }()
	reader := bufio.NewReader(bridge.Stdout())
	if line, err := reader.ReadString('\n'); err != nil || strings.TrimSpace(line) != "ready" {
		t.Fatalf("read ready = %q, %v", line, err)
	}
	res := bridge.Stop(t.Context(), 100*time.Millisecond)
	if !res.Terminated {
		t.Fatalf("Stop() result = %+v, want Terminated=true", res)
	}
}

func TestRunContextDeadlineSetsTimedOut(t *testing.T) {
	scratch := t.TempDir()
	cgroups := delegatedBridgeCgroups(t)
	spec := bridgeTestSpec(scratch, nil, 15*time.Second)

	deadlineCtx, cancelDeadline := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancelDeadline()
	res, err := runWithCgroups(deadlineCtx, cgroups, spec, "/bin/sleep", "10")
	if err != nil {
		t.Fatalf("runWithCgroups deadline: %v", err)
	}
	if !res.Terminated || !res.TimedOut {
		t.Fatalf("deadline result = %+v, want Terminated=true TimedOut=true", res)
	}

	cancelCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Fatalf("python3 not found: %v", err)
	}
	bridge, err := startBridgeWithCgroups(cancelCtx, cgroups, spec, BridgeOptions{}, py, "-I", "-B", "-c", `
import time
print("ready", flush=True)
time.sleep(60)
`)
	if err != nil {
		t.Fatalf("startBridgeWithCgroups cancel: %v", err)
	}
	defer func() { _ = bridge.Stdout().Close() }()
	reader := bufio.NewReader(bridge.Stdout())
	if line, err := reader.ReadString('\n'); err != nil || strings.TrimSpace(line) != "ready" {
		t.Fatalf("read ready = %q, %v", line, err)
	}
	cancel()
	res = bridge.Wait()
	if !res.Terminated || res.TimedOut {
		t.Fatalf("cancel result = %+v, want Terminated=true TimedOut=false", res)
	}
}
