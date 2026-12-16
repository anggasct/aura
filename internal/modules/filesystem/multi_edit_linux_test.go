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

func TestMultiEditAppliesAcrossFilesAndSameFile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "a.go"), []byte("package a\n\nconst Old = 1\nconst AlsoOld = 2\n"), 0o600); err != nil {
		t.Fatalf("write a.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ws, "b.go"), []byte("package b\n\nvar x = Old + Old\n"), 0o600); err != nil {
		t.Fatalf("write b.go: %v", err)
	}

	adapters, err := NewAdapters(&Options{Workspace: ws})
	if err != nil {
		t.Fatalf("NewAdapters: %v", err)
	}
	res, err := adapters["multi_edit@v1"](ctx, &toolbroker.ToolRequest{
		ToolName:       MultiEditToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginHTTP,
		Arguments: json.RawMessage(`{"edits":[
			{"path":"a.go","target":"const Old = 1","replacement":"const New = 1"},
			{"path":"a.go","target":"const AlsoOld = 2","replacement":"const AlsoNew = 2"},
			{"path":"b.go","target":"Old","replacement":"New","replace_all":true}
		]}`),
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("multi_edit: %v", err)
	}
	var out multiEditResult
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if out.TotalEdits != 3 || out.TotalReplacements != 4 || len(out.Files) != 2 {
		t.Fatalf("unexpected result: %+v", out)
	}
	gotA, err := os.ReadFile(filepath.Join(ws, "a.go"))
	if err != nil {
		t.Fatalf("read a.go: %v", err)
	}
	if string(gotA) != "package a\n\nconst New = 1\nconst AlsoNew = 2\n" {
		t.Fatalf("a.go = %q", string(gotA))
	}
	gotB, err := os.ReadFile(filepath.Join(ws, "b.go"))
	if err != nil {
		t.Fatalf("read b.go: %v", err)
	}
	if string(gotB) != "package b\n\nvar x = New + New\n" {
		t.Fatalf("b.go = %q", string(gotB))
	}
}

func TestMultiEditAllOrNothingOnFailure(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ws := t.TempDir()
	origA := "alpha = 1\n"
	origB := "beta = 2\n"
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte(origA), 0o600); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ws, "b.txt"), []byte(origB), 0o600); err != nil {
		t.Fatalf("write b.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ws, "bin.dat"), []byte{0x00, 0x01, 'a'}, 0o600); err != nil {
		t.Fatalf("write bin.dat: %v", err)
	}

	adapters, err := NewAdapters(&Options{Workspace: ws, MaxFileBytes: 32})
	if err != nil {
		t.Fatalf("NewAdapters: %v", err)
	}

	cases := []struct {
		name string
		args string
	}{
		{
			name: "second edit missing target",
			args: `{"edits":[{"path":"a.txt","target":"alpha = 1","replacement":"alpha = 9"},{"path":"b.txt","target":"does_not_exist","replacement":"x"}]}`,
		},
		{
			name: "second edit outside workspace",
			args: `{"edits":[{"path":"a.txt","target":"alpha = 1","replacement":"alpha = 9"},{"path":"../escape.txt","target":"x","replacement":"y"}]}`,
		},
		{
			name: "second edit binary file",
			args: `{"edits":[{"path":"a.txt","target":"alpha = 1","replacement":"alpha = 9"},{"path":"bin.dat","target":"a","replacement":"b"}]}`,
		},
		{
			name: "second edit exceeds max file bytes",
			args: `{"edits":[{"path":"a.txt","target":"alpha = 1","replacement":"alpha = 9"},{"path":"b.txt","target":"beta = 2","replacement":"0123456789012345678901234567890123456789"}]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := adapters["multi_edit@v1"](ctx, &toolbroker.ToolRequest{
				ToolName:       MultiEditToolName,
				ToolVersion:    "v1",
				PrincipalClass: principal.ClassOwner,
				Origin:         turn.OriginHTTP,
				Arguments:      json.RawMessage(tc.args),
			}, approval.Constraints{})
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			gotA, readErr := os.ReadFile(filepath.Join(ws, "a.txt"))
			if readErr != nil {
				t.Fatalf("read a.txt: %v", readErr)
			}
			if string(gotA) != origA {
				t.Fatalf("a.txt mutated on failed multi_edit: got %q, want %q", string(gotA), origA)
			}
			gotB, readErr := os.ReadFile(filepath.Join(ws, "b.txt"))
			if readErr != nil {
				t.Fatalf("read b.txt: %v", readErr)
			}
			if string(gotB) != origB {
				t.Fatalf("b.txt mutated on failed multi_edit: got %q, want %q", string(gotB), origB)
			}
		})
	}
}

func TestMultiEditHonorsDelegatedWorktreeAndUnconfined(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sharedWS := t.TempDir()
	wtWS := t.TempDir()
	outsideDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(sharedWS, "f.txt"), []byte("shared\n"), 0o600); err != nil {
		t.Fatalf("write shared: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtWS, "f.txt"), []byte("worktree\n"), 0o600); err != nil {
		t.Fatalf("write wt: %v", err)
	}
	outsideFile := filepath.Join(outsideDir, "ext.txt")
	if err := os.WriteFile(outsideFile, []byte("outside\n"), 0o600); err != nil {
		t.Fatalf("write ext: %v", err)
	}

	adapters, err := NewAdapters(&Options{Workspace: sharedWS})
	if err != nil {
		t.Fatalf("NewAdapters: %v", err)
	}
	if _, err := adapters["multi_edit@v1"](ctx, &toolbroker.ToolRequest{
		ToolName:       MultiEditToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginChild,
		Delegation:     &turn.DelegationContext{ChildID: "c1", WorkspaceRoot: wtWS},
		Arguments:      json.RawMessage(`{"edits":[{"path":"f.txt","target":"worktree","replacement":"updated"}]}`),
	}, approval.Constraints{}); err != nil {
		t.Fatalf("multi_edit in worktree: %v", err)
	}
	gotShared, err := os.ReadFile(filepath.Join(sharedWS, "f.txt"))
	if err != nil || string(gotShared) != "shared\n" {
		t.Fatalf("shared workspace altered: %q (%v)", string(gotShared), err)
	}
	gotWT, err := os.ReadFile(filepath.Join(wtWS, "f.txt"))
	if err != nil || string(gotWT) != "updated\n" {
		t.Fatalf("worktree file = %q (%v), want updated", string(gotWT), err)
	}

	unconfinedAdapters, err := NewAdapters(&Options{
		Workspace: sharedWS,
		Unconfined: func(context.Context, principal.Class, turn.Origin) bool {
			return true
		},
	})
	if err != nil {
		t.Fatalf("NewAdapters unconfined: %v", err)
	}
	argsJSON, err := json.Marshal(map[string]any{
		"edits": []map[string]any{
			{"path": outsideFile, "target": "outside", "replacement": "outside-updated"},
		},
	})
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	if _, err := unconfinedAdapters["multi_edit@v1"](ctx, &toolbroker.ToolRequest{
		ToolName:       MultiEditToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginHTTP,
		Arguments:      argsJSON,
	}, approval.Constraints{}); err != nil {
		t.Fatalf("multi_edit unconfined: %v", err)
	}
	gotExt, err := os.ReadFile(outsideFile)
	if err != nil || !strings.Contains(string(gotExt), "outside-updated") {
		t.Fatalf("outside file = %q (%v), want outside-updated", string(gotExt), err)
	}
}

func TestValidateMultiEditBounds(t *testing.T) {
	t.Parallel()
	if _, err := validateMultiEdit(json.RawMessage(`{"edits":[]}`)); err == nil {
		t.Fatal("expected empty edits array to fail")
	}
	tooMany := make([]map[string]any, maxMultiEdits+1)
	for i := range tooMany {
		tooMany[i] = map[string]any{"path": "a.txt", "target": "x", "replacement": "y"}
	}
	raw, err := json.Marshal(map[string]any{"edits": tooMany})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if _, err := validateMultiEdit(raw); err == nil {
		t.Fatal("expected >50 edits to fail")
	}
	if _, err := validateMultiEdit(json.RawMessage(`{"edits":[{"path":"a.txt","target":"x","replacement":"y"}]}`)); err != nil {
		t.Fatalf("valid single-item multi_edit failed: %v", err)
	}
}
