//go:build !linux

package skills

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

func TestSandboxScriptBrokerCwdConfinementRequiresLinux(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	if err := os.Mkdir(filepath.Join(ws, "sub"), 0o700); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	staging := t.TempDir()
	runDir := filepath.Join(staging, "run-nonlinux")
	if err := os.Mkdir(runDir, 0o700); err != nil {
		t.Fatalf("Mkdir runDir: %v", err)
	}
	stagedScript := filepath.Join(runDir, "abc-clean.py")
	if err := os.WriteFile(stagedScript, []byte("#!/usr/bin/env python3\nprint('ok')\n"), 0o400); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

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

	_, err = broker.RunScriptTool(t.Context(), &ScriptCall{
		ToolName:    RunScriptToolName,
		Capability:  DefaultScriptCapability,
		Script:      stagedScript,
		SkillID:     "skills/clean@aaaaaaaaaaaa",
		SkillDigest: strings.Repeat("a", 64),
		RelPath:     "scripts/clean.py",
		RunDir:      runDir,
		Approval: &scriptExecutionMeta{
			SessionID: "sess-1",
			Cwd:       "sub",
		},
	})
	var np *toolbroker.NotPerformedError
	if !errors.As(err, &np) || np.Code != string(sandbox.ErrorCodeSandboxUnavailable) || !fault.HasCode(err, toolbroker.ResultCapabilityUnavailable) {
		t.Fatalf("err = %v, want NotPerformed(sandbox_unavailable, capability_unavailable)", err)
	}
	if called {
		t.Fatal("runner was invoked despite unsupported cwd confinement on non-Linux")
	}
}
