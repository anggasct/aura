//go:build linux

package filesystem

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestDelegatedWorkspaceIsolatesFilesystemTools(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sharedWS := t.TempDir()
	wtA := t.TempDir()
	wtB := t.TempDir()

	if err := os.WriteFile(filepath.Join(sharedWS, "target.txt"), []byte("shared\n"), 0o600); err != nil {
		t.Fatalf("write shared target: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtA, "target.txt"), []byte("base-a\n"), 0o600); err != nil {
		t.Fatalf("write wtA target: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtB, "target.txt"), []byte("base-b\n"), 0o600); err != nil {
		t.Fatalf("write wtB target: %v", err)
	}

	adapters, err := NewAdapters(&Options{Workspace: sharedWS})
	if err != nil {
		t.Fatalf("NewAdapters: %v", err)
	}

	reqA := &toolbroker.ToolRequest{
		ToolName:       EditFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginChild,
		Delegation:     &turn.DelegationContext{ChildID: "a", WorkspaceRoot: wtA},
		Arguments:      json.RawMessage(`{"path":"target.txt","target":"base-a","replacement":"edited-a"}`),
	}
	if _, err := adapters["edit_file@v1"](ctx, reqA, approval.Constraints{}); err != nil {
		t.Fatalf("edit in wtA: %v", err)
	}

	readB, err := adapters["read_file@v1"](ctx, &toolbroker.ToolRequest{
		ToolName:       ReadFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginChild,
		Delegation:     &turn.DelegationContext{ChildID: "b", WorkspaceRoot: wtB},
		Arguments:      json.RawMessage(`{"path":"target.txt"}`),
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("read in wtB: %v", err)
	}
	if !strings.Contains(string(readB.Output), "base-b") || strings.Contains(string(readB.Output), "edited-a") {
		t.Fatalf("wtB read = %s, want base-b only", string(readB.Output))
	}

	sharedData, err := os.ReadFile(filepath.Join(sharedWS, "target.txt"))
	if err != nil {
		t.Fatalf("read shared: %v", err)
	}
	if string(sharedData) != "shared\n" {
		t.Fatalf("shared workspace modified: got %q", string(sharedData))
	}
}

func TestConfinedWorkDirIsolatesSharedWriteWorker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	projRoot := t.TempDir()
	sub1 := filepath.Join(projRoot, "sub1")
	sub2 := filepath.Join(projRoot, "sub2")
	for _, dir := range []string{sub1, sub2} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(filepath.Join(sub2, "keep.txt"), []byte("untouched\n"), 0o600); err != nil {
		t.Fatalf("write sub2/keep.txt: %v", err)
	}

	adapters, err := NewAdapters(&Options{
		Workspace:  projRoot,
		Unconfined: func(context.Context, principal.Class, turn.Origin) bool { return true },
	})
	if err != nil {
		t.Fatalf("NewAdapters: %v", err)
	}
	target := &turn.ExecutionTarget{
		Mode:      turn.ExecutionTargetModeStation,
		ProjectID: "proj_1",
		Folders: []turn.ResolvedProjectFolder{{
			ID:        "fld_1",
			Alias:     "proj",
			Location:  turn.ExecutionTargetModeStation,
			RootPath:  projRoot,
			IsPrimary: true,
		}},
	}
	makeReq := func(args string) *toolbroker.ToolRequest {
		return &toolbroker.ToolRequest{
			ToolName:        WriteFileToolName,
			ToolVersion:     "v1",
			PrincipalClass:  principal.ClassOwner,
			Origin:          turn.OriginChild,
			ExecutionTarget: target.Clone(),
			Delegation: &turn.DelegationContext{
				ChildID:         "shared-writer-1",
				Access:          "write",
				ConfinedWorkDir: sub1,
			},
			Arguments: json.RawMessage(args),
		}
	}
	if _, err := adapters["write_file@v1"](ctx, makeReq(`{"path":"notes.txt","content":"scoped\n"}`), approval.Constraints{}); err != nil {
		t.Fatalf("write inside confined sub1: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(sub1, "notes.txt"))
	if err != nil || string(data) != "scoped\n" {
		t.Fatalf("sub1/notes.txt = (%q, %v), want scoped", string(data), err)
	}
	if _, err := adapters["write_file@v1"](ctx, makeReq(`{"path":"../sub2/keep.txt","content":"pwned\n"}`), approval.Constraints{}); err == nil {
		t.Fatal("expected relative traversal into sub2 to fail")
	}
	absEscape, mErr := json.Marshal(map[string]string{"path": filepath.Join(sub2, "keep.txt"), "content": "pwned\n"})
	if mErr != nil {
		t.Fatalf("marshal absEscape: %v", mErr)
	}
	if _, err := adapters["write_file@v1"](ctx, makeReq(string(absEscape)), approval.Constraints{}); err == nil {
		t.Fatal("expected absolute write into sub2 to fail")
	}
	sub2Data, err := os.ReadFile(filepath.Join(sub2, "keep.txt"))
	if err != nil || string(sub2Data) != "untouched\n" {
		t.Fatalf("sub2/keep.txt modified: got %q (err=%v)", string(sub2Data), err)
	}
}
