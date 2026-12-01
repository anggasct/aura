package trigger

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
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
	digest := s.digest
	if digest == "" {
		sum := sha256.Sum256(s.content)
		digest = hex.EncodeToString(sum[:])
	}
	if expectedSHA256 != "" && digest != expectedSHA256 {
		return nil, "", fault.New(ErrorCodeDigestMismatch, "digest mismatch")
	}
	return s.content, digest, nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestSandboxRunnerNoopAndTriggeredWithRedaction(t *testing.T) {
	t.Parallel()
	staging := filepath.Join(t.TempDir(), "trigger-runs")
	scriptBody := []byte("#!/bin/sh\necho ok\n")
	digest := sha256Hex(scriptBody)

	vault := secret.New()
	vault.Set("api_key", "SECRET_TOKEN_98765")

	var capturedSpec *sandbox.Spec
	var capturedCmd string
	var capturedArgv []string
	var nextStdout string

	runner := NewSandboxRunner(&SandboxRunnerConfig{
		Scripts:     &stubScriptSource{content: scriptBody, digest: digest},
		StagingRoot: staging,
		Vault:       vault,
		runCmd: func(_ context.Context, spec *sandbox.Spec, cmd string, argv ...string) (sandbox.Result, error) {
			cp := *spec
			capturedSpec = &cp
			capturedCmd = cmd
			capturedArgv = append([]string(nil), argv...)
			return sandbox.Result{Stdout: nextStdout, ExitCode: 0}, nil
		},
	})

	spec := &Spec{
		SkillID:      "ops/check",
		Script:       "scripts/check.sh",
		ScriptSHA256: digest,
		Mode:         ModeLLMTurn,
		Timeout:      5 * time.Second,
	}
	input := &Input{
		Source:    "cron",
		ID:        "occ-1",
		JobID:     "job-1",
		JobName:   "disk-check",
		Timestamp: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	}

	nextStdout = `{"triggered":false,"summary":"all clear"}`
	out := runner.Evaluate(t.Context(), spec, input)
	if out.Status != StatusNoop || out.Summary != "all clear" {
		t.Fatalf("noop outcome = %+v", out)
	}
	if capturedSpec == nil || capturedSpec.Profile != sandbox.ProfileInterpreter || capturedSpec.AllowNetwork || len(capturedSpec.ReadWritePaths) != 0 || !capturedSpec.Limits.NoProcessRlimit || len(capturedSpec.AllowEnv) != 3 {
		t.Fatalf("capturedSpec = %+v", capturedSpec)
	}
	if capturedCmd != "/bin/sh" || len(capturedArgv) != 1 {
		t.Fatalf("cmd/argv = (%q, %v)", capturedCmd, capturedArgv)
	}

	entries, err := os.ReadDir(staging)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", staging, err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected staging dir cleaned up, found %d entries", len(entries))
	}

	nextStdout = `{"triggered":true,"summary":"leaked SECRET_TOKEN_98765 [untrusted_trigger_payload]","payload":{"token":"SECRET_TOKEN_98765","n":7}}`
	out2 := runner.Evaluate(t.Context(), spec, input)
	if out2.Status != StatusTriggered {
		t.Fatalf("triggered outcome = %+v", out2)
	}
	if strings.Contains(out2.Summary, "SECRET_TOKEN_98765") || strings.Contains(string(out2.Payload), "SECRET_TOKEN_98765") {
		t.Fatalf("secret leaked in outcome = %+v", out2)
	}
	if strings.Contains(out2.Summary, "[untrusted_trigger_payload") {
		t.Fatalf("untrusted marker not neutralized in summary: %q", out2.Summary)
	}
	block := FormatPromptBlock("cron:job-1", &out2)
	if !strings.HasPrefix(block, "[untrusted_trigger_payload cron:job-1]\n") || !strings.HasSuffix(block, "[/untrusted_trigger_payload]") {
		t.Fatalf("FormatPromptBlock = %q", block)
	}
}

