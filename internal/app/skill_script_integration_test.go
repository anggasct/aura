//go:build linux && integration

package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type staticSkillActivations struct {
	entries []turn.SkillActivation
}

func (s *staticSkillActivations) Activations(context.Context, string, int) ([]turn.SkillActivation, error) {
	return append([]turn.SkillActivation(nil), s.entries...), nil
}

func TestIntegrationSkillRunScriptRealSandbox(t *testing.T) {
	t.Setenv("AURA_HOST_SECRET_CANARY", "host-secret-must-never-leak")
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	ws := t.TempDir()
	skillRoot := t.TempDir()
	stagingDir := filepath.Join(skillRoot, ".staging")

	session := turn.Session{ID: "sess-skill-int", OwnerID: principal.OwnerID}
	if err := turnstore.NewSessionService(db).Create(ctx, &session); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	executor, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	actLog := &staticSkillActivations{}
	cfg := skills.Default()
	cfg.Enabled = true
	cfg.Roots = []string{skillRoot}
	mod, err := skills.New(ctx, &skills.ModuleDeps{
		Config:      &cfg,
		DB:          db,
		Activations: actLog,
		ScriptRunner: &skills.ScriptRunnerConfig{
			Workspace:      ws,
			StagingDir:     stagingDir,
			Timeout:        5 * time.Second,
			MaxStdoutBytes: 65536,
			MaxStderrBytes: 65536,
		},
	})
	if err != nil {
		t.Fatalf("skills.New: %v", err)
	}

	staged, err := mod.Engine().StageDraftPackage(ctx, &skills.DraftSpec{
		Name:                  "sandbox-e2e",
		Description:           "Real sandbox verification skill.",
		Instructions:          "Run bundled scripts.",
		RequestedCapabilities: []string{skills.DefaultScriptCapability},
		Scripts: []skills.DraftFile{
			{
				Path:    "scripts/check.sh",
				Content: "#!/bin/sh\necho \"ARG=$1\"\nenv\n",
			},
			{
				Path:    "scripts/check.py",
				Content: "#!/usr/bin/env python3\nimport os, socket, sys\nprint('PY_ARG=' + (sys.argv[1] if len(sys.argv) > 1 else ''))\ntry:\n    with open(sys.argv[0], 'a') as f:\n        f.write('x')\n    print('STAGED_WRITABLE')\nexcept OSError:\n    print('STAGED_RO_OK')\ntry:\n    socket.create_connection(('1.1.1.1', 80), timeout=1)\n    print('NET_OPEN')\nexcept OSError:\n    print('NET_DENIED_OK')\n",
			},
			{
				Path:    "scripts/slow.sh",
				Content: "#!/bin/sh\nsleep 5\n",
			},
		},
	}, skillRoot, nil)
	if err != nil {
		t.Fatalf("StageDraftPackage: %v", err)
	}
	if _, err := mod.Engine().Accept(ctx, staged.ID, staged.Digest, []string{skills.DefaultScriptCapability}); err != nil {
		t.Fatalf("Accept: %v", err)
	}
	if err := mod.Engine().Refresh(ctx); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	actLog.entries = []turn.SkillActivation{{SkillID: staged.ID, Digest: staged.Digest, PolicyVersion: skills.PolicyVersion}}

	broker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities: capabilitytest.Host(t),
		Effects:          executor,
		ApprovalDecider:  func(context.Context, *toolbroker.ApprovalPrompt) (bool, error) { return true, nil },
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterProvider(mod); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	execScript := func(seq uint64, script string, args []string, deadline time.Time) (toolbroker.ToolResult, error) {
		if args == nil {
			args = []string{}
		}
		payload, err := json.Marshal(map[string]any{
			"skill_id": staged.ID,
			"script":   script,
			"args":     args,
		})
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		return broker.Execute(ctx, &toolbroker.ToolRequest{
			RequestID:       "req-int-" + script,
			TurnID:          "turn-1",
			SessionID:       session.ID,
			PrincipalID:     principal.OwnerID,
			PrincipalClass:  principal.ClassOwner,
			ToolName:        skills.RunScriptToolName,
			ToolVersion:     tools.Version,
			Arguments:       payload,
			Capabilities:    []string{"exec-linux"},
			Trust:           approval.TrustOwnerInput,
			Deadline:        deadline,
			IdempotencyKey:  "idem-int-" + script,
			EventSequence:   seq,
			EventInvocation: "inv-int",
			EventBranch:     "main",
			EventAuthor:     "agent",
		})
	}

	t.Run("sh script executes cleanly with sanitized env and raw argv", func(t *testing.T) {
		res, err := execScript(1, "scripts/check.sh", []string{"; touch pwned"}, time.Time{})
		if err != nil {
			t.Fatalf("Execute sh: %v", err)
		}
		if res.Class != toolbroker.ResultOK || !res.Untrusted {
			t.Fatalf("res = %+v, want ok and Untrusted=true", res)
		}
		var out struct {
			Stdout   string `json:"stdout"`
			ExitCode int    `json:"exit_code"`
			Signal   int    `json:"signal"`
		}
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if out.ExitCode != 0 || out.Signal != 0 {
			t.Fatalf("sh exit=%d signal=%d stdout=%q", out.ExitCode, out.Signal, out.Stdout)
		}
		if !strings.Contains(out.Stdout, "ARG=; touch pwned") {
			t.Fatalf("argv not preserved verbatim: %q", out.Stdout)
		}
		if strings.Contains(out.Stdout, "AURA_HOST_SECRET_CANARY") || strings.Contains(out.Stdout, "host-secret-must-never-leak") {
			t.Fatalf("host secret env leaked into sandbox: %q", out.Stdout)
		}
		for _, want := range []string{"PATH=/usr/bin:/bin", "GIT_OPTIONAL_LOCKS=0", "AURA_SKILL_ID=" + staged.ID, "AURA_SKILL_SCRIPT=scripts/check.sh"} {
			if !strings.Contains(out.Stdout, want) {
				t.Fatalf("stdout missing expected env %q: %q", want, out.Stdout)
			}
		}
		if _, err := os.Stat(filepath.Join(ws, "pwned")); !os.IsNotExist(err) {
			t.Fatal("shell metacharacter injection created pwned file")
		}
		entries, err := os.ReadDir(stagingDir)
		if err != nil || len(entries) != 0 {
			t.Fatalf("stagingDir not cleaned: entries=%d err=%v", len(entries), err)
		}
	})

	t.Run("python3 -I enforces read-only staged script and denies network without SIGSYS", func(t *testing.T) {
		res, err := execScript(2, "scripts/check.py", []string{"hello"}, time.Time{})
		if err != nil {
			t.Fatalf("Execute py: %v", err)
		}
		if res.Class != toolbroker.ResultOK {
			t.Fatalf("py class = %s output = %s", res.Class, res.Output)
		}
		var out struct {
			Stdout   string `json:"stdout"`
			ExitCode int    `json:"exit_code"`
			Signal   int    `json:"signal"`
		}
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if out.ExitCode != 0 || out.Signal != 0 || !strings.Contains(out.Stdout, "PY_ARG=hello") || !strings.Contains(out.Stdout, "STAGED_RO_OK") || !strings.Contains(out.Stdout, "NET_DENIED_OK") {
			t.Fatalf("python3 confinement check failed: exit=%d sig=%d stdout=%q", out.ExitCode, out.Signal, out.Stdout)
		}
	})

	t.Run("timeout maps to ResultDeadlineExceeded", func(t *testing.T) {
		res, err := execScript(3, "scripts/slow.sh", nil, time.Now().Add(300*time.Millisecond))
		if err != nil {
			t.Fatalf("Execute slow: %v", err)
		}
		if res.Class != toolbroker.ResultDeadlineExceeded {
			t.Fatalf("slow class = %s, want deadline_exceeded (output=%s)", res.Class, res.Output)
		}
	})
}
