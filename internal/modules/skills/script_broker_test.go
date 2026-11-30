package skills

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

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

func TestSandboxScriptBrokerSpecAndOutcomeClassification(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	if err := os.Mkdir(filepath.Join(ws, "sub"), 0o700); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	staging := t.TempDir()
	runDir := filepath.Join(staging, "run-test")
	if err := os.Mkdir(runDir, 0o700); err != nil {
		t.Fatalf("Mkdir runDir: %v", err)
	}
	stagedScript := filepath.Join(runDir, "abc-clean.py")
	if err := os.WriteFile(stagedScript, []byte("#!/usr/bin/env python3\nprint('ok')\n"), 0o400); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	var capturedSpec *sandbox.Spec
	var capturedCmd string
	var capturedArgs []string
	broker, err := newSandboxScriptBroker(&ScriptRunnerConfig{
		Workspace:      ws,
		StagingDir:     staging,
		Timeout:        15 * time.Second,
		MaxStdoutBytes: 8,
		MaxStderrBytes: 8,
		Path:           "/usr/local/bin:/usr/bin:/bin",
		runner: func(_ context.Context, spec *sandbox.Spec, command string, args ...string) (sandbox.Result, error) {
			copied := *spec
			capturedSpec = &copied
			capturedCmd = command
			capturedArgs = slices.Clone(args)
			return sandbox.Result{Stdout: "héllo-world", ExitCode: 0}, nil
		},
	})
	if err != nil {
		t.Fatalf("newSandboxScriptBroker: %v", err)
	}

	res, err := broker.RunScriptTool(t.Context(), &ScriptCall{
		ToolName:    RunScriptToolName,
		Capability:  DefaultScriptCapability,
		Script:      stagedScript,
		Args:        []string{"; touch pwned"},
		SkillID:     "skills/clean@aaaaaaaaaaaa",
		SkillDigest: strings.Repeat("a", 64),
		RelPath:     "scripts/clean.py",
		RunDir:      runDir,
		Approval: &scriptExecutionMeta{
			SessionID: "sess-1",
			Cwd:       "sub",
			Stdin:     "row1\n",
		},
	})
	if err != nil {
		t.Fatalf("RunScriptTool: %v", err)
	}
	if capturedSpec == nil {
		t.Fatal("sandbox runner was not called")
	}
	if capturedSpec.Profile != sandbox.ProfileInterpreter || capturedSpec.AllowNetwork || !capturedSpec.Limits.NoProcessRlimit {
		t.Fatalf("spec = %+v, want ProfileInterpreter, AllowNetwork=false, NoProcessRlimit=true", capturedSpec)
	}
	if capturedSpec.WorkingDir != ws || capturedSpec.Subdir != "sub" {
		t.Fatalf("workdir/subdir = (%q, %q), want (%q, sub)", capturedSpec.WorkingDir, capturedSpec.Subdir, ws)
	}
	if !slices.Contains(capturedSpec.ReadOnlyPaths, runDir) || !slices.Equal(capturedSpec.ReadWritePaths, []string{ws}) {
		t.Fatalf("RO=%v RW=%v", capturedSpec.ReadOnlyPaths, capturedSpec.ReadWritePaths)
	}
	wantEnv := []string{
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"GIT_OPTIONAL_LOCKS=0",
		"AURA_SKILL_ID=skills/clean@aaaaaaaaaaaa",
		"AURA_SKILL_SCRIPT=scripts/clean.py",
	}
	if !slices.Equal(capturedSpec.AllowEnv, wantEnv) {
		t.Fatalf("AllowEnv = %v, want %v", capturedSpec.AllowEnv, wantEnv)
	}
	if capturedCmd != "python3" || !slices.Equal(capturedArgs, []string{"-I", stagedScript, "; touch pwned"}) {
		t.Fatalf("cmd/args = (%q, %v)", capturedCmd, capturedArgs)
	}

	var decoded scriptOutputPayload
	if err := json.Unmarshal(res.Output, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if !decoded.StdoutTruncated || !decoded.Truncated || !utf8.ValidString(decoded.Stdout) || len(decoded.Stdout) > 8 {
		t.Fatalf("stdout truncation invalid: %+v", decoded)
	}
	if res.Class != string(toolbroker.ResultOK) {
		t.Fatalf("class = %q, want ok", res.Class)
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