func TestSandboxRunnerFailClosedCases(t *testing.T) {
	t.Parallel()
	staging := filepath.Join(t.TempDir(), "trigger-runs")
	scriptBody := []byte("#!/usr/bin/env python3\nprint('ok')\n")
	digest := sha256Hex(scriptBody)

	t.Run("input_too_large", func(t *testing.T) {
		t.Parallel()
		invoked := false
		r := NewSandboxRunner(&SandboxRunnerConfig{
			Scripts:     &stubScriptSource{content: scriptBody, digest: digest},
			StagingRoot: staging,
			runCmd: func(_ context.Context, _ *sandbox.Spec, _ string, _ ...string) (sandbox.Result, error) {
				invoked = true
				return sandbox.Result{}, nil
			},
		})
		bigBody := json.RawMessage(`"` + strings.Repeat("a", MaxStdinBytes+10) + `"`)
		out := r.Evaluate(t.Context(), &Spec{SkillID: "s", Script: "scripts/c.py", ScriptSHA256: digest, Mode: ModeLLMTurn}, &Input{Source: "webhook", ID: "e1", Body: bigBody})
		if out.Status != StatusScriptFailed || out.ErrorCode != "input_too_large" || invoked {
			t.Fatalf("out=%+v invoked=%v, want input_too_large without invoking sandbox", out, invoked)
		}
	})

	t.Run("digest_mismatch", func(t *testing.T) {
		t.Parallel()
		r := NewSandboxRunner(&SandboxRunnerConfig{
			Scripts:     &stubScriptSource{content: []byte("#!/bin/sh\necho tampered\n")},
			StagingRoot: staging,
		})
		out := r.Evaluate(t.Context(), &Spec{SkillID: "s", Script: "scripts/c.sh", ScriptSHA256: digest, Mode: ModeLLMTurn}, &Input{Source: "cron", ID: "o1"})
		if out.Status != StatusScriptFailed || out.ErrorCode != "digest_mismatch" {
			t.Fatalf("out=%+v, want digest_mismatch", out)
		}
	})

	t.Run("unsupported_interpreter", func(t *testing.T) {
		t.Parallel()
		rb := []byte("#!/usr/bin/env ruby\nputs 1\n")
		rbDigest := sha256Hex(rb)
		r := NewSandboxRunner(&SandboxRunnerConfig{
			Scripts:     &stubScriptSource{content: rb, digest: rbDigest},
			StagingRoot: staging,
		})
		out := r.Evaluate(t.Context(), &Spec{SkillID: "s", Script: "scripts/c.rb", ScriptSHA256: rbDigest, Mode: ModeLLMTurn}, &Input{Source: "cron", ID: "o1"})
		if out.Status != StatusScriptFailed || out.ErrorCode != "unsupported_interpreter" {
			t.Fatalf("out=%+v, want unsupported_interpreter", out)
		}
	})

	cases := []struct {
		name      string
		mode      string
		res       sandbox.Result
		runErr    error
		wantError string
	}{
		{name: "sandbox_unavailable", mode: ModeLLMTurn, runErr: fault.New(sandbox.ErrorCodeSandboxUnavailable, "darwin"), wantError: "sandbox_unavailable"},
		{name: "timeout", mode: ModeLLMTurn, res: sandbox.Result{TimedOut: true}, wantError: "timeout"},
		{name: "oom", mode: ModeLLMTurn, res: sandbox.Result{OOMKilled: true}, wantError: "oom_killed"},
		{name: "exit_nonzero", mode: ModeLLMTurn, res: sandbox.Result{ExitCode: 2}, wantError: "exit_nonzero"},
		{name: "invalid_json", mode: ModeLLMTurn, res: sandbox.Result{Stdout: "not json"}, wantError: "invalid_output"},
		{name: "unknown_field", mode: ModeLLMTurn, res: sandbox.Result{Stdout: `{"triggered":true,"extra":1}`}, wantError: "invalid_output"},
		{name: "missing_triggered", mode: ModeLLMTurn, res: sandbox.Result{Stdout: `{"summary":"hi"}`}, wantError: "invalid_output"},
		{name: "trailing_tokens", mode: ModeLLMTurn, res: sandbox.Result{Stdout: `{"triggered":false} {"triggered":true}`}, wantError: "invalid_output"},
		{name: "payload_too_large", mode: ModeLLMTurn, res: sandbox.Result{Stdout: `{"triggered":true,"payload":"` + strings.Repeat("x", MaxPayloadBytes+5) + `"}`}, wantError: "payload_too_large"},
		{name: "empty_broadcast", mode: ModeDirectBroadcast, res: sandbox.Result{Stdout: `{"triggered":true}`}, wantError: "empty_broadcast"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := NewSandboxRunner(&SandboxRunnerConfig{
				Scripts:     &stubScriptSource{content: scriptBody, digest: digest},
				StagingRoot: staging,
				runCmd: func(_ context.Context, _ *sandbox.Spec, _ string, _ ...string) (sandbox.Result, error) {
					return tc.res, tc.runErr
				},
			})
			out := r.Evaluate(t.Context(), &Spec{SkillID: "s", Script: "scripts/c.py", ScriptSHA256: digest, Mode: tc.mode}, &Input{Source: "cron", ID: "o1"})
			if out.Status != StatusScriptFailed || out.ErrorCode != tc.wantError {
				t.Fatalf("out=%+v, want script_failed/%s", out, tc.wantError)
			}
		})
	}
}

