//go:build linux

package filesystem

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
)

func TestSearchAndFindRespectGitignoreConfinedAndUnconfined(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()

	for _, root := range []string{ws, outside} {
		mustWrite(t, filepath.Join(root, ".gitignore"), "node_modules/\n*.log\n!keep.log\n")
		mustWrite(t, filepath.Join(root, "node_modules", "dep.js"), "needle inside ignored dir\n")
		mustWrite(t, filepath.Join(root, "debug.log"), "needle inside ignored log\n")
		mustWrite(t, filepath.Join(root, "keep.log"), "needle inside negated log\n")
		mustWrite(t, filepath.Join(root, "src", ".gitignore"), "generated.go\n")
		mustWrite(t, filepath.Join(root, "src", "generated.go"), "needle inside nested ignored\n")
		mustWrite(t, filepath.Join(root, "src", "main.go"), "needle inside kept source\n")
	}
	if err := os.MkdirAll(filepath.Join(outside, ".git"), 0o700); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}

	adapters, err := NewAdapters(&Options{
		Workspace:     ws,
		MaxFileBytes:  1 << 20,
		MaxDirEntries: 256,
		Unconfined: func(_ context.Context, class principal.Class, origin turn.Origin) bool {
			return class == principal.ClassOwner && origin != turn.OriginWebhook
		},
	})
	if err != nil {
		t.Fatalf("NewAdapters: %v", err)
	}

	t.Run("confined default respects gitignore", func(t *testing.T) {
		req := &toolbroker.ToolRequest{
			ToolName:       GrepSearchToolName,
			ToolVersion:    "v1",
			PrincipalClass: principal.ClassTrusted,
			Origin:         turn.OriginTerminal,
			Arguments:      json.RawMessage(`{"pattern":"needle"}`),
		}
		res, err := adapters["grep_search@v1"](t.Context(), req, approval.Constraints{})
		if err != nil {
			t.Fatalf("grep_search: %v", err)
		}
		var out grepResult
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		gotPaths := make([]string, 0, len(out.Matches))
		for _, m := range out.Matches {
			gotPaths = append(gotPaths, m.Path)
		}
		want := []string{"keep.log", "src/main.go"}
		if !slices.Equal(gotPaths, want) {
			t.Fatalf("grep paths = %v, want %v", gotPaths, want)
		}

		findReq := &toolbroker.ToolRequest{
			ToolName:       FindFilesToolName,
			ToolVersion:    "v1",
			PrincipalClass: principal.ClassTrusted,
			Origin:         turn.OriginTerminal,
			Arguments:      json.RawMessage(`{"pattern":"*"}`),
		}
		findRes, err := adapters["find_files@v1"](t.Context(), findReq, approval.Constraints{})
		if err != nil {
			t.Fatalf("find_files: %v", err)
		}
		var fout findResult
		if err := json.Unmarshal(findRes.Output, &fout); err != nil {
			t.Fatalf("unmarshal find: %v", err)
		}
		for _, f := range fout.Files {
			if f.Path == "node_modules" || f.Path == "node_modules/dep.js" || f.Path == "debug.log" || f.Path == "src/generated.go" {
				t.Fatalf("ignored path leaked into find_files: %s", f.Path)
			}
		}
	})

	t.Run("confined respect_gitignore false includes ignored files", func(t *testing.T) {
		req := &toolbroker.ToolRequest{
			ToolName:       GrepSearchToolName,
			ToolVersion:    "v1",
			PrincipalClass: principal.ClassTrusted,
			Origin:         turn.OriginTerminal,
			Arguments:      json.RawMessage(`{"pattern":"needle","respect_gitignore":false}`),
		}
		res, err := adapters["grep_search@v1"](t.Context(), req, approval.Constraints{})
		if err != nil {
			t.Fatalf("grep_search: %v", err)
		}
		var out grepResult
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(out.Matches) != 5 {
			t.Fatalf("matches with respect_gitignore=false = %d (%+v), want 5", len(out.Matches), out.Matches)
		}
	})

	t.Run("unconfined respects root and nested gitignore", func(t *testing.T) {
		args, err := json.Marshal(map[string]any{
			"path":    outside,
			"pattern": "needle",
		})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		req := &toolbroker.ToolRequest{
			ToolName:       GrepSearchToolName,
			ToolVersion:    "v1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			Arguments:      args,
		}
		res, err := adapters["grep_search@v1"](t.Context(), req, approval.Constraints{})
		if err != nil {
			t.Fatalf("grep_search(unconfined): %v", err)
		}
		var out grepResult
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(out.Matches) != 2 {
			t.Fatalf("unconfined matches = %+v, want 2 (keep.log & src/main.go)", out.Matches)
		}

		subArgs, err := json.Marshal(map[string]any{
			"path":    filepath.Join(outside, "src"),
			"pattern": "*",
		})
		if err != nil {
			t.Fatalf("marshal subArgs: %v", err)
		}
		findRes, err := adapters["find_files@v1"](t.Context(), &toolbroker.ToolRequest{
			ToolName:       FindFilesToolName,
			ToolVersion:    "v1",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			Arguments:      subArgs,
		}, approval.Constraints{})
		if err != nil {
			t.Fatalf("find_files(unconfined subdir): %v", err)
		}
		var fout findResult
		if err := json.Unmarshal(findRes.Output, &fout); err != nil {
			t.Fatalf("unmarshal find: %v", err)
		}
		for _, f := range fout.Files {
			if filepath.Base(f.Path) == "generated.go" {
				t.Fatalf("nested gitignore failed in unconfined subdir: %+v", fout.Files)
			}
		}
	})
}

