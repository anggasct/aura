//go:build linux

package skills

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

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