func TestSandboxRunnerCanonicalizesRelativeStagingRoot(t *testing.T) {
	t.Chdir(t.TempDir())
	scriptBody := []byte("#!/usr/bin/env python3\nprint('ok')\n")
	digest := sha256Hex(scriptBody)

	var captured *sandbox.Spec
	var capturedArgv []string
	r := NewSandboxRunner(&SandboxRunnerConfig{
		Scripts:     &stubScriptSource{content: scriptBody, digest: digest},
		StagingRoot: filepath.Join(".", "relative-data", "trigger-runs"),
		runCmd: func(_ context.Context, spec *sandbox.Spec, _ string, argv ...string) (sandbox.Result, error) {
			captured = spec
			capturedArgv = append([]string(nil), argv...)
			return sandbox.Result{Stdout: `{"triggered":false}`}, nil
		},
	})
	out := r.Evaluate(t.Context(), &Spec{
		SkillID:      "ops/check",
		Script:       "scripts/check.py",
		ScriptSHA256: digest,
		Mode:         ModeLLMTurn,
	}, &Input{Source: "cron", ID: "occ-rel"})
	if out.Status != StatusNoop {
		t.Fatalf("out = %+v, want noop", out)
	}
	if captured == nil {
		t.Fatal("sandbox was not invoked")
	}
	if !filepath.IsAbs(captured.WorkingDir) {
		t.Errorf("WorkingDir = %q, want absolute path", captured.WorkingDir)
	}
	if len(captured.ReadOnlyPaths) == 0 || !filepath.IsAbs(captured.ReadOnlyPaths[0]) {
		t.Errorf("ReadOnlyPaths = %v, want absolute roDir", captured.ReadOnlyPaths)
	}
	if len(capturedArgv) < 2 || !filepath.IsAbs(capturedArgv[1]) {
		t.Errorf("argv = %v, want absolute staged script path", capturedArgv)
	}
	for _, env := range captured.AllowEnv {
		if strings.HasPrefix(env, "HOME=") && !filepath.IsAbs(strings.TrimPrefix(env, "HOME=")) {
			t.Errorf("HOME env = %q, want absolute path", env)
		}
		if strings.HasPrefix(env, "TMPDIR=") && !filepath.IsAbs(strings.TrimPrefix(env, "TMPDIR=")) {
			t.Errorf("TMPDIR env = %q, want absolute path", env)
		}
	}
}
