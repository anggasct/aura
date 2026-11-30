//go:build linux

package filesystem

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type workspaceToolRig struct {
	root        string
	tracker     *workspace.Tracker
	broker      *toolbroker.Broker
	prompts     int
	lastPrompt  *toolbroker.ApprovalPrompt
	standingAll bool
}

type trustedWriteAccess struct {
	standingAll *bool
}

func (trustedWriteAccess) ToolCeiling(_ string, class principal.Class) ([]string, bool) {
	if class == principal.ClassTrusted {
		return []string{WriteFileToolName, EditFileToolName}, true
	}
	return nil, false
}

func (a trustedWriteAccess) StandingGrant(context.Context, string, string, string, string) (bool, error) {
	return a.standingAll != nil && *a.standingAll, nil
}

func newWorkspaceToolRig(t *testing.T, maxFileBytes int64, secrets ...string) *workspaceToolRig {
	t.Helper()
	root := t.TempDir()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema(), storage.Schema(), workspace.Schema())
	turns := turnstore.NewTurnStore(db)
	if err := turns.CreateSession(t.Context(), &turn.Session{ID: "sess-1", OwnerID: principal.OwnerID}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{Logger: slog.New(slog.DiscardHandler), Turns: turns})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	effects, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}
	taintStore := workspace.NewTaintStore(db)
	tracker := workspace.NewTracker(root, taintStore, 0, nil, slog.New(slog.DiscardHandler))
	mod, err := New(&Deps{
		Workspace:     root,
		MaxFileBytes:  maxFileBytes,
		MaxDirEntries: 200,
		TaintTracker:  tracker,
	})
	if err != nil {
		t.Fatalf("filesystem.New: %v", err)
	}
	rig := &workspaceToolRig{root: root, tracker: tracker}
	broker, err := toolbroker.New(&toolbroker.Options{
		Policy:           approval.Policy{Version: "builtin-tools-v1", Rules: map[string]approval.Rule{}},
		Effects:          effects,
		Access:           trustedWriteAccess{standingAll: &rig.standingAll},
		HostCapabilities: []string{"workspace-read", "workspace-write"},
		Secrets:          secrets,
		ApprovalReachable: func(string) bool {
			return true
		},
		ApprovalDecider: func(_ context.Context, prompt *toolbroker.ApprovalPrompt) (bool, error) {
			rig.prompts++
			rig.lastPrompt = prompt
			return true, nil
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterProvider(mod); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	rig.broker = broker
	return rig
}

func (r *workspaceToolRig) exec(t *testing.T, req *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
	t.Helper()
	if req.SessionID == "" {
		req.SessionID = "sess-1"
	}
	if req.TurnID == "" {
		req.TurnID = "turn-1"
	}
	if req.PrincipalID == "" {
		req.PrincipalID = principal.OwnerID
	}
	if req.PrincipalClass == "" {
		req.PrincipalClass = principal.ClassOwner
	}
	if req.ToolVersion == "" {
		req.ToolVersion = "v1"
	}
	if req.Trust == "" {
		req.Trust = approval.TrustOwnerInput
	}
	if len(req.Capabilities) == 0 {
		req.Capabilities = []string{"workspace-read", "workspace-write"}
	}
	req.AllocateEventSequence = true
	return r.broker.Execute(t.Context(), req)
}

func TestReadFileLineRangeAndFullFileTaint(t *testing.T) {
	rig := newWorkspaceToolRig(t, 4096)
	content := "line1\nline2\nline3\nline4\nline5\n"
	if err := os.WriteFile(filepath.Join(rig.root, "notes.txt"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rig.root, "bin.dat"), []byte("abc\x00def"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(rig.root, "subdir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rig.root, "big.txt"), []byte(strings.Repeat("a\n", 3000)), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("slices inclusive line range with total_lines", func(t *testing.T) {
		res, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "r1",
			ToolName:  ReadFileToolName,
			Arguments: json.RawMessage(`{"path":"notes.txt","start_line":2,"end_line":4}`),
		})
		if err != nil {
			t.Fatalf("read_file: %v", err)
		}
		var out fileResult
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatal(err)
		}
		if out.Content != "line2\nline3\nline4\n" || out.StartLine == nil || *out.StartLine != 2 || out.EndLine == nil || *out.EndLine != 4 || out.TotalLines == nil || *out.TotalLines != 5 || out.Truncated {
			t.Fatalf("got %+v", out)
		}
	})

	t.Run("empty file, past-EOF, byte-only omission, and UTF-8 line truncation", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(rig.root, "empty.txt"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		resEmpty, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "r-empty",
			ToolName:  ReadFileToolName,
			Arguments: json.RawMessage(`{"path":"empty.txt","start_line":1,"end_line":5}`),
		})
		if err != nil {
			t.Fatalf("empty read_file: %v", err)
		}
		if !strings.Contains(string(resEmpty.Output), `"end_line":0`) || !strings.Contains(string(resEmpty.Output), `"total_lines":0`) {
			t.Fatalf("expected explicit zero end_line and total_lines, got %s", resEmpty.Output)
		}

		resPast, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "r-past",
			ToolName:  ReadFileToolName,
			Arguments: json.RawMessage(`{"path":"notes.txt","start_line":99,"end_line":120}`),
		})
		if err != nil {
			t.Fatalf("past-EOF read_file: %v", err)
		}
		if !strings.Contains(string(resPast.Output), `"end_line":0`) {
			t.Fatalf("expected explicit end_line:0 for past-EOF read, got %s", resPast.Output)
		}

		resRaw, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "r-raw",
			ToolName:  ReadFileToolName,
			Arguments: json.RawMessage(`{"path":"notes.txt"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(resRaw.Output), "start_line") || strings.Contains(string(resRaw.Output), "end_line") || strings.Contains(string(resRaw.Output), "total_lines") {
			t.Fatalf("byte-only read should omit line fields, got %s", resRaw.Output)
		}

		if err := os.WriteFile(filepath.Join(rig.root, "utf8.txt"), []byte("ab\n€€\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		resUTF8, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "r-utf8",
			ToolName:  ReadFileToolName,
			Arguments: json.RawMessage(`{"path":"utf8.txt","start_line":1,"end_line":2,"max_bytes":4}`),
		})
		if err != nil {
			t.Fatalf("utf8 read_file: %v", err)
		}
		var outUTF8 fileResult
		if err := json.Unmarshal(resUTF8.Output, &outUTF8); err != nil {
			t.Fatal(err)
		}
		if outUTF8.Content != "ab\n" || !outUTF8.Truncated || outUTF8.EndLine == nil || *outUTF8.EndLine != 1 {
			t.Fatalf("utf8 truncation = %+v (endLine=%v)", outUTF8, outUTF8.EndLine)
		}
	})

	t.Run("rejects binary, directory, and oversized line-range read", func(t *testing.T) {
		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "r-bin",
			ToolName:  ReadFileToolName,
			Arguments: json.RawMessage(`{"path":"bin.dat","start_line":1,"end_line":1}`),
		}); !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
			t.Fatalf("binary err = %v, want invalid_argument", err)
		}
		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "r-dir",
			ToolName:  ReadFileToolName,
			Arguments: json.RawMessage(`{"path":"subdir"}`),
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("dir err = %v, want policy_denied", err)
		}
		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "r-big",
			ToolName:  ReadFileToolName,
			Arguments: json.RawMessage(`{"path":"big.txt","start_line":1,"end_line":2}`),
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("oversized err = %v, want policy_denied", err)
		}
	})

	t.Run("line-range read of tainted file still taints turn", func(t *testing.T) {
		if err := rig.tracker.OnWriteFile(t.Context(), "notes.txt", true, "web_fetch", "sess-1", true); err != nil {
			t.Fatal(err)
		}
		res, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "r-taint",
			ToolName:  ReadFileToolName,
			Arguments: json.RawMessage(`{"path":"notes.txt","start_line":1,"end_line":1}`),
		})
		if err != nil {
			t.Fatalf("read_file tainted: %v", err)
		}
		if !res.WorkspaceTainted || !res.Untrusted {
			t.Fatalf("expected tainted result, got %+v", res)
		}
	})
}

func TestWriteFileAppendAndConfinedAutoMkdir(t *testing.T) {
	rig := newWorkspaceToolRig(t, 4096)

	t.Run("auto creates nested parent directories and rejects trailing slash", func(t *testing.T) {
		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID:      "w-slash",
			ToolName:       WriteFileToolName,
			Arguments:      json.RawMessage(`{"path":"bad/dir/","content":"hi"}`),
			IdempotencyKey: "w-slash",
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("trailing slash err = %v, want policy_denied", err)
		}
		if _, err := os.Stat(filepath.Join(rig.root, "bad")); !os.IsNotExist(err) {
			t.Fatalf("trailing slash should not create parent dir")
		}

		res, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID:      "w-nested",
			ToolName:       WriteFileToolName,
			Arguments:      json.RawMessage(`{"path":"a/b/c.txt","content":"first\n"}`),
			IdempotencyKey: "w-nested",
		})
		if err != nil || res.Class != toolbroker.ResultOK {
			t.Fatalf("nested write = %+v, %v", res, err)
		}
		info, err := os.Stat(filepath.Join(rig.root, "a", "b"))
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("nested dir mode = %v, err = %v", info.Mode().Perm(), err)
		}
	})

	t.Run("append creates or appends atomically, preserves mode, and refreshes taint", func(t *testing.T) {
		scriptPath := filepath.Join(rig.root, "run.sh")
		if err := os.WriteFile(scriptPath, []byte("#!/bin/sh\necho 1\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := rig.tracker.OnWriteFile(t.Context(), "run.sh", true, "web_fetch", "sess-1", true); err != nil {
			t.Fatal(err)
		}

		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID:      "w-append",
			ToolName:       WriteFileToolName,
			Arguments:      json.RawMessage(`{"path":"run.sh","content":"echo 2\n","append":true}`),
			IdempotencyKey: "w-append",
		}); err != nil {
			t.Fatalf("append: %v", err)
		}
		got, err := os.ReadFile(scriptPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "#!/bin/sh\necho 1\necho 2\n" {
			t.Fatalf("appended content = %q", string(got))
		}
		info, err := os.Stat(scriptPath)
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("preserved mode = %v, err = %v", info.Mode().Perm(), err)
		}
		copyPath := filepath.Join(rig.root, "run-copy.sh")
		if err := os.WriteFile(copyPath, got, 0o600); err != nil {
			t.Fatal(err)
		}
		readCopy, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "r-copy",
			ToolName:  ReadFileToolName,
			Arguments: json.RawMessage(`{"path":"run-copy.sh"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		if !readCopy.WorkspaceTainted {
			t.Fatalf("expected refreshed SHA-256 taint to match copied file after clean append")
		}
	})

	t.Run("append creates missing file and refuses oversize or hard-linked target", func(t *testing.T) {
		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID:      "w-append-new",
			ToolName:       WriteFileToolName,
			Arguments:      json.RawMessage(`{"path":"created-by-append.txt","content":"hello","append":true}`),
			IdempotencyKey: "w-append-new",
		}); err != nil {
			t.Fatalf("append create: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(rig.root, "created-by-append.txt"))
		if err != nil || string(got) != "hello" {
			t.Fatalf("append create content = %q, err = %v", string(got), err)
		}

		oversize := strings.Repeat("z", 4096)
		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID:      "w-append-big",
			ToolName:       WriteFileToolName,
			Arguments:      json.RawMessage(`{"path":"created-by-append.txt","content":"` + oversize + `","append":true}`),
			IdempotencyKey: "w-append-big",
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("oversize append err = %v, want policy_denied", err)
		}

		hl := filepath.Join(rig.root, "append-hl.txt")
		if err := os.WriteFile(hl, []byte("a"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(hl, filepath.Join(rig.root, "append-hl2.txt")); err != nil {
			t.Fatal(err)
		}
		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID:      "w-append-hl",
			ToolName:       WriteFileToolName,
			Arguments:      json.RawMessage(`{"path":"append-hl.txt","content":"b","append":true}`),
			IdempotencyKey: "w-append-hl",
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("hard-link append err = %v, want policy_denied", err)
		}
	})

	t.Run("refuses symlink parent dir during auto-mkdir", func(t *testing.T) {
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(rig.root, "escape")); err != nil {
			t.Fatal(err)
		}
		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID:      "w-sym",
			ToolName:       WriteFileToolName,
			Arguments:      json.RawMessage(`{"path":"escape/sub/pwn.txt","content":"x"}`),
			IdempotencyKey: "w-sym",
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("symlink auto-mkdir err = %v, want policy_denied", err)
		}
	})
}

