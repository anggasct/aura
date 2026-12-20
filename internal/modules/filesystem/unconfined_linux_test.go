//go:build linux

package filesystem

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestFilesystemUnconfinedOwnerOnlyOutsideWorkspace(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()

	adapters, err := NewAdapters(&Options{
		Workspace: ws,
		Unconfined: func(context.Context, principal.Class, turn.Origin) bool {
			return true
		},
	})
	if err != nil {
		t.Fatalf("NewAdapters: %v", err)
	}

	outsideFile := filepath.Join(outside, "sub", "note.txt")
	ownerReq := func(args any) *toolbroker.ToolRequest {
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		return &toolbroker.ToolRequest{
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			Arguments:      raw,
		}
	}

	if _, err := adapters["write_file@v1"](t.Context(), ownerReq(map[string]any{
		"path":    outsideFile,
		"content": "hello world\nsecond line\n",
	}), approval.Constraints{}); err != nil {
		t.Fatalf("write_file outside workspace: %v", err)
	}

	readRes, err := adapters["read_file@v1"](t.Context(), ownerReq(map[string]any{
		"path": outsideFile,
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("read_file outside workspace: %v", err)
	}
	var readOut fileResult
	if err := json.Unmarshal(readRes.Output, &readOut); err != nil {
		t.Fatalf("unmarshal read: %v", err)
	}
	if readOut.Content != "hello world\nsecond line\n" {
		t.Fatalf("read content = %q", readOut.Content)
	}

	if _, err := adapters["edit_file@v1"](t.Context(), ownerReq(map[string]any{
		"path":        outsideFile,
		"target":      "world",
		"replacement": "aura",
	}), approval.Constraints{}); err != nil {
		t.Fatalf("edit_file outside workspace: %v", err)
	}
	gotBytes, err := os.ReadFile(outsideFile)
	if err != nil {
		t.Fatalf("os.ReadFile: %v", err)
	}
	if string(gotBytes) != "hello aura\nsecond line\n" {
		t.Fatalf("edited content = %q", string(gotBytes))
	}

	listRes, err := adapters["list_dir@v1"](t.Context(), ownerReq(map[string]any{
		"path":      outside,
		"recursive": true,
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("list_dir outside workspace: %v", err)
	}
	var listOut directoryResult
	if err := json.Unmarshal(listRes.Output, &listOut); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if len(listOut.Entries) < 2 {
		t.Fatalf("list entries = %+v, want >= 2", listOut.Entries)
	}

	grepRes, err := adapters["grep_search@v1"](t.Context(), ownerReq(map[string]any{
		"path":    outside,
		"pattern": "hello aura",
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("grep_search outside workspace: %v", err)
	}
	var grepOut grepResult
	if err := json.Unmarshal(grepRes.Output, &grepOut); err != nil {
		t.Fatalf("unmarshal grep: %v", err)
	}
	if len(grepOut.Matches) != 1 {
		t.Fatalf("grep matches = %+v, want 1", grepOut.Matches)
	}

	findRes, err := adapters["find_files@v1"](t.Context(), ownerReq(map[string]any{
		"path":    outside,
		"pattern": "*.txt",
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("find_files outside workspace: %v", err)
	}
	var findOut findResult
	if err := json.Unmarshal(findRes.Output, &findOut); err != nil {
		t.Fatalf("unmarshal find: %v", err)
	}
	if len(findOut.Files) != 1 {
		t.Fatalf("find files = %+v, want 1", findOut.Files)
	}

	fifoPath := filepath.Join(outside, "named.pipe")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("Mkfifo: %v", err)
	}
	if _, err := adapters["read_file@v1"](t.Context(), ownerReq(map[string]any{
		"path": fifoPath,
	}), approval.Constraints{}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("read_file(fifo) = %v, want %s", err, toolbroker.ResultPolicyDenied)
	}
	if _, err := adapters["grep_search@v1"](t.Context(), ownerReq(map[string]any{
		"path":    fifoPath,
		"pattern": "anything",
	}), approval.Constraints{}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("grep_search(fifo) = %v, want %s", err, toolbroker.ResultPolicyDenied)
	}

	for _, tc := range []struct {
		name   string
		class  principal.Class
		origin turn.Origin
	}{
		{"trusted principal", principal.ClassTrusted, turn.OriginTerminal},
		{"owner webhook", principal.ClassOwner, turn.OriginWebhook},
	} {
		t.Run("confined for "+tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(map[string]any{"path": outsideFile})
			_, err := adapters["read_file@v1"](t.Context(), &toolbroker.ToolRequest{
				PrincipalClass: tc.class,
				Origin:         tc.origin,
				Arguments:      raw,
			}, approval.Constraints{})
			if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
				t.Fatalf("read_file(%s) = %v, want %s", tc.name, err, toolbroker.ResultPolicyDenied)
			}
		})
	}

	t.Run("move_file rejects mixing confined and unconfined paths", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(ws, "local.txt"), []byte("local\n"), 0o600); err != nil {
			t.Fatalf("write local.txt: %v", err)
		}
		projectReq := func(args any) *toolbroker.ToolRequest {
			req := ownerReq(args)
			req.ExecutionTarget = &turn.ExecutionTarget{
				ProjectID: "proj-1",
				Mode:      turn.ExecutionTargetModeStation,
				Folders: []turn.ResolvedProjectFolder{{
					ID:        "fld-1",
					Alias:     "app",
					Location:  "station",
					RootPath:  ws,
					IsPrimary: true,
				}},
			}
			return req
		}
		if _, err := adapters["move_file@v1"](t.Context(), projectReq(map[string]any{
			"source":      "local.txt",
			"destination": filepath.Join(outside, "escaped.txt"),
		}), approval.Constraints{}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("move_file(confined -> unconfined) = %v, want %s", err, toolbroker.ResultPolicyDenied)
		}
		if _, err := adapters["move_file@v1"](t.Context(), projectReq(map[string]any{
			"source":      outsideFile,
			"destination": "imported.txt",
		}), approval.Constraints{}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("move_file(unconfined -> confined) = %v, want %s", err, toolbroker.ResultPolicyDenied)
		}
	})
}
