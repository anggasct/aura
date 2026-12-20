package toolbroker

import (
	"context"
	"encoding/json"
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
