package skills

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func TestResolveScriptCommandAllowlist(t *testing.T) {
	t.Parallel()
	const staged = "/tmp/run-1/script"
	cases := []struct {
		name     string
		relPath  string
		content  []byte
		args     []string
		wantInt  string
		wantCmd  string
		wantArgv []string
		wantErr  bool
	}{
		{
			name:     "sh shebang",
			relPath:  "scripts/run",
			content:  []byte("#!/bin/sh\necho hi\n"),
			args:     []string{"; touch pwned"},
			wantInt:  "sh",
			wantCmd:  "/bin/sh",
			wantArgv: []string{staged, "; touch pwned"},
		},
		{
			name:     "bash extension fallback",
			relPath:  "scripts/run.bash",
			content:  []byte("echo hi\n"),
			args:     []string{"a"},
			wantInt:  "bash",
			wantCmd:  "bash",
			wantArgv: []string{staged, "a"},
		},
		{
			name:     "python3 isolated mode",
			relPath:  "scripts/clean.py",
			content:  []byte("#!/usr/bin/env python3\nprint('ok')\n"),
			args:     []string{"--in", "a.csv"},
			wantInt:  "python3",
			wantCmd:  "python3",
			wantArgv: []string{"-I", staged, "--in", "a.csv"},
		},
		{
			name:     "node mjs extension",
			relPath:  "scripts/fmt.mjs",
			content:  []byte("console.log('ok')\n"),
			wantInt:  "node",
			wantCmd:  "node",
			wantArgv: []string{staged},
		},
		{
			name:    "reject env -S shebang smuggling",
			relPath: "scripts/bad.py",
			content: []byte("#!/usr/bin/env -S python3 -u\nprint('no')\n"),
			wantErr: true,
		},
		{
			name:    "reject perl shebang",
			relPath: "scripts/bad.sh",
			content: []byte("#!/usr/bin/env perl\nprint 1;\n"),
			wantErr: true,
		},
		{
			name:    "reject unsupported extension",
			relPath: "scripts/bad.rb",
			content: []byte("puts 1\n"),
			wantErr: true,
		},
		{
			name:    "reject non-UTF-8 binary",
			relPath: "scripts/bin.sh",
			content: []byte{0x7f, 'E', 'L', 'F', 0xff, 0xfe},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			interp, cmd, argv, err := resolveScriptCommand(tc.relPath, tc.content, staged, tc.args)
			if tc.wantErr {
				if !fault.HasCode(err, ErrorCodeSkillInvalid) {
					t.Fatalf("err = %v, want %s", err, ErrorCodeSkillInvalid)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveScriptCommand: %v", err)
			}
			if interp != tc.wantInt || cmd != tc.wantCmd || !slices.Equal(argv, tc.wantArgv) {
				t.Fatalf("got (%q, %q, %v), want (%q, %q, %v)", interp, cmd, argv, tc.wantInt, tc.wantCmd, tc.wantArgv)
			}
		})
	}
}

func TestSandboxScriptBrokerLimitClassificationAndUnavailable(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		res       sandbox.Result
		wantClass toolbroker.ResultClass
	}{
		{"timeout", sandbox.Result{ExitCode: -1, Terminated: true, TimedOut: true}, toolbroker.ResultDeadlineExceeded},
		{"oom", sandbox.Result{ExitCode: -1, Signal: int(syscall.SIGKILL), OOMKilled: true, Terminated: true}, toolbroker.ResultExecutionFailed},
		{"disk limit", sandbox.Result{ExitCode: -1, Terminated: true, DiskLimited: true}, toolbroker.ResultExecutionFailed},
		{"file limit", sandbox.Result{ExitCode: -1, FileLimited: true}, toolbroker.ResultExecutionFailed},
		{"pids limit", sandbox.Result{ExitCode: 1, PidsLimited: true}, toolbroker.ResultExecutionFailed},
		{"nonzero exit", sandbox.Result{ExitCode: 2}, toolbroker.ResultExecutionFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			class, reason := classifyScriptOutcome(&tc.res, scriptSignalName(tc.res.Signal))
			if class != tc.wantClass || reason == "" {
				t.Fatalf("got (%s, %q), want (%s, non-empty)", class, reason, tc.wantClass)
			}
		})
	}

	mapped := mapSandboxScriptError(sandbox.Errorf(sandbox.ErrorCodeSandboxUnavailable, "linux required"))
	var np *toolbroker.NotPerformedError
	if !errors.As(mapped, &np) || np.Code != string(sandbox.ErrorCodeSandboxUnavailable) || !fault.HasCode(mapped, toolbroker.ResultCapabilityUnavailable) {
		t.Fatalf("mapped unavailable = %v, want NotPerformed(sandbox_unavailable, capability_unavailable)", mapped)
	}
}

