//go:build linux && integration

package trigger

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/sandbox"
)

func TestMain(m *testing.M) {
	if sandbox.IsChild(os.Args) {
		os.Exit(sandbox.RunChild())
	}
	os.Exit(m.Run())
}

func TestSandboxRunnerRealLinuxSandbox(t *testing.T) {
	t.Parallel()
	staging := filepath.Join(t.TempDir(), "trigger-runs")
	noopScript := []byte("#!/bin/sh\ncat >/dev/null\nprintf '{\"triggered\":false,\"summary\":\"quiet\"}\\n'\n")
	noopDigest := sha256Hex(noopScript)

	runner := NewSandboxRunner(&SandboxRunnerConfig{
		Scripts:     &stubScriptSource{content: noopScript, digest: noopDigest},
		StagingRoot: staging,
	})
	out := runner.Evaluate(t.Context(), &Spec{
		SkillID:      "ops/noop",
		Script:       "scripts/check.sh",
		ScriptSHA256: noopDigest,
		Mode:         ModeLLMTurn,
		Timeout:      5 * time.Second,
	}, &Input{
		Source:    "cron",
		ID:        "occ-linux-1",
		Timestamp: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	})
	if out.Status != StatusNoop || out.Summary != "quiet" {
		t.Fatalf("real linux noop outcome = %+v", out)
	}

	trigScript := []byte("#!/bin/sh\ncat >/dev/null\nprintf '{\"triggered\":true,\"summary\":\"disk high\",\"payload\":{\"pct\":92}}\\n'\n")
	trigDigest := sha256Hex(trigScript)
	runner2 := NewSandboxRunner(&SandboxRunnerConfig{
		Scripts:     &stubScriptSource{content: trigScript, digest: trigDigest},
		StagingRoot: staging,
	})
	out2 := runner2.Evaluate(t.Context(), &Spec{
		SkillID:      "ops/trig",
		Script:       "scripts/check.sh",
		ScriptSHA256: trigDigest,
		Mode:         ModeDirectBroadcast,
		Timeout:      5 * time.Second,
	}, &Input{
		Source:    "cron",
		ID:        "occ-linux-2",
		Timestamp: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	})
	if out2.Status != StatusTriggered || out2.Summary != "disk high" || string(out2.Payload) != `{"pct":92}` {
		t.Fatalf("real linux triggered outcome = %+v", out2)
	}

	entries, err := os.ReadDir(staging)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", staging, err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected staging dir empty after runs, found %d", len(entries))
	}
}
