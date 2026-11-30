//go:build linux

package sandbox

import (
	"bytes"
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestStartBridgeValidationAndCgroupFailClosed(t *testing.T) {
	var nilCtx context.Context
	if _, err := StartBridge(nilCtx, &Spec{}, BridgeOptions{}, "python3"); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("StartBridge(nilCtx) = %v, want %q", err, ErrorCodeInvalidArgument)
	}
	if _, err := StartBridge(t.Context(), nil, BridgeOptions{}, "python3"); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("StartBridge(nil) = %v, want %q", err, ErrorCodeInvalidArgument)
	}
	spec := &Spec{
		Profile:      ProfileInterpreter,
		WorkingDir:   t.TempDir(),
		AllowNetwork: true,
		Limits: Limits{
			MemoryBytes:     256 << 20,
			CPUTime:         time.Second,
			MaxOutputBytes:  16 << 10,
			MaxOpenFiles:    128,
			MaxProcesses:    16,
			FileBytes:       8 << 20,
			Timeout:         5 * time.Second,
			NoProcessRlimit: true,
			RunDirBytes:     16 << 20,
		},
	}
	host, _ := newFixture(t, fixtureOwn, undelegatedUnit(strconv.Itoa(fixturePID)))
	if _, err := startBridgeWithCgroups(t.Context(), host, spec, BridgeOptions{}, "python3"); !fault.HasCode(err, ErrorCodeSandboxUnavailable) {
		t.Fatalf("AllowNetwork = %v, want %q", err, ErrorCodeSandboxUnavailable)
	}
	spec.AllowNetwork = false
	if _, err := startBridgeWithCgroups(t.Context(), host, spec, BridgeOptions{}, "/bin/true"); !fault.HasCode(err, ErrorCodeSandboxInitFailed) {
		t.Fatalf("undelegated cgroup = %v, want %q", err, ErrorCodeSandboxInitFailed)
	}
}

func TestAwaitBridgeSetupAndTeeLimitedWriter(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	_ = w.Close()
	if err := awaitBridgeSetup(t.Context(), r, time.Second); err != nil {
		t.Fatalf("awaitBridgeSetup(clean EOF) = %v, want nil", err)
	}

	r2, w2, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	_, _ = w2.WriteString("exec failed: enoent\n")
	_ = w2.Close()
	if err := awaitBridgeSetup(t.Context(), r2, time.Second); !fault.HasCode(err, ErrorCodeSandboxInitFailed) || !strings.Contains(err.Error(), "enoent") {
		t.Fatalf("awaitBridgeSetup(err) = %v", err)
	}

	r3, w3, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer func() { _ = w3.Close() }()
	cancelCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := awaitBridgeSetup(cancelCtx, r3, time.Second); !fault.HasCode(err, ErrorCodeSandboxInitFailed) {
		t.Fatalf("awaitBridgeSetup(cancelled) = %v, want %q", err, ErrorCodeSandboxInitFailed)
	}

	var dst bytes.Buffer
	buf := &limitedBuffer{limit: 5}
	tw := &teeLimitedWriter{buf: buf, dst: &dst}
	_, _ = tw.Write([]byte("hello world"))
	if buf.String() != "hello" || dst.String() != "hello" || !buf.truncated {
		t.Fatalf("teeLimitedWriter = (%q, %q, truncated=%v)", buf.String(), dst.String(), buf.truncated)
	}
}
