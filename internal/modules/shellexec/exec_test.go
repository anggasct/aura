package shellexec

import (
	"context"
	"encoding/json"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func TestNewRejectsUnsafeOptions(t *testing.T) {
	cases := []Options{
		{Workspace: "relative", Timeout: time.Second, MaxStdoutBytes: 1, MaxStderrBytes: 1},
		{Workspace: t.TempDir(), MaxStdoutBytes: 1, MaxStderrBytes: 1},
		{Workspace: t.TempDir(), Timeout: time.Second, MaxStderrBytes: 1},
		{Workspace: t.TempDir(), Timeout: time.Second, MaxStdoutBytes: 1},
		{Workspace: t.TempDir(), Timeout: time.Second, MaxStdoutBytes: 1, MaxStderrBytes: 1, Environment: []string{"BAD-KEY=value"}},
	}
	for i := range cases {
		if _, err := NewAdapter(&cases[i]); err == nil {
			t.Errorf("NewAdapter(%+v) accepted invalid options", cases[i])
		}
	}
}

func TestAdapterRejectsRemoteCommandsBeforeSandbox(t *testing.T) {
	adapter, err := NewAdapter(&Options{Workspace: t.TempDir(), Timeout: time.Second, MaxStdoutBytes: 1024, MaxStderrBytes: 1024})
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	for _, raw := range []string{`{"command":["ssh","host"]}`, `{"command":["ssh host"],"shell":true}`} {
		request := &toolbroker.ToolRequest{
			ToolName:    "exec",
			ToolVersion: "v1",
			Arguments:   json.RawMessage(raw),
		}
		_, err = adapter(context.Background(), request, approval.Constraints{})
		if err == nil || !strings.Contains(err.Error(), "remote command execution is not allowed") {
			t.Errorf("remote command %s err = %v, want remote command rejection", raw, err)
		}
	}
}

func TestCapOutput(t *testing.T) {
	if got := capOutput("abcdef", 3); got != "abc" {
		t.Fatalf("capOutput = %q, want abc", got)
	}
	if got := capOutput("abc", 3); got != "abc" {
		t.Fatalf("capOutput preserved value = %q", got)
	}
}

func TestExecReportsSignalAndReason(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name           string
		sandboxResult  sandbox.Result
		wantClass      toolbroker.ResultClass
		wantSignal     int
		wantSignalName string
		wantReason     string
		wantOmitted    bool
	}{
		{
			name:           "seccomp sigsys",
			sandboxResult:  sandbox.Result{ExitCode: -1, Signal: int(syscall.SIGSYS)},
			wantClass:      toolbroker.ResultExecutionFailed,
			wantSignal:     int(syscall.SIGSYS),
			wantSignalName: "SIGSYS",
			wantReason:     "killed by sandbox seccomp policy (disallowed syscall)",
		},
		{
			name:           "sigkill terminated",
			sandboxResult:  sandbox.Result{ExitCode: -1, Signal: int(syscall.SIGKILL), Terminated: true},
			wantClass:      toolbroker.ResultDeadlineExceeded,
			wantSignal:     int(syscall.SIGKILL),
			wantSignalName: "SIGKILL",
			wantReason:     "killed after exceeding execution limit",
		},
		{
			name:           "sigkill non-terminated",
			sandboxResult:  sandbox.Result{ExitCode: -1, Signal: int(syscall.SIGKILL)},
			wantClass:      toolbroker.ResultExecutionFailed,
			wantSignal:     int(syscall.SIGKILL),
			wantSignalName: "SIGKILL",
			wantReason:     "killed by SIGKILL (memory or process limit)",
		},
		{
			name:           "sigxcpu",
			sandboxResult:  sandbox.Result{ExitCode: -1, Signal: int(syscall.SIGXCPU)},
			wantClass:      toolbroker.ResultExecutionFailed,
			wantSignal:     int(syscall.SIGXCPU),
			wantSignalName: "SIGXCPU",
			wantReason:     "killed after exceeding CPU time limit",
		},
		{
			name:           "sigxfsz",
			sandboxResult:  sandbox.Result{ExitCode: -1, Signal: int(syscall.SIGXFSZ)},
			wantClass:      toolbroker.ResultExecutionFailed,
			wantSignal:     int(syscall.SIGXFSZ),
			wantSignalName: "SIGXFSZ",
			wantReason:     "killed after exceeding file size limit",
		},
		{
			name:           "sigterm",
			sandboxResult:  sandbox.Result{ExitCode: -1, Signal: int(syscall.SIGTERM)},
			wantClass:      toolbroker.ResultExecutionFailed,
			wantSignal:     int(syscall.SIGTERM),
			wantSignalName: "SIGTERM",
			wantReason:     "killed by signal SIGTERM",
		},
		{
			name:           "unmapped signal fallback",
			sandboxResult:  sandbox.Result{ExitCode: -1, Signal: 99},
			wantClass:      toolbroker.ResultExecutionFailed,
			wantSignal:     99,
			wantSignalName: "SIG99",
			wantReason:     "killed by signal SIG99",
		},
		{
			name:          "normal exit omits signal fields",
			sandboxResult: sandbox.Result{Stdout: "ok", ExitCode: 0},
			wantClass:     toolbroker.ResultOK,
			wantOmitted:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			adapter, err := NewAdapter(&Options{
				Workspace:      t.TempDir(),
				Timeout:        time.Second,
				MaxStdoutBytes: 1024,
				MaxStderrBytes: 1024,
				runner: func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error) {
					return tc.sandboxResult, nil
				},
			})
			if err != nil {
				t.Fatalf("NewAdapter: %v", err)
			}
			got, err := adapter(t.Context(), &toolbroker.ToolRequest{
				ToolName:    "exec",
				ToolVersion: "v1",
				Arguments:   json.RawMessage(`{"command":["ls"]}`),
			}, approval.Constraints{})
			if err != nil {
				t.Fatalf("adapter: %v", err)
			}
			if got.Class != tc.wantClass {
				t.Fatalf("class = %s, want %s", got.Class, tc.wantClass)
			}
			var raw map[string]any
			if err := json.Unmarshal(got.Output, &raw); err != nil {
				t.Fatalf("unmarshal raw output: %v", err)
			}
			if tc.wantOmitted {
				for _, key := range []string{"signal", "signal_name", "reason"} {
					if _, present := raw[key]; present {
						t.Errorf("field %q unexpectedly present in %s", key, got.Output)
					}
				}
				return
			}
			var decoded result
			if err := json.Unmarshal(got.Output, &decoded); err != nil {
				t.Fatalf("unmarshal result: %v", err)
			}
			if decoded.Signal != tc.wantSignal || decoded.SignalName != tc.wantSignalName || decoded.Reason != tc.wantReason {
				t.Fatalf("got (%d, %q, %q), want (%d, %q, %q)", decoded.Signal, decoded.SignalName, decoded.Reason, tc.wantSignal, tc.wantSignalName, tc.wantReason)
			}
		})
	}
}