func TestEditFileTargetedReplaceAndTaintPreservation(t *testing.T) {
	rig := newWorkspaceToolRig(t, 4096)
	srcPath := filepath.Join(rig.root, "main.go")
	initial := "package main\n\nfunc a() { println(\"x\") }\nfunc b() { println(\"x\") }\n"
	if err := os.WriteFile(srcPath, []byte(initial), 0o700); err != nil {
		t.Fatal(err)
	}

	t.Run("ambiguous match refused, line-window edit succeeds", func(t *testing.T) {
		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID:      "e-ambig",
			ToolName:       EditFileToolName,
			Arguments:      json.RawMessage(`{"path":"main.go","target":"println(\"x\")","replacement":"println(\"y\")"}`),
			IdempotencyKey: "e-ambig",
		}); !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
			t.Fatalf("ambiguous edit err = %v, want invalid_argument", err)
		}

		res, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID:      "e-line",
			ToolName:       EditFileToolName,
			Arguments:      json.RawMessage(`{"path":"main.go","target":"println(\"x\")","replacement":"println(\"b\")","start_line":4,"end_line":4}`),
			IdempotencyKey: "e-line",
		})
		if err != nil {
			t.Fatalf("edit_file: %v", err)
		}
		var out editResult
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatal(err)
		}
		if out.Replacements != 1 {
			t.Fatalf("replacements = %d, want 1", out.Replacements)
		}
		got, err := os.ReadFile(srcPath)
		if err != nil {
			t.Fatal(err)
		}
		want := "package main\n\nfunc a() { println(\"x\") }\nfunc b() { println(\"b\") }\n"
		if string(got) != want {
			t.Fatalf("edited content = %q, want %q", string(got), want)
		}
		info, err := os.Stat(srcPath)
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("mode = %v, want 0700", info.Mode().Perm())
		}
	})

	t.Run("replace_all and empty replacement work; missing target fails", func(t *testing.T) {
		res, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID:      "e-all",
			ToolName:       EditFileToolName,
			Arguments:      json.RawMessage(`{"path":"main.go","target":"println","replacement":"","replace_all":true}`),
			IdempotencyKey: "e-all",
		})
		if err != nil {
			t.Fatalf("replace_all: %v", err)
		}
		var out editResult
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatal(err)
		}
		if out.Replacements != 2 {
			t.Fatalf("replacements = %d, want 2", out.Replacements)
		}
		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID:      "e-miss",
			ToolName:       EditFileToolName,
			Arguments:      json.RawMessage(`{"path":"main.go","target":"nonexistent","replacement":"x"}`),
			IdempotencyKey: "e-miss",
		}); !fault.HasCode(err, toolbroker.ResultExecutionFailed) {
			t.Fatalf("missing target err = %v, want execution_failed", err)
		}
	})

	t.Run("hard-link refused and clean edit refreshes existing taint", func(t *testing.T) {
		target := filepath.Join(rig.root, "linked.txt")
		if err := os.WriteFile(target, []byte("hello world"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(target, filepath.Join(rig.root, "linked2.txt")); err != nil {
			t.Fatal(err)
		}
		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID:      "e-link",
			ToolName:       EditFileToolName,
			Arguments:      json.RawMessage(`{"path":"linked.txt","target":"hello","replacement":"bye"}`),
			IdempotencyKey: "e-link",
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("hard link edit err = %v, want policy_denied", err)
		}

		taintedPath := filepath.Join(rig.root, "tainted.txt")
		if err := os.WriteFile(taintedPath, []byte("alpha beta"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := rig.tracker.OnWriteFile(t.Context(), "tainted.txt", true, "web_fetch", "sess-1", true); err != nil {
			t.Fatal(err)
		}
		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID:      "e-taint-refresh",
			ToolName:       EditFileToolName,
			Arguments:      json.RawMessage(`{"path":"tainted.txt","target":"beta","replacement":"gamma"}`),
			IdempotencyKey: "e-taint-refresh",
		}); err != nil {
			t.Fatalf("clean edit of tainted file: %v", err)
		}
		updatedBytes, err := os.ReadFile(taintedPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(rig.root, "copied-after-edit.txt"), updatedBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		readCopy, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "r-copied-after-edit",
			ToolName:  ReadFileToolName,
			Arguments: json.RawMessage(`{"path":"copied-after-edit.txt"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		if !readCopy.WorkspaceTainted {
			t.Fatalf("expected taint refresh after clean edit_file")
		}
	})

	t.Run("rejects binary, non-regular, oversize replace_all, and preserves taint on copied tainted file", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(rig.root, "edit-bin.dat"), []byte("a\x00b"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID:      "e-bin",
			ToolName:       EditFileToolName,
			Arguments:      json.RawMessage(`{"path":"edit-bin.dat","target":"a","replacement":"c"}`),
			IdempotencyKey: "e-bin",
		}); !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
			t.Fatalf("binary edit err = %v, want invalid_argument", err)
		}

		if err := os.Mkdir(filepath.Join(rig.root, "edit-dir"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID:      "e-dir",
			ToolName:       EditFileToolName,
			Arguments:      json.RawMessage(`{"path":"edit-dir","target":"a","replacement":"b"}`),
			IdempotencyKey: "e-dir",
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("dir edit err = %v, want policy_denied", err)
		}

		if err := os.WriteFile(filepath.Join(rig.root, "amplify.txt"), []byte(strings.Repeat("a", 500)), 0o600); err != nil {
			t.Fatal(err)
		}
		bigRepl := strings.Repeat("b", 20)
		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID:      "e-amp",
			ToolName:       EditFileToolName,
			Arguments:      json.RawMessage(`{"path":"amplify.txt","target":"a","replacement":"` + bigRepl + `","replace_all":true}`),
			IdempotencyKey: "e-amp",
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("oversize replace_all err = %v, want policy_denied", err)
		}

		origTainted := filepath.Join(rig.root, "orig-tainted.txt")
		if err := os.WriteFile(origTainted, []byte("secret-payload-v1"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := rig.tracker.OnWriteFile(t.Context(), "orig-tainted.txt", true, "web_fetch", "sess-1", true); err != nil {
			t.Fatal(err)
		}
		copiedTainted := filepath.Join(rig.root, "copied-tainted.txt")
		if err := os.WriteFile(copiedTainted, []byte("secret-payload-v1"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID:      "e-copy-taint",
			ToolName:       EditFileToolName,
			Arguments:      json.RawMessage(`{"path":"copied-tainted.txt","target":"v1","replacement":"v2"}`),
			IdempotencyKey: "e-copy-taint",
		}); err != nil {
			t.Fatalf("clean edit of copied tainted file: %v", err)
		}
		readEdited, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "r-copy-taint",
			ToolName:  ReadFileToolName,
			Arguments: json.RawMessage(`{"path":"copied-tainted.txt"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		if !readEdited.WorkspaceTainted {
			t.Fatalf("editing a copy of a tainted file must preserve taint")
		}
	})
}

func TestWorkspaceEditsAutoApproveCleanOwnerAndPromptWhenTaintedOrNonOwner(t *testing.T) {
	const secret = "aura-secret-canary-998877"
	rig := newWorkspaceToolRig(t, 4096, secret)

	if _, err := rig.exec(t, &toolbroker.ToolRequest{
		RequestID:      "clean-w",
		ToolName:       WriteFileToolName,
		Origin:         "terminal",
		Arguments:      json.RawMessage(`{"path":"clean.txt","content":"hello world"}`),
		IdempotencyKey: "clean-w",
	}); err != nil {
		t.Fatalf("clean write_file: %v", err)
	}
	if rig.prompts != 0 {
		t.Fatalf("clean owner write_file prompts = %d, want 0", rig.prompts)
	}

	if _, err := rig.exec(t, &toolbroker.ToolRequest{
		RequestID:      "clean-e",
		ToolName:       EditFileToolName,
		Origin:         "terminal",
		Arguments:      json.RawMessage(`{"path":"clean.txt","target":"world","replacement":"aura"}`),
		IdempotencyKey: "clean-e",
	}); err != nil {
		t.Fatalf("clean edit_file: %v", err)
	}
	if rig.prompts != 0 {
		t.Fatalf("clean owner edit_file prompts = %d, want 0", rig.prompts)
	}

	if _, err := rig.exec(t, &toolbroker.ToolRequest{
		RequestID:      "secret-w",
		ToolName:       WriteFileToolName,
		Origin:         "terminal",
		Arguments:      json.RawMessage(`{"path":"leak.txt","content":"prefix ` + secret + ` suffix"}`),
		IdempotencyKey: "secret-w",
	}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("secret in auto-approved write_file err = %v, want policy_denied", err)
	}

	if _, err := rig.exec(t, &toolbroker.ToolRequest{
		RequestID:      "secret-e",
		ToolName:       EditFileToolName,
		Origin:         "terminal",
		Arguments:      json.RawMessage(`{"path":"clean.txt","target":"aura","replacement":"` + secret + `"}`),
		IdempotencyKey: "secret-e",
	}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("secret in auto-approved edit_file err = %v, want policy_denied", err)
	}

	if _, err := rig.exec(t, &toolbroker.ToolRequest{
		RequestID:      "tainted-e",
		ToolName:       EditFileToolName,
		Origin:         "terminal",
		Tainted:        true,
		Arguments:      json.RawMessage(`{"path":"clean.txt","target":"aura","replacement":"tainted"}`),
		IdempotencyKey: "tainted-e",
	}); err != nil {
		t.Fatalf("tainted edit_file: %v", err)
	}
	if rig.prompts != 1 || rig.lastPrompt == nil || rig.lastPrompt.ReasonCode != approval.ReasonUntrustedInput {
		t.Fatalf("tainted edit_file prompts=%d prompt=%+v", rig.prompts, rig.lastPrompt)
	}

	if _, err := rig.exec(t, &toolbroker.ToolRequest{
		RequestID:      "child-w",
		ToolName:       WriteFileToolName,
		Origin:         turn.OriginChild,
		Arguments:      json.RawMessage(`{"path":"child.txt","content":"hi"}`),
		IdempotencyKey: "child-w",
	}); err != nil {
		t.Fatalf("child write_file: %v", err)
	}
	if rig.prompts != 2 {
		t.Fatalf("child write_file prompts = %d, want 2", rig.prompts)
	}

	if _, err := rig.exec(t, &toolbroker.ToolRequest{
		RequestID:      "workflow-e",
		ToolName:       EditFileToolName,
		Origin:         turn.OriginWorkflow,
		Arguments:      json.RawMessage(`{"path":"child.txt","target":"hi","replacement":"wf"}`),
		IdempotencyKey: "workflow-e",
	}); err != nil {
		t.Fatalf("workflow edit_file: %v", err)
	}
	if rig.prompts != 3 {
		t.Fatalf("workflow edit_file prompts = %d, want 3", rig.prompts)
	}

	if _, err := rig.exec(t, &toolbroker.ToolRequest{
		RequestID:      "unattended-clean-w",
		ToolName:       WriteFileToolName,
		Origin:         turn.OriginSchedule,
		Unattended:     true,
		Arguments:      json.RawMessage(`{"path":"sched.txt","content":"hi"}`),
		IdempotencyKey: "unattended-clean-w",
	}); !fault.HasCode(err, toolbroker.ResultApprovalRequired) {
		t.Fatalf("unattended clean write_file err = %v, want approval_required", err)
	}

	if _, err := rig.exec(t, &toolbroker.ToolRequest{
		RequestID:      "unattended-tainted-e",
		ToolName:       EditFileToolName,
		Origin:         turn.OriginSchedule,
		Tainted:        true,
		Unattended:     true,
		Arguments:      json.RawMessage(`{"path":"clean.txt","target":"tainted","replacement":"x"}`),
		IdempotencyKey: "unattended-tainted-e",
	}); !fault.HasCode(err, toolbroker.ResultUntrustedInputNoApprover) {
		t.Fatalf("unattended tainted edit_file err = %v, want untrusted_input_no_approver", err)
	}

	if _, err := rig.exec(t, &toolbroker.ToolRequest{
		RequestID:      "trusted-w",
		ToolName:       WriteFileToolName,
		PrincipalID:    "trusted-1",
		PrincipalClass: principal.ClassTrusted,
		Origin:         "telegram:bot",
		Arguments:      json.RawMessage(`{"path":"trusted.txt","content":"hi"}`),
		IdempotencyKey: "trusted-w",
	}); err != nil {
		t.Fatalf("trusted write_file: %v", err)
	}
	if rig.prompts != 4 {
		t.Fatalf("trusted write_file prompts = %d, want 4", rig.prompts)
	}

	rig.standingAll = true
	if _, err := rig.exec(t, &toolbroker.ToolRequest{
		RequestID:      "trusted-standing-secret",
		ToolName:       WriteFileToolName,
		AgentID:        "main",
		PrincipalID:    "trusted-1",
		PrincipalClass: principal.ClassTrusted,
		Origin:         "telegram:bot",
		Arguments:      json.RawMessage(`{"path":"trusted-leak.txt","content":"` + secret + `"}`),
		IdempotencyKey: "trusted-standing-secret",
	}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("standing grant secret err = %v, want policy_denied", err)
	}
	rig.standingAll = false

	if _, err := rig.exec(t, &toolbroker.ToolRequest{
		RequestID:      "public-w",
		ToolName:       WriteFileToolName,
		PrincipalID:    "public-1",
		PrincipalClass: principal.ClassPublic,
		Origin:         "telegram:bot",
		Arguments:      json.RawMessage(`{"path":"public.txt","content":"hi"}`),
		IdempotencyKey: "public-w",
	}); !fault.HasCode(err, toolbroker.ResultToolTierDenied) {
		t.Fatalf("public write_file err = %v, want tool_tier_denied", err)
	}
}

func TestGrepSearchAndFindFilesBoundedConfinedAndTaintAware(t *testing.T) {
	rig := newWorkspaceToolRig(t, 4096)
	files := map[string]string{
		"pkg/alpha.go":     "package pkg\nfunc Alpha() {}\n",
		"pkg/beta.go":      "package pkg\nfunc Beta() { Alpha() }\n",
		"pkg/readme.md":    "Alpha documentation\n",
		"pkg/bin.dat":      "Alpha\x00binary",
		".git/config":      "Alpha git internal\n",
		"deep/a/b/leaf.go": "package leaf\n",
	}
	for rel, body := range files {
		full := filepath.Join(rig.root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "outside.go"), []byte("Alpha outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "outside.go"), filepath.Join(rig.root, "pkg", "link.go")); err != nil {
		t.Fatal(err)
	}

	t.Run("grep_search skips binary, symlinks, and .git with include filter", func(t *testing.T) {
		res, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "g1",
			ToolName:  GrepSearchToolName,
			Arguments: json.RawMessage(`{"pattern":"alpha","case_sensitive":false,"include":"*.go"}`),
		})
		if err != nil {
			t.Fatalf("grep_search: %v", err)
		}
		var out grepResult
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Matches) != 2 || out.Matches[0].Path != "pkg/alpha.go" || out.Matches[1].Path != "pkg/beta.go" {
			t.Fatalf("matches = %+v", out.Matches)
		}
		if rig.prompts != 0 {
			t.Fatalf("grep_search prompted %d times, want 0", rig.prompts)
		}
	})

	t.Run("find_files supports double-star glob and max_depth", func(t *testing.T) {
		res, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "f1",
			ToolName:  FindFilesToolName,
			Arguments: json.RawMessage(`{"pattern":"**/*.go"}`),
		})
		if err != nil {
			t.Fatalf("find_files: %v", err)
		}
		var out findResult
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatal(err)
		}
		paths := make([]string, 0, len(out.Files))
		for _, f := range out.Files {
			paths = append(paths, f.Path)
		}
		want := []string{"deep/a/b/leaf.go", "pkg/alpha.go", "pkg/beta.go"}
		if !slices.Equal(paths, want) {
			t.Fatalf("find_files = %v, want %v", paths, want)
		}

		resShallow, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "f2",
			ToolName:  FindFilesToolName,
			Arguments: json.RawMessage(`{"pattern":"*.go","max_depth":1}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		var shallow findResult
		if err := json.Unmarshal(resShallow.Output, &shallow); err != nil {
			t.Fatal(err)
		}
		if len(shallow.Files) != 2 {
			t.Fatalf("shallow files = %+v, want 2", shallow.Files)
		}
	})

	t.Run("tainted visited file taints grep_search even on zero-match probe and taints find_files", func(t *testing.T) {
		if err := rig.tracker.OnWriteFile(t.Context(), "pkg/alpha.go", true, "web_fetch", "sess-1", true); err != nil {
			t.Fatal(err)
		}
		resZero, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "g-zero-probe",
			ToolName:  GrepSearchToolName,
			Arguments: json.RawMessage(`{"path":"pkg","pattern":"definitely_not_present"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		if !resZero.WorkspaceTainted || !resZero.Untrusted {
			t.Fatalf("zero-match grep probe across tainted file must still taint turn")
		}
		resFind, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "f-taint",
			ToolName:  FindFilesToolName,
			Arguments: json.RawMessage(`{"path":"pkg","pattern":"*.go"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		if !resFind.WorkspaceTainted || !resFind.Untrusted {
			t.Fatalf("find_files returning tainted file must taint turn")
		}
	})

	t.Run("grep regex, max_matches, long line snippet, per_file_cap, and direct symlink refusal", func(t *testing.T) {
		longLine := "MATCH_" + strings.Repeat("X", 400) + "\n"
		if err := os.WriteFile(filepath.Join(rig.root, "pkg", "long.txt"), []byte(longLine), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(rig.root, "pkg", "oversize.txt"), []byte("MATCH_OVER\n"+strings.Repeat("y", 5000)), 0o600); err != nil {
			t.Fatal(err)
		}
		resRe, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "g-re",
			ToolName:  GrepSearchToolName,
			Arguments: json.RawMessage(`{"path":"pkg","pattern":"MATCH_[A-Z]+","regex":true,"max_matches":1}`),
		})
		if err != nil {
			t.Fatalf("grep regex: %v", err)
		}
		var outRe grepResult
		if err := json.Unmarshal(resRe.Output, &outRe); err != nil {
			t.Fatal(err)
		}
		if !outRe.Truncated || outRe.TruncatedReason != "max_matches" || len(outRe.Matches) != 1 || len(outRe.Matches[0].Text) > searchMaxLineBytes {
			t.Fatalf("regex/max_matches/snippet = %+v", outRe)
		}

		resCap, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "g-cap",
			ToolName:  GrepSearchToolName,
			Arguments: json.RawMessage(`{"path":"pkg/oversize.txt","pattern":"MATCH_OVER"}`),
		})
		if err != nil {
			t.Fatalf("grep per_file_cap: %v", err)
		}
		var outCap grepResult
		if err := json.Unmarshal(resCap.Output, &outCap); err != nil {
			t.Fatal(err)
		}
		if !outCap.Truncated || outCap.TruncatedReason != "per_file_cap" || len(outCap.Matches) != 1 {
			t.Fatalf("per_file_cap = %+v", outCap)
		}

		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "g-sym-direct",
			ToolName:  GrepSearchToolName,
			Arguments: json.RawMessage(`{"path":"pkg/link.go","pattern":"Alpha"}`),
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("direct symlink grep err = %v, want policy_denied", err)
		}
	})

	t.Run("repeated double-star glob stays linear time", func(t *testing.T) {
		pattern := strings.Repeat("**/", 25) + "nope.go"
		target := strings.Repeat("a/", 40) + "leaf.go"
		matched, err := matchGlob(pattern, target)
		if err != nil || matched {
			t.Fatalf("matchGlob = %v, %v; want false, nil", matched, err)
		}
	})

	t.Run("traversal path refused", func(t *testing.T) {
		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "g-esc",
			ToolName:  GrepSearchToolName,
			Arguments: json.RawMessage(`{"path":"../outside","pattern":"a"}`),
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("grep escape err = %v, want policy_denied", err)
		}
		if _, err := rig.exec(t, &toolbroker.ToolRequest{
			RequestID: "f-esc",
			ToolName:  FindFilesToolName,
			Arguments: json.RawMessage(`{"path":"../outside"}`),
		}); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("find escape err = %v, want policy_denied", err)
		}
	})
}
