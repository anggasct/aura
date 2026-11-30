package skills

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type stubActivationLog struct {
	entries []turn.SkillActivation
}

func (s *stubActivationLog) Activations(context.Context, string, int) ([]turn.SkillActivation, error) {
	return append([]turn.SkillActivation(nil), s.entries...), nil
}

func TestSkillRunScriptToolDefinitionAndValidator(t *testing.T) {
	t.Parallel()
	def := ToolDefinition()
	if !def.RequiresApproval || !def.NoStandingGrant || !def.Effectful || !def.ExternalSink || !def.ExactDisplay || !def.UntrustedOutput {
		t.Fatalf("definition security flags incomplete: %+v", def)
	}
	if err := tools.CheckDisplaySchema(def.Display, def.Schema); err != nil {
		t.Fatalf("CheckDisplaySchema: %v", err)
	}
	if _, err := def.Validator(json.RawMessage(`{"skill_id":"skills/ops@aaaaaaaaaaaa","script":"scripts/run.sh","args":["a"],"cwd":"sub","stdin":"hi"}`)); err != nil {
		t.Fatalf("valid arguments rejected: %v", err)
	}
	invalid := []string{
		`{"skill_id":"","script":"scripts/run.sh"}`,
		`{"skill_id":"bad id","script":"scripts/run.sh"}`,
		`{"skill_id":"skills/ops@aaaaaaaaaaaa","script":"references/doc.md"}`,
		`{"skill_id":"skills/ops@aaaaaaaaaaaa","script":"scripts/../SKILL.md"}`,
		`{"skill_id":"skills/ops@aaaaaaaaaaaa","script":"scripts/run.sh","extra":1}`,
		`{"skill_id":"skills/ops@aaaaaaaaaaaa","script":"scripts/run.sh","args":["ok\u0000bad"]}`,
	}
	for _, raw := range invalid {
		if _, err := def.Validator(json.RawMessage(raw)); err == nil {
			t.Errorf("invalid arguments accepted: %s", raw)
		}
	}
}

func TestSkillRunScriptAdapterGatingAndExecution(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schema())
	root := makeExecRoot(t)
	ws := t.TempDir()
	staging := filepath.Join(root, ".staging")
	actLog := &stubActivationLog{}

	var runnerErr error
	var runnerRes sandbox.Result
	cfg := Default()
	cfg.Enabled = true
	cfg.Roots = []string{root}
	mod, err := New(ctx, &ModuleDeps{
		Config:      &cfg,
		DB:          db,
		Activations: actLog,
		ScriptRunner: &ScriptRunnerConfig{
			Workspace:      ws,
			StagingDir:     staging,
			Timeout:        5 * time.Second,
			MaxStdoutBytes: 1024,
			MaxStderrBytes: 1024,
			runner: func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error) {
				if runnerErr != nil {
					return sandbox.Result{}, runnerErr
				}
				return runnerRes, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	records, err := mod.Engine().registry.ListByState(ctx, StateQuarantined, 16)
	if err != nil || len(records) != 1 {
		t.Fatalf("ListByState quarantined = (%d, %v), want 1", len(records), err)
	}
	skillID := records[0].ID
	digest := records[0].Digest

	callAdapter := func(pClass principal.Class) (toolbroker.ToolResult, error) {
		raw, err := json.Marshal(runScriptArguments{SkillID: skillID, Script: "scripts/run.sh", Args: []string{"arg1"}})
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		return mod.scriptAdapter(ctx, &toolbroker.ToolRequest{
			SessionID:      "sess-1",
			PrincipalID:    "user-1",
			PrincipalClass: pClass,
			ToolName:       RunScriptToolName,
			ToolVersion:    tools.Version,
			Arguments:      raw,
		}, approval.Constraints{})
	}

	if _, err := callAdapter(principal.ClassTrusted); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("non-owner err = %v, want policy_denied", err)
	}
	if _, err := callAdapter(principal.ClassOwner); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("unactivated skill err = %v, want policy_denied", err)
	}

	actLog.entries = []turn.SkillActivation{{SkillID: skillID, Digest: digest, PolicyVersion: PolicyVersion}}
	if _, err := callAdapter(principal.ClassOwner); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("quarantined skill err = %v, want policy_denied", err)
	}

	if _, err := mod.Engine().Accept(ctx, skillID, digest, nil); err != nil {
		t.Fatalf("Accept without grant: %v", err)
	}
	if err := mod.Engine().Refresh(ctx); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if _, err := callAdapter(principal.ClassOwner); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("missing shell.execute grant err = %v, want policy_denied", err)
	}

	if err := mod.Engine().Disable(ctx, skillID); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if err := mod.Engine().Refresh(ctx); err != nil {
		t.Fatalf("Refresh after disable: %v", err)
	}
	if _, err := callAdapter(principal.ClassOwner); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("disabled skill err = %v, want policy_denied", err)
	}

	staged, err := mod.Engine().StageDraftPackage(ctx, &DraftSpec{
		Name:                  "ops-granted",
		Description:           "Granted ops helper.",
		Instructions:          "Run scripts/run.sh.",
		RequestedCapabilities: []string{DefaultScriptCapability},
		Scripts:               []DraftFile{{Path: "scripts/run.sh", Content: "#!/bin/sh\necho hi\n"}},
	}, root, nil)
	if err != nil {
		t.Fatalf("StageDraftPackage: %v", err)
	}
	skillID = staged.ID
	digest = staged.Digest
	actLog.entries = []turn.SkillActivation{{SkillID: skillID, Digest: digest, PolicyVersion: PolicyVersion}}

	if _, err := mod.Engine().Accept(ctx, skillID, digest, []string{DefaultScriptCapability}); err != nil {
		t.Fatalf("Accept with grant: %v", err)
	}
	if err := mod.Engine().Refresh(ctx); err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	runnerRes = sandbox.Result{Stdout: "hello\n", ExitCode: 0}
	res, err := callAdapter(principal.ClassOwner)
	if err != nil {
		t.Fatalf("granted execution err = %v", err)
	}
	if res.Class != toolbroker.ResultOK || !res.Untrusted {
		t.Fatalf("res = %+v, want ok and Untrusted=true", res)
	}
	entries, err := os.ReadDir(staging)
	if err != nil {
		t.Fatalf("ReadDir staging: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("staging dir leaked %d entries after execution", len(entries))
	}

	runnerErr = sandbox.Errorf(sandbox.ErrorCodeSandboxUnavailable, "darwin")
	_, err = callAdapter(principal.ClassOwner)
	var np *toolbroker.NotPerformedError
	if !errors.As(err, &np) || np.Code != string(sandbox.ErrorCodeSandboxUnavailable) || !fault.HasCode(err, toolbroker.ResultCapabilityUnavailable) {
		t.Fatalf("sandbox unavailable err = %v, want NotPerformed(sandbox_unavailable, capability_unavailable)", err)
	}
	runnerErr = nil

	writePackageFile(t, filepath.Join(root, "pending", "ops-granted"), filepath.Join("scripts", "run.sh"), "#!/bin/sh\necho tampered\n")
	if _, err := callAdapter(principal.ClassOwner); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("tampered script err = %v, want policy_denied", err)
	}
}

