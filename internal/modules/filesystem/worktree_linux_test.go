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