func TestDeleteFileConfinedAndUnconfined(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()

	mustWrite(t, filepath.Join(ws, "drop.txt"), "bye")
	mustWrite(t, filepath.Join(ws, "dir", "nested.txt"), "keep")
	if err := os.Symlink(filepath.Join(ws, "drop.txt"), filepath.Join(ws, "link.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	outsideFile := filepath.Join(outside, "ext.txt")
	mustWrite(t, outsideFile, "ext")

	adapters, err := NewAdapters(&Options{
		Workspace:     ws,
		MaxFileBytes:  1 << 20,
		MaxDirEntries: 256,
		Unconfined: func(_ context.Context, class principal.Class, origin turn.Origin) bool {
			return class == principal.ClassOwner && origin != turn.OriginWebhook
		},
	})
	if err != nil {
		t.Fatalf("NewAdapters: %v", err)
	}

	if _, err := adapters["delete_file@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       DeleteFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassTrusted,
		Origin:         turn.OriginTerminal,
		Arguments:      json.RawMessage(`{"path":"dir"}`),
	}, approval.Constraints{}); err == nil {
		t.Fatal("delete_file must refuse directories")
	}

	if _, err := adapters["delete_file@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       DeleteFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassTrusted,
		Origin:         turn.OriginTerminal,
		Arguments:      json.RawMessage(`{"path":"link.txt"}`),
	}, approval.Constraints{}); err == nil {
		t.Fatal("delete_file must refuse symlinks")
	}

	if _, err := adapters["delete_file@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       DeleteFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassTrusted,
		Origin:         turn.OriginTerminal,
		Arguments:      json.RawMessage(`{"path":"../outside.txt"}`),
	}, approval.Constraints{}); err == nil {
		t.Fatal("confined delete_file must reject paths outside workspace")
	}

	res, err := adapters["delete_file@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       DeleteFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassTrusted,
		Origin:         turn.OriginTerminal,
		Arguments:      json.RawMessage(`{"path":"drop.txt"}`),
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("confined delete_file: %v", err)
	}
	var del deleteResult
	if err := json.Unmarshal(res.Output, &del); err != nil || !del.Deleted || del.Path != "drop.txt" {
		t.Fatalf("delete result = %+v (err=%v), want deleted drop.txt", del, err)
	}
	if _, err := os.Stat(filepath.Join(ws, "drop.txt")); !os.IsNotExist(err) {
		t.Fatalf("drop.txt still exists after delete_file")
	}

	extArgs, err := json.Marshal(map[string]string{"path": outsideFile})
	if err != nil {
		t.Fatalf("marshal extArgs: %v", err)
	}
	if _, err := adapters["delete_file@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       DeleteFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Arguments:      extArgs,
	}, approval.Constraints{}); err != nil {
		t.Fatalf("unconfined owner delete_file: %v", err)
	}
	if _, err := os.Stat(outsideFile); !os.IsNotExist(err) {
		t.Fatalf("outsideFile still exists after unconfined delete_file")
	}
}