func TestSkillRunScriptNewestFirstActivationAndDirectValidation(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schema())
	root := t.TempDir()
	ws := t.TempDir()
	actLog := &stubActivationLog{}

	cfg := Default()
	cfg.Enabled = true
	cfg.Roots = []string{root}
	mod, err := New(ctx, &ModuleDeps{
		Config:      &cfg,
		DB:          db,
		Activations: actLog,
		ScriptRunner: &ScriptRunnerConfig{
			Workspace:      ws,
			StagingDir:     filepath.Join(root, ".staging"),
			Timeout:        5 * time.Second,
			MaxStdoutBytes: 1024,
			MaxStderrBytes: 1024,
			runner: func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error) {
				return sandbox.Result{Stdout: "newest-ok\n", ExitCode: 0}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	staged, err := mod.Engine().StageDraftPackage(ctx, &DraftSpec{
		Name:                  "ordered-skill",
		Description:           "Tests newest-first activation lookup.",
		Instructions:          "Run scripts/run.sh.",
		RequestedCapabilities: []string{DefaultScriptCapability},
		Scripts:               []DraftFile{{Path: "scripts/run.sh", Content: "#!/bin/sh\necho ok\n"}},
	}, root, nil)
	if err != nil {
		t.Fatalf("StageDraftPackage: %v", err)
	}
	if _, err := mod.Engine().Accept(ctx, staged.ID, staged.Digest, []string{DefaultScriptCapability}); err != nil {
		t.Fatalf("Accept: %v", err)
	}
	if err := mod.Engine().Refresh(ctx); err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	actLog.entries = []turn.SkillActivation{
		{SkillID: staged.ID, Digest: staged.Digest, PolicyVersion: PolicyVersion},
		{SkillID: staged.ID, Digest: staged.Digest, PolicyVersion: "0"},
	}

	raw, err := json.Marshal(runScriptArguments{SkillID: staged.ID, Script: "scripts/run.sh"})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	res, err := mod.scriptAdapter(ctx, &toolbroker.ToolRequest{
		SessionID:      "sess-order",
		PrincipalID:    "owner-1",
		PrincipalClass: principal.ClassOwner,
		ToolName:       RunScriptToolName,
		ToolVersion:    tools.Version,
		Arguments:      raw,
	}, approval.Constraints{})
	if err != nil || res.Class != toolbroker.ResultOK {
		t.Fatalf("newest-first activation failed: res=%+v err=%v", res, err)
	}

	_, err = mod.scriptAdapter(ctx, &toolbroker.ToolRequest{
		SessionID:      "sess-order",
		PrincipalID:    "owner-1",
		PrincipalClass: principal.ClassOwner,
		ToolName:       RunScriptToolName,
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(`{"skill_id":"` + staged.ID + `","script":"scripts/run.sh","unknown_field":true}`),
	}, approval.Constraints{})
	var np *toolbroker.NotPerformedError
	if !errors.As(err, &np) || np.Code != string(ErrorCodeInvalidArgument) || !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
		t.Fatalf("direct invalid args err = %v, want NotPerformed(invalid_argument, invalid_argument)", err)
	}
}

func TestSkillRunScriptWorkspaceTaintPropagation(t *testing.T) {
	cases := []struct {
		name           string
		turnTainted    bool
		turnSource     string
		acceptTaint    string
		outFile        string
		wantSourcePart string
	}{
		{
			name:           "tainted turn marks modified workspace file",
			turnTainted:    true,
			turnSource:     "web_fetch",
			outFile:        "from-tainted-turn.txt",
			wantSourcePart: "web_fetch",
		},
		{
			name:           "clean turn with taint-accepted skill marks modified workspace file",
			turnTainted:    false,
			acceptTaint:    "web_fetch",
			outFile:        "from-tainted-skill.txt",
			wantSourcePart: "web_fetch",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			db := sqlitetest.OpenMigrated(t, Schema(), workspace.Schema())
			root := t.TempDir()
			ws := t.TempDir()
			taintStore := workspace.NewTaintStore(db)
			tracker := workspace.NewTracker(ws, taintStore, 1024, nil, slog.New(slog.DiscardHandler))
			actLog := &stubActivationLog{}

			cfg := Default()
			cfg.Enabled = true
			cfg.Roots = []string{root}
			mod, err := New(ctx, &ModuleDeps{
				Config:      &cfg,
				DB:          db,
				Activations: actLog,
				ScriptRunner: &ScriptRunnerConfig{
					Workspace:      ws,
					StagingDir:     filepath.Join(root, ".staging"),
					Timeout:        5 * time.Second,
					MaxStdoutBytes: 1024,
					MaxStderrBytes: 1024,
					TaintTracker:   tracker,
					runner: func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error) {
						if err := os.WriteFile(filepath.Join(ws, tc.outFile), []byte("mutated"), 0o600); err != nil {
							return sandbox.Result{}, err
						}
						return sandbox.Result{Stdout: "wrote\n", ExitCode: 0}, nil
					},
				},
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}

			staged, err := mod.Engine().StageDraftPackage(ctx, &DraftSpec{
				Name:                  "taint-writer",
				Description:           "Writes a workspace file.",
				Instructions:          "Run scripts/write.sh.",
				RequestedCapabilities: []string{DefaultScriptCapability},
				Scripts:               []DraftFile{{Path: "scripts/write.sh", Content: "#!/bin/sh\necho ok\n"}},
			}, root, nil)
			if err != nil {
				t.Fatalf("StageDraftPackage: %v", err)
			}
			if _, err := mod.Engine().AcceptWithTaint(ctx, staged.ID, staged.Digest, []string{DefaultScriptCapability}, tc.acceptTaint); err != nil {
				t.Fatalf("AcceptWithTaint: %v", err)
			}
			if err := mod.Engine().Refresh(ctx); err != nil {
				t.Fatalf("Refresh: %v", err)
			}
			actLog.entries = []turn.SkillActivation{{SkillID: staged.ID, Digest: staged.Digest, PolicyVersion: PolicyVersion}}

			raw, err := json.Marshal(runScriptArguments{SkillID: staged.ID, Script: "scripts/write.sh"})
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			res, err := mod.scriptAdapter(ctx, &toolbroker.ToolRequest{
				SessionID:      "sess-taint",
				PrincipalID:    "owner-1",
				PrincipalClass: principal.ClassOwner,
				ToolName:       RunScriptToolName,
				ToolVersion:    tools.Version,
				Arguments:      raw,
				Tainted:        tc.turnTainted,
				TaintSource:    tc.turnSource,
			}, approval.Constraints{})
			if err != nil {
				t.Fatalf("scriptAdapter: %v", err)
			}
			if res.Class != toolbroker.ResultOK || !res.Untrusted || !res.WorkspaceTainted {
				t.Fatalf("res = %+v, want ok, Untrusted=true, WorkspaceTainted=true", res)
			}
			records, err := taintStore.List(ctx, tc.outFile)
			if err != nil {
				t.Fatalf("taintStore.List: %v", err)
			}
			if len(records) != 1 || records[0].Path != tc.outFile || records[0].Source != tc.wantSourcePart {
				t.Fatalf("taint records = %+v, want 1 record for %q with source %q", records, tc.outFile, tc.wantSourcePart)
			}
		})
	}
}
