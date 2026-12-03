//go:build unix

package sandbox

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"
)

type unconfinedSyncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *unconfinedSyncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *unconfinedSyncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestRunUnconfinedSubshellAndLimits(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AURA_SHOULD_NOT_LEAK", "canary-secret")
	res, err := RunUnconfined(t.Context(), &Spec{
		WorkingDir: dir,
		Limits: Limits{
			Timeout:        5 * time.Second,
			MaxOutputBytes: 4096,
		},
	}, "/bin/sh", "-c", "printf '%s|%s' \"$(echo unconfined-ok)\" \"$AURA_SHOULD_NOT_LEAK\"")
	if err != nil {
		t.Fatalf("RunUnconfined: %v", err)
	}
	if res.ExitCode != 0 || res.Stdout != "unconfined-ok|" {
		t.Fatalf("result = %+v, want exit 0 stdout unconfined-ok| (no inherited env leak)", res)
	}

	truncRes, err := RunUnconfined(t.Context(), &Spec{
		WorkingDir: dir,
		Limits: Limits{
			Timeout:        5 * time.Second,
			MaxOutputBytes: 5,
		},
	}, "/bin/sh", "-c", "printf '0123456789'")
	if err != nil {
		t.Fatalf("RunUnconfined(trunc): %v", err)
	}
	if !truncRes.StdoutTruncated || truncRes.Stdout != "01234" {
		t.Fatalf("truncRes = %+v, want truncated 01234", truncRes)
	}

	timeoutRes, err := RunUnconfined(t.Context(), &Spec{
		WorkingDir: dir,
		Limits: Limits{
			Timeout:        150 * time.Millisecond,
			MaxOutputBytes: 1024,
		},
	}, "/bin/sh", "-c", "sleep 10")
	if err != nil {
		t.Fatalf("RunUnconfined(timeout): %v", err)
	}
	if !timeoutRes.Terminated || !timeoutRes.TimedOut {
		t.Fatalf("timeoutRes = %+v, want Terminated & TimedOut", timeoutRes)
	}
}

func TestStartProcessUnconfinedStreamAndStop(t *testing.T) {
	dir := t.TempDir()
	var stdout, stderr unconfinedSyncBuffer
	proc, err := StartProcessUnconfined(t.Context(), &Spec{
		WorkingDir: dir,
		Limits: Limits{
			Timeout: 5 * time.Second,
		},
	}, ProcessOptions{Stdout: &stdout, Stderr: &stderr}, "/bin/sh", "-c", "echo ready; sleep 10")
	if err != nil {
		t.Fatalf("StartProcessUnconfined: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(stdout.String(), "ready") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	res := proc.Stop(t.Context(), 100*time.Millisecond)
	if !res.Terminated {
		t.Fatalf("Stop result = %+v, want Terminated", res)
	}
}
