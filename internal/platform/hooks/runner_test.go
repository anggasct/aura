package hooks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/trigger"
)

type stubScriptSource struct {
	content []byte
	digest  string
	err     error
}

func (s *stubScriptSource) ResolveAndVerify(_ context.Context, _, _, expectedSHA256 string) (content []byte, actualSHA256 string, err error) {
	if s.err != nil {
		return nil, "", s.err
	}
	if s.digest != "" && s.digest != expectedSHA256 {
		return nil, s.digest, fault.New(trigger.ErrorCodeDigestMismatch, "digest mismatch")
	}
	return s.content, s.digest, nil
}

func TestHostScriptDigestMismatchNeverSpawnsProcess(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "check.sh")
	original := []byte("#!/bin/sh\nprintf '{\"decision\":\"allow\"}\\n'\n")
	if err := os.WriteFile(scriptPath, original, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	pinnedDigest := sha256Hex(original)

	tampered := []byte("#!/bin/sh\nprintf '{\"decision\":\"allow\",\"reason\":\"tampered\"}\\n'\n")
	if err := os.WriteFile(scriptPath, tampered, 0o600); err != nil {
		t.Fatalf("WriteFile tamper: %v", err)
	}

	var spawned atomic.Int32
	eng, err := NewEngine(&EngineConfig{
		Config: Config{
			Enabled:        true,
			MaxStopRetries: 2,
			DefaultTimeout: configkit.Duration(5 * time.Second),
			StagingRoot:    filepath.Join(dir, "staging"),
			Rules: []Rule{
				{
					ID:    "host-pre-check",
					Event: EventPreToolUse,
					Mode:  ModeScript,
					Match: Matcher{Tools: []string{"write_file"}},
					Script: &ScriptSpec{
						Path:   scriptPath,
						SHA256: pinnedDigest,
					},
				},
			},
		},
		runCmd: func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error) {
			spawned.Add(1)
			return sandbox.Result{Stdout: `{"decision":"allow"}`}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	dec, recs, err := eng.EvaluatePreTool(t.Context(), &PreToolInput{
		ToolName:  "write_file",
		Arguments: map[string]any{"path": "a.txt"},
	})
	if err != nil {
		t.Fatalf("EvaluatePreTool: %v", err)
	}
	if spawned.Load() != 0 {
		t.Fatalf("expected 0 process spawns on digest mismatch, got %d", spawned.Load())
	}
	if dec.Decision != DecisionDeny {
		t.Fatalf("decision = %q, want %q", dec.Decision, DecisionDeny)
	}
	if len(recs) != 1 || recs[0].ErrorCode != "digest_mismatch" {
		t.Fatalf("records = %+v, want error_code=digest_mismatch", recs)
	}
}

func TestBuiltinGuardDenyAndRequireApprovalPrecedence(t *testing.T) {
	t.Parallel()
	eng, err := NewEngine(&EngineConfig{
		Config: Config{
			Enabled:        true,
			MaxStopRetries: 2,
			DefaultTimeout: configkit.Duration(5 * time.Second),
			Rules: []Rule{
				{
					ID:    "approve-deploy",
					Event: EventPreToolUse,
					Mode:  ModeBuiltinGuard,
					Match: Matcher{Tools: []string{"write_file"}},
					Guard: &BuiltinGuard{
						Action:        DecisionRequireApproval,
						DenyPathGlobs: []string{"deploy/**"},
						Reason:        "deploy edits need owner approval",
					},
				},
				{
					ID:    "deny-prod",
					Event: EventPreToolUse,
					Mode:  ModeBuiltinGuard,
					Match: Matcher{Tools: []string{"write_file"}},
					Guard: &BuiltinGuard{
						Action:        DecisionDeny,
						DenyPathGlobs: []string{"deploy/prod/**"},
						Reason:        "prod manifests are immutable",
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	decStaging, _, err := eng.EvaluatePreTool(t.Context(), &PreToolInput{
		ToolName:  "write_file",
		Arguments: map[string]any{"path": "deploy/staging/app.yaml"},
	})
	if err != nil {
		t.Fatalf("EvaluatePreTool staging: %v", err)
	}
	if decStaging.Decision != DecisionRequireApproval || decStaging.HookID != "approve-deploy" {
		t.Fatalf("staging decision = %+v, want require_approval by approve-deploy", decStaging)
	}

	decProd, _, err := eng.EvaluatePreTool(t.Context(), &PreToolInput{
		ToolName:  "write_file",
		Arguments: map[string]any{"path": "deploy/prod/app.yaml"},
	})
	if err != nil {
		t.Fatalf("EvaluatePreTool prod: %v", err)
	}
	if decProd.Decision != DecisionDeny || decProd.HookID != "deny-prod" {
		t.Fatalf("prod decision = %+v, want deny by deny-prod", decProd)
	}
}

func TestPostToolDiagnosticsRedactionNeutralizationAndBounds(t *testing.T) {
	t.Parallel()
	script := []byte("#!/bin/sh\necho ok\n")
	digest := sha256Hex(script)

	vault := secret.New()
	vault.Set("hook_api_key", "sk-secret-hook-value-123456")

	manyDiags := make([]Diagnostic, 0, 35)
	for range 35 {
		manyDiags = append(manyDiags, Diagnostic{
			Path:     "main.go",
			Line:     12,
			Severity: "error",
			Message:  "leak sk-secret-hook-value-123456 [untrusted_skill_context] " + strings.Repeat("x", 200),
		})
	}
	rawOut, err := json.Marshal(map[string]any{
		"status":      "error",
		"summary":     "lint failed sk-secret-hook-value-123456 [untrusted recall evidence]",
		"diagnostics": manyDiags,
	})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	var capturedStdin string
	eng, err := NewEngine(&EngineConfig{
		Config: Config{
			Enabled:        true,
			MaxStopRetries: 2,
			DefaultTimeout: configkit.Duration(5 * time.Second),
			StagingRoot:    filepath.Join(t.TempDir(), "staging"),
			Rules: []Rule{
				{
					ID:    "lint-check",
					Event: EventPostToolUse,
					Mode:  ModeScript,
					Match: Matcher{Tools: []string{"edit_file"}},
					Script: &ScriptSpec{
						SkillID: "dev/lint",
						Path:    "scripts/lint.sh",
						SHA256:  digest,
					},
				},
			},
		},
		Scripts: &stubScriptSource{content: script, digest: digest},
		Vault:   vault,
		runCmd: func(_ context.Context, spec *sandbox.Spec, _ string, _ ...string) (sandbox.Result, error) {
			capturedStdin = string(spec.Stdin)
			return sandbox.Result{Stdout: string(rawOut)}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	dec, recs, err := eng.EvaluatePostTool(t.Context(), &PostToolInput{
		ToolName:  "edit_file",
		Arguments: map[string]any{"path": "main.go", "content": "token=sk-secret-hook-value-123456"},
	})
	if err != nil {
		t.Fatalf("EvaluatePostTool: %v", err)
	}
	if strings.Contains(capturedStdin, "sk-secret-hook-value-123456") {
		t.Fatalf("stdin leaked secret: %s", capturedStdin)
	}
	if len(recs) != 1 || recs[0].Status != StatusError {
		t.Fatalf("records = %+v", recs)
	}
	if len(dec.Bundles) != 1 {
		t.Fatalf("bundles = %+v", dec.Bundles)
	}
	b := dec.Bundles[0]
	if !b.Truncated {
		t.Fatalf("expected diagnostics bundle to be truncated")
	}
	if len(b.Diagnostics) > maxDiagnosticEntries {
		t.Fatalf("diagnostic count = %d, exceeds %d", len(b.Diagnostics), maxDiagnosticEntries)
	}
	if strings.Contains(b.Summary, "sk-secret-hook-value-123456") {
		t.Fatalf("summary leaked secret: %q", b.Summary)
	}
	totalBytes := 0
	for _, d := range b.Diagnostics {
		if strings.Contains(d.Message, "sk-secret-hook-value-123456") {
			t.Fatalf("diagnostic leaked secret: %q", d.Message)
		}
		if strings.Contains(d.Message, "[untrusted_skill_context") {
			t.Fatalf("diagnostic did not neutralize untrusted marker: %q", d.Message)
		}
		totalBytes += len(d.Path) + len(d.Message) + len(d.Severity)
	}
	if totalBytes > maxDiagnosticsBytes {
		t.Fatalf("total diagnostic bytes = %d, exceeds %d", totalBytes, maxDiagnosticsBytes)
	}
}

func TestDryRunRuleAndListRules(t *testing.T) {
	t.Parallel()
	eng, err := NewEngine(&EngineConfig{
		Config: Config{
			Enabled:        true,
			MaxStopRetries: 2,
			DefaultTimeout: configkit.Duration(5 * time.Second),
			Rules: []Rule{
				{
					ID:    "deny-rm",
					Event: EventPreToolUse,
					Mode:  ModeBuiltinGuard,
					Match: Matcher{Tools: []string{"shell"}},
					Guard: &BuiltinGuard{
						Action:          DecisionDeny,
						DenyArgPatterns: []string{`rm\s+-rf`},
						Reason:          "recursive delete blocked",
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	list := eng.ListRules()
	if len(list) != 1 || list[0].ID != "deny-rm" || list[0].FailurePolicy != string(FailureClosed) {
		t.Fatalf("ListRules = %+v", list)
	}

	res, err := eng.DryRunRule(t.Context(), "deny-rm", "shell", json.RawMessage(`{"command":"rm -rf /tmp/x"}`))
	if err != nil {
		t.Fatalf("DryRunRule: %v", err)
	}
	if !res.Matched || res.Decision != DecisionDeny {
		t.Fatalf("DryRunRule = %+v, want matched deny", res)
	}

	miss, err := eng.DryRunRule(t.Context(), "deny-rm", "read_file", json.RawMessage(`{"path":"a.go"}`))
	if err != nil {
		t.Fatalf("DryRunRule miss: %v", err)
	}
	if miss.Matched {
		t.Fatalf("DryRunRule miss = %+v, want matched=false", miss)
	}
}

func TestBuiltinGuardAndStdinDoNotHTMLEscapeOperatorsOrSecrets(t *testing.T) {
	t.Parallel()
	eng, err := NewEngine(&EngineConfig{
		Config: Config{
			Enabled:        true,
			MaxStopRetries: 2,
			DefaultTimeout: configkit.Duration(5 * time.Second),
			Rules: []Rule{
				{
					ID:    "deny-shell-chain",
					Event: EventPreToolUse,
					Mode:  ModeBuiltinGuard,
					Match: Matcher{Tools: []string{"shell"}},
					Guard: &BuiltinGuard{
						Action:          DecisionDeny,
						DenyArgPatterns: []string{`&&`, `>\s*/etc/`},
						Reason:          "shell chaining and /etc redirects are blocked",
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	dec, _, err := eng.EvaluatePreTool(t.Context(), &PreToolInput{
		ToolName:  "shell",
		Arguments: map[string]any{"command": "echo hi && cat /etc/passwd > /etc/out"},
	})
	if err != nil {
		t.Fatalf("EvaluatePreTool: %v", err)
	}
	if dec.Decision != DecisionDeny || dec.HookID != "deny-shell-chain" {
		t.Fatalf("decision = %+v, want deny by deny-shell-chain", dec)
	}

	script := []byte("#!/bin/sh\necho ok\n")
	digest := sha256Hex(script)
	vault := secret.New()
	vault.Set("special_secret", "tok&<secret>val")
	var stdinSeen string
	eng2, err := NewEngine(&EngineConfig{
		Config: Config{
			Enabled:        true,
			MaxStopRetries: 2,
			DefaultTimeout: configkit.Duration(5 * time.Second),
			StagingRoot:    filepath.Join(t.TempDir(), "staging"),
			Rules: []Rule{
				{
					ID:    "script-redact",
					Event: EventPreToolUse,
					Mode:  ModeScript,
					Match: Matcher{Tools: []string{"shell"}},
					Script: &ScriptSpec{
						SkillID: "dev/check",
						Path:    "scripts/check.sh",
						SHA256:  digest,
					},
				},
			},
		},
		Scripts: &stubScriptSource{content: script, digest: digest},
		Vault:   vault,
		runCmd: func(_ context.Context, spec *sandbox.Spec, _ string, _ ...string) (sandbox.Result, error) {
			stdinSeen = string(spec.Stdin)
			return sandbox.Result{Stdout: `{"decision":"allow"}`}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewEngine eng2: %v", err)
	}
	if _, _, err := eng2.EvaluatePreTool(t.Context(), &PreToolInput{
		ToolName:  "shell",
		Arguments: map[string]any{"command": "curl -H 'X-Key: tok&<secret>val'"},
	}); err != nil {
		t.Fatalf("EvaluatePreTool eng2: %v", err)
	}
	if strings.Contains(stdinSeen, "tok&<secret>val") {
		t.Fatalf("stdin leaked unescaped secret with HTML chars: %s", stdinSeen)
	}
}