func TestMoveFileConfinedAndUnconfined(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()

	mustWrite(t, filepath.Join(ws, "a.txt"), "alpha")
	mustWrite(t, filepath.Join(ws, "existing.txt"), "old")
	mustWrite(t, filepath.Join(ws, "pkg", "item.go"), "package pkg\n")

	adapters, err := NewAdapters(&Options{
		Workspace:     ws,
		MaxFileBytes:  1 << 20,
		MaxDirEntries: 256,
		Unconfined: func(_ context.Context, class principal.Class, origin turn.Origin) bool {
			return class == principal.ClassOwner && origin != turn.OriginWebhook
		},
	})
	if err != nil {
		t.Fatalf("NewAdapters: %v", err)
	}

	if _, err := adapters["move_file@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       MoveFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassTrusted,
		Origin:         turn.OriginTerminal,
		Arguments:      json.RawMessage(`{"source":"a.txt","destination":"existing.txt"}`),
	}, approval.Constraints{}); err == nil {
		t.Fatal("move_file must refuse overwriting existing file when overwrite is false")
	}

	res, err := adapters["move_file@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       MoveFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassTrusted,
		Origin:         turn.OriginTerminal,
		Arguments:      json.RawMessage(`{"source":"a.txt","destination":"nested/b.txt"}`),
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("move_file create parent: %v", err)
	}
	var mv moveResult
	if err := json.Unmarshal(res.Output, &mv); err != nil || mv.Kind != "file" || mv.Overwritten {
		t.Fatalf("move result = %+v (err=%v)", mv, err)
	}
	got, err := os.ReadFile(filepath.Join(ws, "nested", "b.txt"))
	if err != nil || string(got) != "alpha" {
		t.Fatalf("moved content = %q (err=%v), want alpha", string(got), err)
	}

	res2, err := adapters["move_file@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       MoveFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassTrusted,
		Origin:         turn.OriginTerminal,
		Arguments:      json.RawMessage(`{"source":"nested/b.txt","destination":"existing.txt","overwrite":true}`),
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("move_file overwrite: %v", err)
	}
	var mv2 moveResult
	if err := json.Unmarshal(res2.Output, &mv2); err != nil || !mv2.Overwritten {
		t.Fatalf("move overwrite result = %+v (err=%v), want Overwritten=true", mv2, err)
	}
	got2, err := os.ReadFile(filepath.Join(ws, "existing.txt"))
	if err != nil || string(got2) != "alpha" {
		t.Fatalf("overwritten content = %q (err=%v), want alpha", string(got2), err)
	}

	if _, err := adapters["move_file@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       MoveFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassTrusted,
		Origin:         turn.OriginTerminal,
		Arguments:      json.RawMessage(`{"source":"pkg","destination":"pkg/sub"}`),
	}, approval.Constraints{}); err == nil {
		t.Fatal("move_file must refuse moving directory into itself")
	}

	if _, err := adapters["move_file@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       MoveFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassTrusted,
		Origin:         turn.OriginTerminal,
		Arguments:      json.RawMessage(`{"source":"pkg","destination":"pkg2"}`),
	}, approval.Constraints{}); err != nil {
		t.Fatalf("move_file directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws, "pkg2", "item.go")); err != nil {
		t.Fatalf("moved directory item missing: %v", err)
	}

	extSrc := filepath.Join(outside, "one.txt")
	extDst := filepath.Join(outside, "sub", "two.txt")
	mustWrite(t, extSrc, "host-move")
	extArgs, err := json.Marshal(map[string]string{"source": extSrc, "destination": extDst})
	if err != nil {
		t.Fatalf("marshal extArgs: %v", err)
	}
	if _, err := adapters["move_file@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       MoveFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Arguments:      extArgs,
	}, approval.Constraints{}); err != nil {
		t.Fatalf("unconfined owner move_file: %v", err)
	}
	gotExt, err := os.ReadFile(extDst)
	if err != nil || string(gotExt) != "host-move" {
		t.Fatalf("unconfined moved file = %q (err=%v), want host-move", string(gotExt), err)
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestCodingToolsSecurityHardeningRegressions(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()

	realIgnore := filepath.Join(t.TempDir(), "external.gitignore")
	mustWrite(t, realIgnore, "should_not_be_ignored.go\n")
	if err := os.Symlink(realIgnore, filepath.Join(outside, ".gitignore")); err != nil {
		t.Fatalf("symlink .gitignore: %v", err)
	}
	mustWrite(t, filepath.Join(outside, "should_not_be_ignored.go"), "needle-symlink-check\n")

	fifoPath := filepath.Join(outside, "pipe.fifo")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "should_not_be_ignored.go"), filepath.Join(outside, "sym.go")); err != nil {
		t.Fatalf("symlink sym.go: %v", err)
	}

	db := sqlitetest.OpenMigrated(t, workspace.Schema())
	tracker := workspace.NewTracker(ws, workspace.NewTaintStore(db), 0, nil, nil)
	mustWrite(t, filepath.Join(ws, "tainted.txt"), "secret-untrusted")
	if err := tracker.OnWriteFile(t.Context(), "tainted.txt", true, "web_fetch", "sess-taint", true); err != nil {
		t.Fatalf("seed taint: %v", err)
	}
	mustWrite(t, filepath.Join(ws, "tdir", "child.txt"), "inside-dir")
	if err := tracker.OnWriteFile(t.Context(), "tdir/child.txt", true, "web_fetch", "sess-taint", true); err != nil {
		t.Fatalf("seed dir taint: %v", err)
	}

	adapters, err := NewAdapters(&Options{
		Workspace:     ws,
		MaxFileBytes:  1 << 20,
		MaxDirEntries: 256,
		TaintTracker:  tracker,
		Unconfined: func(_ context.Context, class principal.Class, origin turn.Origin) bool {
			return class == principal.ClassOwner && origin != turn.OriginWebhook
		},
	})
	if err != nil {
		t.Fatalf("NewAdapters: %v", err)
	}

	args, err := json.Marshal(map[string]string{"path": outside, "pattern": "needle-symlink-check"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	res, err := adapters["grep_search@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       GrepSearchToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Arguments:      args,
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("grep_search with symlink .gitignore: %v", err)
	}
	var gOut grepResult
	if err := json.Unmarshal(res.Output, &gOut); err != nil || len(gOut.Matches) != 1 {
		t.Fatalf("symlink .gitignore should not be followed; matches = %+v (err=%v)", gOut.Matches, err)
	}

	if _, err := adapters["move_file@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       MoveFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Arguments:      json.RawMessage(`{"source":".","destination":"renamed-root"}`),
	}, approval.Constraints{}); err == nil {
		t.Fatal("unconfined move_file must refuse moving workspace root '.'")
	}

	fifoArgs, err := json.Marshal(map[string]string{"path": fifoPath})
	if err != nil {
		t.Fatalf("marshal fifo: %v", err)
	}
	if _, err := adapters["delete_file@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       DeleteFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Arguments:      fifoArgs,
	}, approval.Constraints{}); err == nil || strings.Contains(err.Error(), outside) {
		t.Fatalf("unconfined delete_file(fifo) err = %v, want basename-only rejection", err)
	}

	symArgs, err := json.Marshal(map[string]string{"source": filepath.Join(outside, "sym.go"), "destination": filepath.Join(outside, "sym2.go")})
	if err != nil {
		t.Fatalf("marshal sym: %v", err)
	}
	if _, err := adapters["move_file@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       MoveFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Arguments:      symArgs,
	}, approval.Constraints{}); err == nil || strings.Contains(err.Error(), outside) {
		t.Fatalf("unconfined move_file(symlink) err = %v, want basename-only rejection", err)
	}

	if _, err := adapters["move_file@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       MoveFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassTrusted,
		Origin:         turn.OriginTerminal,
		SessionID:      "sess-clean",
		Arguments:      json.RawMessage(`{"source":"tainted.txt","destination":"moved_tainted.txt"}`),
	}, approval.Constraints{}); err != nil {
		t.Fatalf("confined move_file(tainted.txt): %v", err)
	}
	readRes, err := adapters["read_file@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       ReadFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassTrusted,
		Origin:         turn.OriginTerminal,
		SessionID:      "sess-clean",
		Arguments:      json.RawMessage(`{"path":"moved_tainted.txt"}`),
	}, approval.Constraints{})
	if err != nil || !readRes.WorkspaceTainted {
		t.Fatalf("moved_tainted.txt must preserve workspace taint; err=%v tainted=%v", err, readRes.WorkspaceTainted)
	}

	if _, err := adapters["move_file@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       MoveFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassTrusted,
		Origin:         turn.OriginTerminal,
		SessionID:      "sess-clean",
		Arguments:      json.RawMessage(`{"source":"tdir","destination":"tdir_moved"}`),
	}, approval.Constraints{}); err != nil {
		t.Fatalf("confined move_file(tdir): %v", err)
	}
	dirReadRes, err := adapters["read_file@v1"](t.Context(), &toolbroker.ToolRequest{
		ToolName:       ReadFileToolName,
		ToolVersion:    "v1",
		PrincipalClass: principal.ClassTrusted,
		Origin:         turn.OriginTerminal,
		SessionID:      "sess-clean",
		Arguments:      json.RawMessage(`{"path":"tdir_moved/child.txt"}`),
	}, approval.Constraints{})
	if err != nil || !dirReadRes.WorkspaceTainted {
		t.Fatalf("tdir_moved/child.txt must preserve workspace taint; err=%v tainted=%v", err, dirReadRes.WorkspaceTainted)
	}
}
