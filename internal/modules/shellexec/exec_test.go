package shellexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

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
	if got, truncated := capOutput("abcdef", 3); got != "abc" || !truncated {
		t.Fatalf("capOutput = (%q, %v), want (abc, true)", got, truncated)
	}
	if got, truncated := capOutput("abc", 3); got != "abc" || truncated {
		t.Fatalf("capOutput = (%q, %v), want (abc, false)", got, truncated)
	}
	got, truncated := capOutput("aéé", 2)
	if !truncated || got != "a" || !utf8.ValidString(got) {
		t.Fatalf("capOutput UTF-8 = (%q, %v), want (a, true)", got, truncated)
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

func TestExecDiagnosticClassifierAndFlags(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		sandbox   sandbox.Result
		wantClass toolbroker.ResultClass
		wantCode  ErrorCode
		wantText  string
	}{
		{
			name:      "oom killed",
			sandbox:   sandbox.Result{ExitCode: -1, Signal: int(syscall.SIGKILL), OOMKilled: true, Stderr: "secret-stderr-marker"},
			wantClass: toolbroker.ResultExecutionFailed,
			wantCode:  ErrorCodeExecOOMKilled,
			wantText:  "killed by cgroup OOM killer (memory limit exceeded)",
		},
		{
			name:      "disk limited overrides terminated",
			sandbox:   sandbox.Result{ExitCode: -1, Signal: int(syscall.SIGKILL), Terminated: true, DiskLimited: true, Stderr: "secret-stderr-marker"},
			wantClass: toolbroker.ResultExecutionFailed,
			wantCode:  ErrorCodeExecDiskLimited,
			wantText:  "killed after exceeding workspace disk limit",
		},
		{
			name:      "file limited",
			sandbox:   sandbox.Result{ExitCode: -1, FileLimited: true},
			wantClass: toolbroker.ResultExecutionFailed,
			wantCode:  ErrorCodeExecFileLimited,
			wantText:  "killed after exceeding file size limit",
		},
		{
			name:      "pids limited",
			sandbox:   sandbox.Result{ExitCode: 1, PidsLimited: true},
			wantClass: toolbroker.ResultExecutionFailed,
			wantCode:  ErrorCodeExecPidsLimited,
			wantText:  "failed after exceeding process limit (cgroup pids.max)",
		},
		{
			name:      "timed out",
			sandbox:   sandbox.Result{ExitCode: -1, Signal: int(syscall.SIGKILL), Terminated: true, TimedOut: true},
			wantClass: toolbroker.ResultDeadlineExceeded,
			wantCode:  ErrorCodeExecTimedOut,
			wantText:  "killed after exceeding execution timeout",
		},
		{
			name:      "exit 127 command not found",
			sandbox:   sandbox.Result{ExitCode: 127},
			wantClass: toolbroker.ResultExecutionFailed,
			wantCode:  ErrorCodeExecCommandNotFound,
			wantText:  "command not found (exit code 127)",
		},
		{
			name:      "exit 126 not executable",
			sandbox:   sandbox.Result{ExitCode: 126},
			wantClass: toolbroker.ResultExecutionFailed,
			wantCode:  ErrorCodeExecNotExecutable,
			wantText:  "command could not be executed (exit code 126)",
		},
		{
			name:      "silent non-zero exit",
			sandbox:   sandbox.Result{ExitCode: 2},
			wantClass: toolbroker.ResultExecutionFailed,
			wantCode:  ErrorCodeExecNonZeroExit,
			wantText:  "command exited with status 2",
		},
		{
			name:      "abnormal negative exit without signal",
			sandbox:   sandbox.Result{ExitCode: -1},
			wantClass: toolbroker.ResultExecutionFailed,
			wantCode:  ErrorCodeExecAbnormalExit,
			wantText:  "command exited abnormally (exit code -1)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			adapter, err := NewAdapter(&Options{
				Workspace:      t.TempDir(),
				Timeout:        time.Second,
				MaxStdoutBytes: 8,
				MaxStderrBytes: 8,
				runner: func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error) {
					return tc.sandbox, nil
				},
			})
			if err != nil {
				t.Fatalf("NewAdapter: %v", err)
			}
			got, err := adapter(t.Context(), &toolbroker.ToolRequest{
				ToolName:    "exec",
				ToolVersion: "v1",
				Arguments:   json.RawMessage(`{"command":["run"]}`),
			}, approval.Constraints{})
			if err != nil {
				t.Fatalf("adapter: %v", err)
			}
			if got.Class != tc.wantClass || got.ErrorCode != string(tc.wantCode) || got.Diagnostic != tc.wantText {
				t.Fatalf("got (%s, %q, %q), want (%s, %q, %q)", got.Class, got.ErrorCode, got.Diagnostic, tc.wantClass, tc.wantCode, tc.wantText)
			}
			if strings.Contains(got.Diagnostic, "secret-stderr-marker") {
				t.Fatalf("Diagnostic leaked raw stderr: %q", got.Diagnostic)
			}
			var decoded result
			if err := json.Unmarshal(got.Output, &decoded); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if decoded.Reason != tc.wantText || decoded.OOMKilled != tc.sandbox.OOMKilled || decoded.DiskLimited != tc.sandbox.DiskLimited || decoded.FileLimited != tc.sandbox.FileLimited || decoded.PidsLimited != tc.sandbox.PidsLimited || decoded.TimedOut != tc.sandbox.TimedOut {
				t.Fatalf("decoded = %+v, want reason %q and matching flags", decoded, tc.wantText)
			}
		})
	}
}

