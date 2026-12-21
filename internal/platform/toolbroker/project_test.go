package toolbroker

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type staticProjectResolver struct {
	resolve func(ctx context.Context, req *ToolRequest) (*turn.ExecutionTarget, bool, error)
}

func (r staticProjectResolver) ResolveProject(ctx context.Context, req *ToolRequest) (*turn.ExecutionTarget, bool, error) {
	return r.resolve(ctx, req)
}

type simpleProjectProvider struct {
	regs []ToolRegistration
}

func (p *simpleProjectProvider) Tools() []ToolRegistration { return p.regs }

func registerProjectTestTool(t *testing.T, broker *Broker, name string, _ tools.Risk, effectful bool) {
	t.Helper()
	def := tools.Definition{
		Name:             name,
		Version:          tools.Version,
		Description:      name,
		Schema:           json.RawMessage(`{"type":"object"}`),
		Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		RequiresApproval: effectful,
		ExactDisplay:     effectful,
	}
	prov := &simpleProjectProvider{
		regs: []ToolRegistration{
			{
				Definition: def,
				Rule: approval.Rule{
					ToolName:         name,
					ToolVersion:      tools.Version,
					RequiresApproval: effectful,
					AllowedTrust:     []approval.TrustLabel{approval.TrustOwnerInput, approval.TrustDerivedUntrusted},
				},
				Adapter: func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
					return ToolResult{
						ToolName:    name,
						ToolVersion: tools.Version,
						Class:       ResultOK,
						Output:      json.RawMessage(`{"ok":true}`),
					}, nil
				},
			},
		},
	}
	if err := broker.RegisterProvider(prov); err != nil {
		t.Fatalf("RegisterProvider(%s): %v", name, err)
	}
}