func TestSandboxScriptBrokerPathSanitizationAndMetaRequired(t *testing.T) {
	ws := t.TempDir()
	staging := t.TempDir()
	runDir := filepath.Join(staging, "run-meta")
	if err := os.Mkdir(runDir, 0o700); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	stagedScript := filepath.Join(runDir, "abc-run.sh")
	if err := os.WriteFile(stagedScript, []byte("#!/bin/sh\necho ok\n"), 0o400); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	t.Setenv("PATH", "/host-secret-path:/bin")

	cases := []struct {
		name     string
		cfgPath  string
		wantPath string
	}{
		{"explicit path propagates", "/custom/bin:/usr/bin", "/custom/bin:/usr/bin"},
		{"unset path defaults cleanly without host PATH", "", defaultScriptPath},
		{"invalid path with control char defaults cleanly", "/bin\nEVIL=1", defaultScriptPath},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotEnv []string
			broker, err := newSandboxScriptBroker(&ScriptRunnerConfig{
				Workspace:      ws,
				StagingDir:     staging,
				Timeout:        5 * time.Second,
				MaxStdoutBytes: 1024,
				MaxStderrBytes: 1024,
				Path:           tc.cfgPath,
				runner: func(_ context.Context, spec *sandbox.Spec, _ string, _ ...string) (sandbox.Result, error) {
					gotEnv = slices.Clone(spec.AllowEnv)
					return sandbox.Result{Stdout: "ok", ExitCode: 0}, nil
				},
			})
			if err != nil {
				t.Fatalf("newSandboxScriptBroker: %v", err)
			}
			_, err = broker.RunScriptTool(t.Context(), &ScriptCall{
				Script:  stagedScript,
				SkillID: "skills/test@aaaaaaaaaaaa",
				RelPath: "scripts/run.sh",
				RunDir:  runDir,
				Approval: &scriptExecutionMeta{
					SessionID: "sess-1",
				},
			})
			if err != nil {
				t.Fatalf("RunScriptTool: %v", err)
			}
			if len(gotEnv) != 4 || gotEnv[0] != "PATH="+tc.wantPath {
				t.Fatalf("AllowEnv = %v, want PATH=%s", gotEnv, tc.wantPath)
			}
		})
	}

	t.Run("non-meta approval fails closed without executing", func(t *testing.T) {
		called := false
		broker, err := newSandboxScriptBroker(&ScriptRunnerConfig{
			Workspace:      ws,
			StagingDir:     staging,
			Timeout:        5 * time.Second,
			MaxStdoutBytes: 1024,
			MaxStderrBytes: 1024,
			runner: func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error) {
				called = true
				return sandbox.Result{}, nil
			},
		})
		if err != nil {
			t.Fatalf("newSandboxScriptBroker: %v", err)
		}
		for _, badApproval := range []any{nil, "string-token", (*scriptExecutionMeta)(nil)} {
			_, err := broker.RunScriptTool(t.Context(), &ScriptCall{
				Script:   stagedScript,
				SkillID:  "skills/test@aaaaaaaaaaaa",
				RelPath:  "scripts/run.sh",
				RunDir:   runDir,
				Approval: badApproval,
			})
			var np *toolbroker.NotPerformedError
			if !errors.As(err, &np) || np.Code != string(ErrorCodeInvalidArgument) || !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
				t.Fatalf("approval %#v err = %v, want NotPerformed(invalid_argument, invalid_argument)", badApproval, err)
			}
			if called {
				t.Fatalf("runner was called for invalid approval %#v", badApproval)
			}
		}
	})
}