func TestExecPreExecutionFailuresWrapNotPerformed(t *testing.T) {
	t.Parallel()
	missingCwdCode := string(ErrorCodeCwdNotFound)
	if runtime.GOOS != "linux" {
		missingCwdCode = string(ErrorCodeCwdUnavailable)
	}
	cases := []struct {
		name       string
		args       string
		runnerErr  error
		wantCode   string
		wantNotPrf bool
	}{
		{
			name:       "remote command",
			args:       `{"command":["ssh","host"]}`,
			wantCode:   string(ErrorCodeRemoteCommandDenied),
			wantNotPrf: true,
		},
		{
			name:       "missing cwd",
			args:       `{"command":["ls"],"cwd":"missing-dir"}`,
			wantCode:   missingCwdCode,
			wantNotPrf: true,
		},
		{
			name:       "sandbox init failed",
			args:       `{"command":["/nonexistent/bin"]}`,
			runnerErr:  sandbox.Errorf(sandbox.ErrorCodeSandboxInitFailed, "child setup: exec /nonexistent/bin: no such file or directory"),
			wantCode:   string(sandbox.ErrorCodeSandboxInitFailed),
			wantNotPrf: true,
		},
		{
			name:       "sandbox unavailable",
			args:       `{"command":["missing-cmd"]}`,
			runnerErr:  sandbox.Errorf(sandbox.ErrorCodeSandboxUnavailable, "resolve missing-cmd: not found"),
			wantCode:   string(sandbox.ErrorCodeSandboxUnavailable),
			wantNotPrf: true,
		},
		{
			name:       "unknown post-launch error stays unwrapped",
			args:       `{"command":["ls"]}`,
			runnerErr:  errors.New("unexpected wait error"),
			wantNotPrf: false,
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
					return sandbox.Result{}, tc.runnerErr
				},
			})
			if err != nil {
				t.Fatalf("NewAdapter: %v", err)
			}
			_, err = adapter(t.Context(), &toolbroker.ToolRequest{
				ToolName:    "exec",
				ToolVersion: "v1",
				Arguments:   json.RawMessage(tc.args),
			}, approval.Constraints{})
			if err == nil {
				t.Fatal("expected error")
			}
			var np *toolbroker.NotPerformedError
			isNP := errors.As(err, &np)
			if isNP != tc.wantNotPrf {
				t.Fatalf("NotPerformed = %v (err=%v), want %v", isNP, err, tc.wantNotPrf)
			}
			if tc.wantNotPrf && np.Code != tc.wantCode {
				t.Fatalf("NotPerformed code = %q, want %q", np.Code, tc.wantCode)
			}
		})
	}
}

