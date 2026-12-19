//go:build linux

package hooks

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
)

func TestMain(m *testing.M) {
	if sandbox.IsChild(os.Args) {
		os.Exit(sandbox.RunChild())
	}
	os.Exit(m.Run())
}

func TestLinuxSandboxConfinementWorktreeRoutingAndRedaction(t *testing.T) {
	t.Parallel()
	baseDir := t.TempDir()
	staging := filepath.Join(baseDir, "staging")
	sharedWS := filepath.Join(baseDir, "shared-ws")
	worktreeWS := filepath.Join(baseDir, "worktree-ws")
	scriptDir := filepath.Join(baseDir, "scripts")
	for _, d := range []string{sharedWS, worktreeWS, scriptDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("MkdirAll(%s): %v", d, err)
		}
	}
	if err := os.WriteFile(filepath.Join(sharedWS, "marker.txt"), []byte("shared-marker"), 0o600); err != nil {
		t.Fatalf("WriteFile shared: %v", err)
	}
	if err := os.WriteFile(filepath.Join(worktreeWS, "marker.txt"), []byte("worktree-marker"), 0o600); err != nil {
		t.Fatalf("WriteFile worktree: %v", err)
	}

	scriptBody := []byte(`#!/usr/bin/env python3
import json, os, socket, sys

stdin_raw = sys.stdin.read()
marker = open("marker.txt", "r").read().strip()

write_blocked = False
try:
    open("escape.txt", "w").write("nope")
except OSError:
    write_blocked = True

net_blocked = False
try:
    s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    s.settimeout(1.0)
    s.connect(("127.0.0.1", 1))
    s.close()
except OSError:
    net_blocked = True

shared_blocked = False
try:
    open(os.path.join("..", "shared-ws", "marker.txt"), "r").read()
except OSError:
    shared_blocked = True

print(json.dumps({
    "status": "ok",
    "summary": f"marker={marker} write_blocked={write_blocked} net_blocked={net_blocked} shared_blocked={shared_blocked} secret=sk-super-secret-token-999999",
    "diagnostics": [
        {"path": "marker.txt", "line": 1, "severity": "info", "message": f"stdin_has_secret={'sk-super-secret-token-999999' in stdin_raw}"}
    ]
}))
`)
	scriptPath := filepath.Join(scriptDir, "verify.py")
	if err := os.WriteFile(scriptPath, scriptBody, 0o600); err != nil {
		t.Fatalf("WriteFile script: %v", err)
	}
	digest := sha256Hex(scriptBody)

	vault := secret.New()
	vault.Set("hook_api_key", "sk-super-secret-token-999999")

	primitives, err := sandbox.Negotiate()
	if err != nil {
		t.Fatalf("sandbox.Negotiate: %v", err)
	}
	_, cgroupErr := sandbox.PrepareHost()

	var capturedSpec *sandbox.Spec
	eng, err := NewEngine(&EngineConfig{
		Config: Config{
			Enabled:        true,
			MaxStopRetries: 2,
			DefaultTimeout: configkit.Duration(10 * time.Second),
			StagingRoot:    staging,
			Rules: []Rule{
				{
					ID:                "sandbox-check",
					Event:             EventPostToolUse,
					Mode:              ModeScript,
					Match:             Matcher{Tools: []string{"edit_file"}},
					WorkspaceReadOnly: true,
					Script: &ScriptSpec{
						Path:   scriptPath,
						SHA256: digest,
					},
				},
			},
		},
		WorkspaceRoot: sharedWS,
		Vault:         vault,
		runCmd: func(ctx context.Context, spec *sandbox.Spec, cmd string, argv ...string) (sandbox.Result, error) {
			clone := *spec
			clone.ReadOnlyPaths = slices.Clone(spec.ReadOnlyPaths)
			clone.ReadWritePaths = slices.Clone(spec.ReadWritePaths)
			clone.AllowEnv = slices.Clone(spec.AllowEnv)
			clone.Stdin = slices.Clone(spec.Stdin)
			capturedSpec = &clone
			return sandbox.Run(ctx, spec, cmd, argv...)
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	dec, recs, err := eng.EvaluatePostTool(t.Context(), &PostToolInput{
		ToolName:      "edit_file",
		Arguments:     map[string]any{"path": "marker.txt", "content": "sk-super-secret-token-999999"},
		WorkspaceRoot: worktreeWS,
	})
	if err != nil {
		t.Fatalf("EvaluatePostTool: %v", err)
	}

	if capturedSpec == nil {
		t.Fatalf("expected sandbox.Run to be invoked")
	}
	if capturedSpec.Profile != sandbox.ProfileInterpreter {
		t.Fatalf("Profile = %q, want %q", capturedSpec.Profile, sandbox.ProfileInterpreter)
	}
	if capturedSpec.AllowNetwork {
		t.Fatalf("AllowNetwork = true, want false")
	}
	if len(capturedSpec.ReadWritePaths) != 0 {
		t.Fatalf("ReadWritePaths = %v, want empty", capturedSpec.ReadWritePaths)
	}
	if capturedSpec.Limits.MemoryBytes != runnerMemoryBytes || capturedSpec.Limits.MaxProcesses != runnerMaxProcesses {
		t.Fatalf("Limits = %+v, want MemoryBytes=%d MaxProcesses=%d", capturedSpec.Limits, runnerMemoryBytes, runnerMaxProcesses)
	}
	if strings.Contains(string(capturedSpec.Stdin), "sk-super-secret-token-999999") {
		t.Fatalf("stdin leaked secret before sandbox spawn: %s", string(capturedSpec.Stdin))
	}
	canonicalWorktree := canonicalizeDir(worktreeWS)
	canonicalShared := canonicalizeDir(sharedWS)
	if capturedSpec.WorkingDir != canonicalWorktree {
		t.Fatalf("WorkingDir = %q, want %q", capturedSpec.WorkingDir, canonicalWorktree)
	}
	if !slices.Contains(capturedSpec.ReadOnlyPaths, canonicalWorktree) {
		t.Fatalf("ReadOnlyPaths %v missing worktree %q", capturedSpec.ReadOnlyPaths, canonicalWorktree)
	}
	if slices.Contains(capturedSpec.ReadOnlyPaths, canonicalShared) {
		t.Fatalf("ReadOnlyPaths %v must not include shared workspace %q", capturedSpec.ReadOnlyPaths, canonicalShared)
	}

	entries, err := os.ReadDir(staging)
	if err != nil {
		t.Fatalf("ReadDir staging: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("staging dir not cleaned up: %d entries", len(entries))
	}

	if sandbox.Require(primitives) != nil || cgroupErr != nil {
		if len(recs) != 1 || recs[0].ErrorCode != "sandbox_unavailable" {
			t.Fatalf("without full sandbox primitives, records = %+v, want sandbox_unavailable", recs)
		}
		return
	}

	if len(recs) != 1 || recs[0].ErrorCode != "" {
		t.Fatalf("records = %+v", recs)
	}
	if len(dec.Bundles) != 1 {
		t.Fatalf("bundles = %+v", dec.Bundles)
	}
	summary := dec.Bundles[0].Summary
	for _, want := range []string{"marker=worktree-marker", "write_blocked=True", "net_blocked=True", "shared_blocked=True"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary = %q, missing %q", summary, want)
		}
	}
	if strings.Contains(summary, "sk-super-secret-token-999999") {
		t.Fatalf("summary leaked secret: %q", summary)
	}
	if len(dec.Bundles[0].Diagnostics) != 1 || dec.Bundles[0].Diagnostics[0].Message != "stdin_has_secret=False" {
		t.Fatalf("diagnostics = %+v, want stdin_has_secret=False", dec.Bundles[0].Diagnostics)
	}
	if _, err := os.Stat(filepath.Join(worktreeWS, "escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("escape.txt should not exist in read-only worktree")
	}
}