func TestProjectSandboxModeMatrix(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	absFile := filepath.Join(dir, "abs.txt")
	if err := os.WriteFile(absFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("general sandboxed denies workspace tools with project_no_workspace", func(t *testing.T) {
		broker, err := New(&Options{
			HostCapabilities: capabilitytest.All(t).Active(),
			ProjectResolver: staticProjectResolver{resolve: func(context.Context, *ToolRequest) (*turn.ExecutionTarget, bool, error) {
				return nil, false, nil
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		registerProjectTestTool(t, broker, "read_file", tools.RiskRead, false)
		req := brokerRequest("read_file", `{"path":"README.md"}`)
		req.PrincipalClass = principal.ClassOwner
		_, err = broker.Execute(t.Context(), req)
		if err == nil || !fault.HasCode(err, ResultPolicyDenied) {
			t.Fatalf("err = %v, want policy_denied (%s)", err, ErrorCodeProjectNoWorkspace)
		}
	})

	t.Run("general unconfined allows absolute path but rejects relative and project-only tools", func(t *testing.T) {
		broker, err := New(&Options{
			HostCapabilities: capabilitytest.All(t).Active(),
			Unconfined:       func(context.Context, principal.Class, turn.Origin) bool { return true },
			ProjectResolver: staticProjectResolver{resolve: func(context.Context, *ToolRequest) (*turn.ExecutionTarget, bool, error) {
				return nil, false, nil
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		registerProjectTestTool(t, broker, "read_file", tools.RiskRead, false)
		registerProjectTestTool(t, broker, "git_status", tools.RiskRead, false)

		absArgs, _ := json.Marshal(map[string]any{"path": absFile})
		reqAbs := brokerRequest("read_file", string(absArgs))
		reqAbs.PrincipalClass = principal.ClassOwner
		if _, err := broker.Execute(t.Context(), reqAbs); err != nil {
			t.Fatalf("general unconfined abs read_file failed: %v", err)
		}

		reqRel := brokerRequest("read_file", `{"path":"relative.txt"}`)
		reqRel.PrincipalClass = principal.ClassOwner
		if _, err := broker.Execute(t.Context(), reqRel); err == nil {
			t.Fatal("general unconfined relative path unexpectedly succeeded")
		}

		reqGit := brokerRequest("git_status", `{}`)
		reqGit.PrincipalClass = principal.ClassOwner
		_, err = broker.Execute(t.Context(), reqGit)
		if err == nil || !fault.HasCode(err, ResultPolicyDenied) {
			t.Fatalf("general unconfined git_status err = %v, want project_no_workspace", err)
		}
	})

	t.Run("zero folder project denies workspace tools even under unconfined while allowing non-workspace tools", func(t *testing.T) {
		broker, err := New(&Options{
			HostCapabilities: capabilitytest.All(t).Active(),
			Unconfined:       func(context.Context, principal.Class, turn.Origin) bool { return true },
			ProjectResolver: staticProjectResolver{resolve: func(context.Context, *ToolRequest) (*turn.ExecutionTarget, bool, error) {
				return &turn.ExecutionTarget{
					ProjectID:   "prj-empty",
					ProjectSlug: "notes",
					ProjectName: "Research Notes",
				}, true, nil
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		registerProjectTestTool(t, broker, "read_file", tools.RiskRead, false)
		registerProjectTestTool(t, broker, "web_search", tools.RiskRead, false)

		absArgs, _ := json.Marshal(map[string]any{"path": absFile})
		reqRead := brokerRequest("read_file", string(absArgs))
		reqRead.PrincipalClass = principal.ClassOwner
		_, err = broker.Execute(t.Context(), reqRead)
		if err == nil || !fault.HasCode(err, ResultPolicyDenied) || !strings.Contains(err.Error(), "no attached workspace folders") {
			t.Fatalf("unexpected zero folder error: %v", err)
		}

		reqSearch := brokerRequest("web_search", `{"query":"aura"}`)
		reqSearch.PrincipalClass = principal.ClassOwner
		if _, err := broker.Execute(t.Context(), reqSearch); err != nil {
			t.Fatalf("zero folder project web_search failed: %v", err)
		}
	})
}

func TestProjectReadOnlyAndApprovalDigestBinding(t *testing.T) {
	t.Parallel()
	docsDir := t.TempDir()
	codeDir := t.TempDir()
	siblingDir := t.TempDir()

	currentTarget := &turn.ExecutionTarget{
		ProjectID:   "prj-alpha",
		Mode:        turn.ExecutionTargetModeStation,
		ProjectSlug: "alpha",
		ProjectName: "Alpha",
		Folders: []turn.ResolvedProjectFolder{
			{ID: "fld-docs", Alias: "docs", Location: turn.ExecutionTargetModeStation, RootPath: docsDir, ReadOnly: true, IsPrimary: true, RootDigest: "d-docs"},
			{ID: "fld-code", Alias: "code", Location: turn.ExecutionTargetModeStation, RootPath: codeDir, ReadOnly: false, IsPrimary: false, RootDigest: "d-code"},
		},
	}

	var capturedPrompt *ApprovalPrompt
	approveNext := true
	promptCount := 0
	broker, err := New(&Options{
		HostCapabilities: capabilitytest.All(t).Active(),
		ProjectResolver: staticProjectResolver{resolve: func(context.Context, *ToolRequest) (*turn.ExecutionTarget, bool, error) {
			return currentTarget.Clone(), true, nil
		}},
		ApprovalDecider: func(_ context.Context, p *ApprovalPrompt) (bool, error) {
			promptCount++
			capturedPrompt = p
			return approveNext, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	registerProjectTestTool(t, broker, "write_file", tools.RiskChange, true)
	registerProjectTestTool(t, broker, "exec", tools.RiskChange, true)
	registerProjectTestTool(t, broker, "read_file", tools.RiskRead, false)

	t.Run("non-owner principal is denied with tool_tier_denied", func(t *testing.T) {
		req := brokerRequest("read_file", `{"path":"a.txt"}`)
		req.PrincipalClass = principal.ClassTrusted
		_, err := broker.Execute(t.Context(), req)
		if !fault.HasCode(err, ResultToolTierDenied) {
			t.Fatalf("err = %v, want tool_tier_denied", err)
		}
	})

	t.Run("write_file to read_only folder is rejected upfront with project_read_only", func(t *testing.T) {
		req := brokerRequest("write_file", `{"folder":"docs","path":"spec.md","content":"x"}`)
		req.PrincipalClass = principal.ClassOwner
		_, err := broker.Execute(t.Context(), req)
		if err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Fatalf("err = %v, want read-only rejection", err)
		}
	})

	t.Run("path outside all project folders is rejected", func(t *testing.T) {
		args, _ := json.Marshal(map[string]any{"path": filepath.Join(siblingDir, "escape.txt")})
		req := brokerRequest("read_file", string(args))
		req.PrincipalClass = principal.ClassOwner
		_, err := broker.Execute(t.Context(), req)
		if err == nil || !strings.Contains(err.Error(), "outside") {
			t.Fatalf("err = %v, want outside folders rejection", err)
		}
	})

	t.Run("exec on read_only folder is permitted to proceed to kernel sandbox and includes project approval lines", func(t *testing.T) {
		capturedPrompt = nil
		approveNext = true
		req := brokerRequest("exec", `{"folder":"docs","command":["cat","spec.md"]}`)
		req.PrincipalClass = principal.ClassOwner
		if _, err := broker.Execute(t.Context(), req); err != nil {
			t.Fatalf("exec on RO folder failed: %v", err)
		}
		if capturedPrompt == nil {
			t.Fatal("expected approval prompt")
		}
		for _, want := range []string{"Project: Alpha (alpha)", "Folder: docs (", "Access: Read-Only"} {
			if !strings.Contains(capturedPrompt.Arguments, want) {
				t.Errorf("prompt arguments missing %q:\n%s", want, capturedPrompt.Arguments)
			}
		}
	})

	t.Run("standing approval grant does not replay across folder widening or cross-project switch", func(t *testing.T) {
		req := brokerRequest("write_file", `{"folder":"code","path":"main.go","content":"package main"}`)
		req.PrincipalClass = principal.ClassOwner
		req.SessionID = "sess-grant"
		grant, err := broker.Grant(t.Context(), req, time.Minute)
		if err != nil {
			t.Fatalf("Grant: %v", err)
		}
		req.Approval = &grant
		promptCount = 0
		approveNext = false
		if _, err := broker.Execute(t.Context(), req); err != nil {
			t.Fatalf("granted execute failed: %v", err)
		}
		if promptCount != 0 {
			t.Fatalf("granted execute unexpectedly prompted %d times", promptCount)
		}

		currentTarget.Folders[0].ReadOnly = false
		promptCount = 0
		_, err = broker.Execute(t.Context(), req)
		if err == nil || !fault.HasCode(err, ResultPolicyDenied) || !strings.Contains(err.Error(), "grant request digest does not match") {
			t.Fatalf("folder widening must reject previous grant: err=%v prompts=%d", err, promptCount)
		}
	})
}

func TestProjectMultiEditGeneralAdminAndMultiRootReadOnly(t *testing.T) {
	t.Parallel()

	t.Run("general unconfined allows absolute multi_edit paths and rejects relative or empty edits", func(t *testing.T) {
		dir := t.TempDir()
		fileA := filepath.Join(dir, "a.txt")
		fileB := filepath.Join(dir, "b.txt")

		broker, err := New(&Options{
			HostCapabilities: capabilitytest.All(t).Active(),
			Unconfined:       func(context.Context, principal.Class, turn.Origin) bool { return true },
			ProjectResolver: staticProjectResolver{resolve: func(context.Context, *ToolRequest) (*turn.ExecutionTarget, bool, error) {
				return nil, false, nil
			}},
			ApprovalDecider: func(context.Context, *ApprovalPrompt) (bool, error) { return true, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		registerProjectTestTool(t, broker, "multi_edit", tools.RiskChange, true)

		absPayload, _ := json.Marshal(map[string]any{
			"edits": []map[string]any{
				{"path": fileA, "target": "old", "replacement": "new"},
				{"path": fileB, "target": "old", "replacement": "new"},
			},
		})
		reqAbs := brokerRequest("multi_edit", string(absPayload))
		reqAbs.PrincipalClass = principal.ClassOwner
		if _, err := broker.Execute(t.Context(), reqAbs); err != nil {
			t.Fatalf("general unconfined multi_edit with absolute paths failed: %v", err)
		}

		mixedPayload, _ := json.Marshal(map[string]any{
			"edits": []map[string]any{
				{"path": fileA, "target": "old", "replacement": "new"},
				{"path": "relative.txt", "target": "old", "replacement": "new"},
			},
		})
		reqMixed := brokerRequest("multi_edit", string(mixedPayload))
		reqMixed.PrincipalClass = principal.ClassOwner
		if _, err := broker.Execute(t.Context(), reqMixed); err == nil || !fault.HasCode(err, ResultPolicyDenied) {
			t.Fatalf("general unconfined multi_edit with relative edit err = %v, want policy_denied", err)
		}

		reqEmpty := brokerRequest("multi_edit", `{"edits":[]}`)
		reqEmpty.PrincipalClass = principal.ClassOwner
		if _, err := broker.Execute(t.Context(), reqEmpty); err == nil || !fault.HasCode(err, ResultPolicyDenied) {
			t.Fatalf("general unconfined multi_edit with empty edits err = %v, want policy_denied", err)
		}
	})

	t.Run("multi-root project rejects secondary read-only folder before approval prompt", func(t *testing.T) {
		codeDir := t.TempDir()
		docsDir := t.TempDir()
		testsDir := t.TempDir()

		currentTarget := &turn.ExecutionTarget{
			ProjectID:   "prj-multi",
			Mode:        turn.ExecutionTargetModeStation,
			ProjectSlug: "multi",
			ProjectName: "Multi",
			Folders: []turn.ResolvedProjectFolder{
				{ID: "fld-code", Alias: "code", Location: turn.ExecutionTargetModeStation, RootPath: codeDir, ReadOnly: false, IsPrimary: true, RootDigest: "d-code"},
				{ID: "fld-docs", Alias: "docs", Location: turn.ExecutionTargetModeStation, RootPath: docsDir, ReadOnly: true, IsPrimary: false, RootDigest: "d-docs"},
				{ID: "fld-tests", Alias: "tests", Location: turn.ExecutionTargetModeStation, RootPath: testsDir, ReadOnly: false, IsPrimary: false, RootDigest: "d-tests"},
			},
		}

		promptCount := 0
		broker, err := New(&Options{
			HostCapabilities: capabilitytest.All(t).Active(),
			ProjectResolver: staticProjectResolver{resolve: func(context.Context, *ToolRequest) (*turn.ExecutionTarget, bool, error) {
				return currentTarget.Clone(), true, nil
			}},
			ApprovalDecider: func(context.Context, *ApprovalPrompt) (bool, error) {
				promptCount++
				return true, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		registerProjectTestTool(t, broker, "multi_edit", tools.RiskChange, true)

		byAliasPayload, _ := json.Marshal(map[string]any{
			"edits": []map[string]any{
				{"folder": "code", "path": "main.go", "target": "a", "replacement": "b"},
				{"folder": "docs", "path": "spec.md", "target": "c", "replacement": "d"},
			},
		})
		reqByAlias := brokerRequest("multi_edit", string(byAliasPayload))
		reqByAlias.PrincipalClass = principal.ClassOwner
		_, err = broker.Execute(t.Context(), reqByAlias)
		if err == nil || !fault.HasCode(err, ResultPolicyDenied) || !strings.Contains(err.Error(), "read-only") {
			t.Fatalf("secondary RO folder by alias err = %v, want project_read_only", err)
		}
		if promptCount != 0 {
			t.Fatalf("secondary RO folder prompted %d times, want 0", promptCount)
		}

		byAbsPayload, _ := json.Marshal(map[string]any{
			"edits": []map[string]any{
				{"path": "main.go", "target": "a", "replacement": "b"},
				{"path": filepath.Join(docsDir, "spec.md"), "target": "c", "replacement": "d"},
			},
		})
		reqByAbs := brokerRequest("multi_edit", string(byAbsPayload))
		reqByAbs.PrincipalClass = principal.ClassOwner
		_, err = broker.Execute(t.Context(), reqByAbs)
		if err == nil || !fault.HasCode(err, ResultPolicyDenied) || !strings.Contains(err.Error(), "read-only") {
			t.Fatalf("secondary RO folder by absolute path err = %v, want project_read_only", err)
		}
		if promptCount != 0 {
			t.Fatalf("secondary RO folder by abs path prompted %d times, want 0", promptCount)
		}

		rwPayload, _ := json.Marshal(map[string]any{
			"edits": []map[string]any{
				{"folder": "code", "path": "main.go", "target": "a", "replacement": "b"},
				{"folder": "tests", "path": "main_test.go", "target": "c", "replacement": "d"},
			},
		})
		reqRW := brokerRequest("multi_edit", string(rwPayload))
		reqRW.PrincipalClass = principal.ClassOwner
		if _, err := broker.Execute(t.Context(), reqRW); err != nil {
			t.Fatalf("multi_edit across two RW folders failed: %v", err)
		}
		if promptCount != 1 {
			t.Fatalf("RW multi_edit prompted %d times, want 1", promptCount)
		}
	})

	t.Run("remote multi_edit rejects secondary read-only folder and mixed remote workspaces", func(t *testing.T) {
		promptCount := 0
		var routedAlias string
		remoteTarget := &turn.ExecutionTarget{
			ProjectID:   "proj_remote",
			ProjectName: "Remote Multi",
			Mode:        turn.ExecutionTargetModeNode,
			DeviceID:    "dev_1",
			Folders: []turn.ResolvedProjectFolder{
				{ID: "f_app", Alias: "app", Location: turn.ExecutionTargetModeNode, DeviceID: "dev_1", WorkspaceAlias: "ws_app", IsPrimary: true},
				{ID: "f_docs", Alias: "docs", Location: turn.ExecutionTargetModeNode, DeviceID: "dev_1", WorkspaceAlias: "ws_docs", ReadOnly: true},
				{ID: "f_extra", Alias: "extra", Location: turn.ExecutionTargetModeNode, DeviceID: "dev_1", WorkspaceAlias: "ws_extra"},
			},
		}
		broker, err := New(&Options{
			ProjectResolver: staticProjectResolver{resolve: func(context.Context, *ToolRequest) (*turn.ExecutionTarget, bool, error) {
				return remoteTarget.Clone(), true, nil
			}},
			RemoteExecutor: stubProjectRemoteExecutor{
				onExec: func(dec *RemoteTargetDecision) {
					routedAlias = dec.WorkspaceAlias
				},
			},
			ApprovalDecider: func(context.Context, *ApprovalPrompt) (bool, error) {
				promptCount++
				return true, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		registerProjectTestTool(t, broker, "multi_edit", tools.RiskChange, true)

		roPayload, _ := json.Marshal(map[string]any{
			"edits": []map[string]any{
				{"folder": "app", "path": "a.go", "target": "x", "replacement": "y"},
				{"folder": "docs", "path": "readme.md", "target": "a", "replacement": "b"},
			},
		})
		reqRO := brokerRequest("multi_edit", string(roPayload))
		reqRO.PrincipalClass = principal.ClassOwner
		_, err = broker.Execute(t.Context(), reqRO)
		if err == nil || !fault.HasCode(err, ResultPolicyDenied) || !strings.Contains(err.Error(), "read-only") {
			t.Fatalf("remote secondary RO multi_edit err = %v, want project_read_only", err)
		}
		if promptCount != 0 {
			t.Fatalf("remote RO multi_edit prompted %d times, want 0", promptCount)
		}

		mixedPayload, _ := json.Marshal(map[string]any{
			"edits": []map[string]any{
				{"folder": "app", "path": "a.go", "target": "x", "replacement": "y"},
				{"folder": "extra", "path": "b.go", "target": "x", "replacement": "y"},
			},
		})
		reqMixed := brokerRequest("multi_edit", string(mixedPayload))
		reqMixed.PrincipalClass = principal.ClassOwner
		_, err = broker.Execute(t.Context(), reqMixed)
		var np *NotPerformedError
		if err == nil || !fault.HasCode(err, ResultInvalidArgument) || !errors.As(err, &np) || np.Code != ErrorCodeProjectMixedWorkspaces {
			t.Fatalf("mixed remote workspaces err = %v, want %s", err, ErrorCodeProjectMixedWorkspaces)
		}
		if promptCount != 0 {
			t.Fatalf("mixed remote multi_edit prompted %d times, want 0", promptCount)
		}

		samePayload, _ := json.Marshal(map[string]any{
			"edits": []map[string]any{
				{"folder": "app", "path": "a.go", "target": "x", "replacement": "y"},
				{"folder": "app", "path": "b.go", "target": "x", "replacement": "y"},
			},
		})
		reqSame := brokerRequest("multi_edit", string(samePayload))
		reqSame.PrincipalClass = principal.ClassOwner
		if _, err := broker.Execute(t.Context(), reqSame); err != nil {
			t.Fatalf("same remote workspace multi_edit failed: %v", err)
		}
		if promptCount != 1 || routedAlias != "ws_app" {
			t.Fatalf("same remote workspace multi_edit promptCount=%d routedAlias=%q, want 1 and ws_app", promptCount, routedAlias)
		}
	})

	t.Run("multi_edit resolves and snapshots all touched station folders", func(t *testing.T) {
		dirCode := t.TempDir()
		dirTests := t.TempDir()
		dirExtra := t.TempDir()
		currentTarget := &turn.ExecutionTarget{
			ProjectID:   "proj_chk",
			ProjectName: "Checkpoint Multi",
			Mode:        turn.ExecutionTargetModeStation,
			Folders: []turn.ResolvedProjectFolder{
				{ID: "f_code", Alias: "code", Location: turn.ExecutionTargetModeStation, RootPath: dirCode, IsPrimary: true},
				{ID: "f_tests", Alias: "tests", Location: turn.ExecutionTargetModeStation, RootPath: dirTests},
				{ID: "f_extra", Alias: "extra", Location: turn.ExecutionTargetModeStation, RootPath: dirExtra},
			},
		}
		var captured [][]string
		broker, err := New(&Options{
			ProjectResolver: staticProjectResolver{resolve: func(context.Context, *ToolRequest) (*turn.ExecutionTarget, bool, error) {
				return currentTarget.Clone(), true, nil
			}},
			BeforeFirstWorkspaceMutation: func(_ context.Context, req *ToolRequest) error {
				targets := ResolveCheckpointTargets(req)
				ids := make([]string, 0, len(targets))
				for _, tgt := range targets {
					ids = append(ids, tgt.FolderID)
				}
				captured = append(captured, ids)
				return nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		registerProjectTestTool(t, broker, "multi_edit", tools.RiskChange, false)

		multiPayload, _ := json.Marshal(map[string]any{
			"edits": []map[string]any{
				{"folder": "code", "path": "a.go", "target": "1", "replacement": "2"},
				{"folder": "tests", "path": "b_test.go", "target": "1", "replacement": "2"},
			},
		})
		req1 := brokerRequest("multi_edit", string(multiPayload))
		req1.PrincipalClass = principal.ClassOwner
		req1.SessionID = "sess_chk_1"
		req1.TurnID = "turn_chk_1"
		if _, err := broker.Execute(t.Context(), req1); err != nil {
			t.Fatalf("first multi_edit failed: %v", err)
		}
		if len(captured) != 1 || len(captured[0]) != 2 || captured[0][0] != "f_code" || captured[0][1] != "f_tests" {
			t.Fatalf("first checkpoint targets = %v, want [[f_code f_tests]]", captured)
		}

		repeatCodePayload, _ := json.Marshal(map[string]any{
			"edits": []map[string]any{
				{"folder": "code", "path": "c.go", "target": "1", "replacement": "2"},
			},
		})
		req2 := brokerRequest("multi_edit", string(repeatCodePayload))
		req2.PrincipalClass = principal.ClassOwner
		req2.SessionID = "sess_chk_1"
		req2.TurnID = "turn_chk_1"
		if _, err := broker.Execute(t.Context(), req2); err != nil {
			t.Fatalf("repeat code multi_edit failed: %v", err)
		}
		if len(captured) != 1 {
			t.Fatalf("repeat call on already checkpointed folder triggered %d captures, want 1", len(captured))
		}

		extraPayload, _ := json.Marshal(map[string]any{
			"edits": []map[string]any{
				{"folder": "code", "path": "a.go", "target": "1", "replacement": "2"},
				{"folder": "extra", "path": "d.go", "target": "1", "replacement": "2"},
			},
		})
		req3 := brokerRequest("multi_edit", string(extraPayload))
		req3.PrincipalClass = principal.ClassOwner
		req3.SessionID = "sess_chk_1"
		req3.TurnID = "turn_chk_1"
		if _, err := broker.Execute(t.Context(), req3); err != nil {
			t.Fatalf("extra folder multi_edit failed: %v", err)
		}
		if len(captured) != 2 || len(captured[1]) != 2 || captured[1][1] != "f_extra" {
			t.Fatalf("third checkpoint targets = %v, want second hook with f_extra", captured)
		}
	})
}

type stubProjectRemoteExecutor struct {
	onExec func(dec *RemoteTargetDecision)
}

func (s stubProjectRemoteExecutor) EvaluateTarget(_ context.Context, req *ToolRequest, _ *tools.Definition) (RemoteTargetDecision, error) {
	return RemoteTargetDecision{
		Routed:                  true,
		DeviceID:                req.ExecutionTarget.DeviceID,
		WorkspaceAlias:          req.ExecutionTarget.WorkspaceAlias,
		ExecutionManifestSHA256: "sha-exec",
	}, nil
}

func (s stubProjectRemoteExecutor) ExecuteRemote(_ context.Context, _ *ToolRequest, dec *RemoteTargetDecision, _ approval.Constraints) (ToolResult, error) {
	if s.onExec != nil {
		s.onExec(dec)
	}
	return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
}
