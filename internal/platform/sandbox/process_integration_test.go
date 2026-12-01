//go:build linux && integration

package sandbox

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestStartProcessStreamsAndStopsCleanly(t *testing.T) {
	ws := t.TempDir()
	sub := filepath.Join(ws, "work")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}
	var stdout, stderr syncBuffer
	spec := &Spec{
		WorkingDir: ws,
		Subdir:     "work",
		Limits: Limits{
			Timeout:         15 * time.Second,
			MemoryBytes:     128 << 20,
			MaxProcesses:    32,
			NoProcessRlimit: true,
			MaxOpenFiles:    256,
			FileBytes:       8 << 20,
		},
	}
	proc, err := StartProcess(t.Context(), spec, ProcessOptions{
		Stdout: &stdout,
		Stderr: &stderr,
	}, "/bin/sh", "-c", "pwd; echo err-line >&2; sleep 30")
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(stdout.String(), "/work") && strings.Contains(stderr.String(), "err-line") {
			break
		}
		select {
		case <-proc.Done():
			t.Fatalf("process exited early: %+v", proc.Wait())
		case <-time.After(20 * time.Millisecond):
		}
	}
	if !strings.Contains(stdout.String(), "/work") || !strings.Contains(stderr.String(), "err-line") {
		t.Fatalf("expected live streaming stdout/stderr; stdout=%q stderr=%q", stdout.String(), stderr.String())
	}

	res := proc.Stop(t.Context(), 500*time.Millisecond)
	if !res.Terminated {
		t.Fatalf("Stop result = %+v, want Terminated=true", res)
	}
	if _, err := StartProcess(t.Context(), spec, ProcessOptions{}, "/nonexistent-binary-for-test"); !fault.HasCode(err, ErrorCodeSandboxUnavailable) && !fault.HasCode(err, ErrorCodeSandboxInitFailed) {
		t.Fatalf("missing binary err = %v, want sandbox error", err)
	}
}

func TestStartProcessContextDeadlineAndCancel(t *testing.T) {
	ws := t.TempDir()
	spec := &Spec{
		WorkingDir: ws,
		Limits: Limits{
			Timeout:         15 * time.Second,
			MemoryBytes:     128 << 20,
			MaxProcesses:    32,
			NoProcessRlimit: true,
			MaxOpenFiles:    256,
			FileBytes:       8 << 20,
		},
	}

	deadlineCtx, cancelDeadline := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancelDeadline()
	proc, err := StartProcess(deadlineCtx, spec, ProcessOptions{}, "/bin/sleep", "10")
	if err != nil {
		t.Fatalf("StartProcess deadline: %v", err)
	}
	res := proc.Wait()
	if !res.Terminated || !res.TimedOut {
		t.Fatalf("deadline result = %+v, want Terminated=true TimedOut=true", res)
	}

	cancelCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var stdout syncBuffer
	proc, err = StartProcess(cancelCtx, spec, ProcessOptions{Stdout: &stdout}, "/bin/sh", "-c", "echo ready; sleep 30")
	if err != nil {
		t.Fatalf("StartProcess cancel: %v", err)
	}
	waitLimit := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitLimit) {
		if strings.Contains(stdout.String(), "ready") {
			break
		}
		select {
		case <-proc.Done():
			t.Fatalf("cancel process exited early: %+v", proc.Wait())
		case <-time.After(20 * time.Millisecond):
		}
	}
	if !strings.Contains(stdout.String(), "ready") {
		t.Fatalf("expected ready marker; stdout=%q", stdout.String())
	}
	cancel()
	res = proc.Wait()
	if !res.Terminated || res.TimedOut {
		t.Fatalf("cancel result = %+v, want Terminated=true TimedOut=false", res)
	}
}