func TestExecSeccompSIGSYSShellClarity(t *testing.T) {
	t.Parallel()
	const (
		shellReason  = "killed by sandbox seccomp policy (shell subshells are blocked; pass direct argv command without shell: true)"
		directReason = "killed by sandbox seccomp policy (disallowed syscall)"
	)
	cases := []struct {
		name       string
		args       string
		shell      bool
		wantReason string
	}{
		{
			name:       "shell true returns subshell hint",
			args:       `{"command":["ls | wc -l"],"shell":true}`,
			shell:      true,
			wantReason: shellReason,
		},
		{
			name:       "shell false keeps generic seccomp message",
			args:       `{"command":["ls"],"shell":false}`,
			shell:      false,
			wantReason: directReason,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sigRes := sandbox.Result{ExitCode: -1, Signal: int(syscall.SIGSYS)}
			adapter, err := NewAdapter(&Options{
				Workspace:      t.TempDir(),
				Timeout:        time.Second,
				MaxStdoutBytes: 1024,
				MaxStderrBytes: 1024,
				runner: func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error) {
					return sigRes, nil
				},
			})
			if err != nil {
				t.Fatalf("NewAdapter: %v", err)
			}
			got, err := adapter(t.Context(), &toolbroker.ToolRequest{
				ToolName:    "exec",
				ToolVersion: "v1",
				Arguments:   json.RawMessage(tc.args),
			}, approval.Constraints{})
			if err != nil {
				t.Fatalf("adapter: %v", err)
			}
			if got.Class != toolbroker.ResultExecutionFailed || got.ErrorCode != string(ErrorCodeExecSeccompDenied) || got.Diagnostic != tc.wantReason {
				t.Fatalf("sync exec = (%s, %q, %q), want (%s, %q, %q)", got.Class, got.ErrorCode, got.Diagnostic, toolbroker.ResultExecutionFailed, ErrorCodeExecSeccompDenied, tc.wantReason)
			}
			var decoded result
			if err := json.Unmarshal(got.Output, &decoded); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if decoded.Reason != tc.wantReason {
				t.Fatalf("sync decoded reason = %q, want %q", decoded.Reason, tc.wantReason)
			}
			state, jobReason, sigName := classifyJobOutcome(&sigRes, jobOutcomeFlags{shell: tc.shell})
			if state != JobStateFailed || sigName != "SIGSYS" || jobReason != tc.wantReason {
				t.Fatalf("classifyJobOutcome(shell=%v) = (%q, %q, %q), want (%q, %q, %q)", tc.shell, state, jobReason, sigName, JobStateFailed, tc.wantReason, "SIGSYS")
			}
		})
	}
}

func TestExecSeccompExit159Clarity(t *testing.T) {
	t.Parallel()
	const shellReason = "killed by sandbox seccomp policy (shell subshells are blocked; pass direct argv command without shell: true)"
	sigsysExit := 128 + int(syscall.SIGSYS)
	directReason := fmt.Sprintf("killed by sandbox seccomp policy (child process killed by SIGSYS / exit %d; pass direct argv command without subshells)", sigsysExit)
	cases := []struct {
		name       string
		args       string
		shell      bool
		wantReason string
	}{
		{
			name:       "shell true exit 159 returns subshell hint",
			args:       `{"command":["bash -lc echo"],"shell":true}`,
			shell:      true,
			wantReason: shellReason,
		},
		{
			name:       "shell false exit 159 returns child sigsys hint",
			args:       `{"command":["bash","-lc","echo"],"shell":false}`,
			shell:      false,
			wantReason: directReason,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			exitRes := sandbox.Result{ExitCode: 128 + int(syscall.SIGSYS), Signal: 0, Stderr: "Bad system call\n"}
			adapter, err := NewAdapter(&Options{
				Workspace:      t.TempDir(),
				Timeout:        time.Second,
				MaxStdoutBytes: 1024,
				MaxStderrBytes: 1024,
				runner: func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error) {
					return exitRes, nil
				},
			})
			if err != nil {
				t.Fatalf("NewAdapter: %v", err)
			}
			got, err := adapter(t.Context(), &toolbroker.ToolRequest{
				ToolName:    "exec",
				ToolVersion: "v1",
				Arguments:   json.RawMessage(tc.args),
			}, approval.Constraints{})
			if err != nil {
				t.Fatalf("adapter: %v", err)
			}
			if got.Class != toolbroker.ResultExecutionFailed || got.ErrorCode != string(ErrorCodeExecSeccompDenied) || got.Diagnostic != tc.wantReason {
				t.Fatalf("sync exec = (%s, %q, %q), want (%s, %q, %q)", got.Class, got.ErrorCode, got.Diagnostic, toolbroker.ResultExecutionFailed, ErrorCodeExecSeccompDenied, tc.wantReason)
			}
			var decoded result
			if err := json.Unmarshal(got.Output, &decoded); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if decoded.Reason != tc.wantReason {
				t.Fatalf("sync decoded reason = %q, want %q", decoded.Reason, tc.wantReason)
			}
			state, jobReason, sigName := classifyJobOutcome(&exitRes, jobOutcomeFlags{shell: tc.shell})
			if state != JobStateFailed || sigName != "" || jobReason != tc.wantReason {
				t.Fatalf("classifyJobOutcome(shell=%v) = (%q, %q, %q), want (%q, %q, %q)", tc.shell, state, jobReason, sigName, JobStateFailed, tc.wantReason, "")
			}
		})
	}
}
