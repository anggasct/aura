//go:build linux

package shellexec

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestMultiRootLandlockSpecPlanMixedAndReadOnly(t *testing.T) {
	t.Parallel()
	docsDir := t.TempDir()
	specsDir := t.TempDir()
	codeDir := t.TempDir()

	mixedReq := &toolbroker.ToolRequest{
		ToolName:       "exec",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		ExecutionTarget: &turn.ExecutionTarget{
			ProjectID: "prj-mixed",
			Mode:      turn.ExecutionTargetModeStation,
			Folders: []turn.ResolvedProjectFolder{
				{ID: "fld-docs", Alias: "docs", Location: turn.ExecutionTargetModeStation, RootPath: docsDir, ReadOnly: true, IsPrimary: true},
				{ID: "fld-specs", Alias: "specs", Location: turn.ExecutionTargetModeStation, RootPath: specsDir, ReadOnly: true, IsPrimary: false},
				{ID: "fld-code", Alias: "code", Location: turn.ExecutionTargetModeStation, RootPath: codeDir, ReadOnly: false, IsPrimary: false},
			},
		},
	}
	plan, err := resolveExecWorkspacePlan(mixedReq, &arguments{}, false, &Options{})
	if err != nil {
		t.Fatalf("resolveExecWorkspacePlan(mixed): %v", err)
	}
	if plan.profile != sandbox.ProfileBase || !plan.workingDirReadOnly || plan.workDir != docsDir {
		t.Fatalf("mixed plan = %+v, want ProfileBase + WorkingDirReadOnly=true + cwd=%s", plan, docsDir)
	}
	if !slices.Contains(plan.readOnlyPaths, specsDir) || !slices.Contains(plan.readWritePaths, codeDir) {
		t.Fatalf("mixed paths ro=%v rw=%v", plan.readOnlyPaths, plan.readWritePaths)
	}

	allROReq := &toolbroker.ToolRequest{
		ToolName:       "exec",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		ExecutionTarget: &turn.ExecutionTarget{
			ProjectID: "prj-ro",
			Mode:      turn.ExecutionTargetModeStation,
			Folders: []turn.ResolvedProjectFolder{
				{ID: "fld-docs", Alias: "docs", Location: turn.ExecutionTargetModeStation, RootPath: docsDir, ReadOnly: true, IsPrimary: true},
			},
		},
	}
	roPlan, err := resolveExecWorkspacePlan(allROReq, &arguments{}, false, &Options{})
	if err != nil {
		t.Fatalf("resolveExecWorkspacePlan(allRO): %v", err)
	}
	if roPlan.profile != sandbox.ProfileReadOnly || !roPlan.workingDirReadOnly {
		t.Fatalf("allRO plan = %+v, want ProfileReadOnly + WorkingDirReadOnly=true", roPlan)
	}
}

func TestMultiRootLandlockMixedReadOnlyAndReadWrite(t *testing.T) {
	t.Parallel()
	primitives, err := sandbox.Negotiate()
	if err != nil || !primitives.Landlock || !primitives.CgroupV2 || !primitives.Seccomp {
		t.Skipf("mandatory kernel containment primitives unavailable on this host: %v (%+v)", err, primitives)
	}

	docsDir := t.TempDir()
	codeDir := t.TempDir()
	siblingProjectDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(docsDir, "spec.txt"), []byte("docs-spec-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(siblingProjectDir, "secret.txt"), []byte("project-b-secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	adapter, err := NewAdapter(&Options{
		Timeout:        10 * time.Second,
		MaxStdoutBytes: 16384,
		MaxStderrBytes: 16384,
	})
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}

	target := &turn.ExecutionTarget{
		ProjectID:   "prj-mixed",
		Mode:        turn.ExecutionTargetModeStation,
		ProjectSlug: "mixed",
		ProjectName: "Mixed Project",
		Folders: []turn.ResolvedProjectFolder{
			{ID: "fld-docs", Alias: "docs", Location: turn.ExecutionTargetModeStation, RootPath: docsDir, ReadOnly: true, IsPrimary: true},
			{ID: "fld-code", Alias: "code", Location: turn.ExecutionTargetModeStation, RootPath: codeDir, ReadOnly: false, IsPrimary: false},
		},
	}

	type execOut struct {
		ExitCode int    `json:"exit_code"`
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
	}
	runExec := func(t *testing.T, cmd string) execOut {
		t.Helper()
		rawArgs, err := json.Marshal(map[string]any{
			"command": []string{cmd},
			"shell":   true,
		})
		if err != nil {
			t.Fatalf("Marshal args: %v", err)
		}
		res, execErr := adapter(context.Background(), &toolbroker.ToolRequest{
			ToolName:        "exec",
			ToolVersion:     "v1",
			PrincipalID:     principal.OwnerID,
			PrincipalClass:  principal.ClassOwner,
			Origin:          turn.OriginApp,
			Arguments:       rawArgs,
			ExecutionTarget: target.Clone(),
		}, approval.Constraints{})
		if execErr != nil {
			t.Fatalf("exec(%q): %v", cmd, execErr)
		}
		var out execOut
		if uErr := json.Unmarshal(res.Output, &out); uErr != nil {
			t.Fatalf("decode exec output: %v (%s)", uErr, res.Output)
		}
		return out
	}

	readDocs := runExec(t, "cat spec.txt")
	if readDocs.ExitCode != 0 || !strings.Contains(readDocs.Stdout, "docs-spec-content") {
		t.Fatalf("reading RO primary docs failed: %+v", readDocs)
	}

	writeCode := runExec(t, "printf 'ok' > "+filepath.Join(codeDir, "out.txt"))
	if writeCode.ExitCode != 0 {
		t.Fatalf("writing RW sibling code failed: %+v", writeCode)
	}
	written, err := os.ReadFile(filepath.Join(codeDir, "out.txt"))
	if err != nil || string(written) != "ok" {
		t.Fatalf("code/out.txt = %q (%v), want ok", written, err)
	}

	writeDocs := runExec(t, "printf 'bad' > "+filepath.Join(docsDir, "evil.txt"))
	if writeDocs.ExitCode == 0 {
		t.Fatalf("writing RO primary docs unexpectedly succeeded: %+v", writeDocs)
	}
	if _, statErr := os.Stat(filepath.Join(docsDir, "evil.txt")); statErr == nil {
		t.Fatal("RO primary docs/evil.txt was created")
	}

	readSibling := runExec(t, "cat "+filepath.Join(siblingProjectDir, "secret.txt"))
	if readSibling.ExitCode == 0 || strings.Contains(readSibling.Stdout, "project-b-secret") {
		t.Fatalf("reading unrelated Project B dir unexpectedly succeeded: %+v", readSibling)
	}

	writeSibling := runExec(t, "printf 'bad' > "+filepath.Join(siblingProjectDir, "escape.txt"))
	if writeSibling.ExitCode == 0 {
		t.Fatalf("writing unrelated Project B dir unexpectedly succeeded: %+v", writeSibling)
	}
	if _, statErr := os.Stat(filepath.Join(siblingProjectDir, "escape.txt")); statErr == nil {
		t.Fatal("unrelated Project B escape.txt was created")
	}
}
