package workspace_test

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/workspace"
)

func openCheckpointTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	sessionSchema := sqlite.StaticSchema{
		Name: "test_session",
		SQL:  `CREATE TABLE session (id TEXT PRIMARY KEY);`,
	}
	migrations, err := sqlite.History(sessionSchema, workspace.Schema())
	if err != nil {
		t.Fatalf("build workspace migrations: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, migrations); err != nil {
		t.Fatalf("migrate workspace schema: %v", err)
	}
	return db
}

func insertTestSession(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO session (id) VALUES (?)`, id); err != nil {
		t.Fatalf("insert session %s: %v", id, err)
	}
}

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestCheckpointCaptureParallelAndNonGitAndGitIsolation(t *testing.T) {
	t.Parallel()
	db := openCheckpointTestDB(t)
	insertTestSession(t, db, "sess-1")
	dataRoot := t.TempDir()

	mgr, err := workspace.NewCheckpointManager(&workspace.CheckpointManagerDeps{
		DB:       db,
		DataRoot: dataRoot,
		Config:   workspace.DefaultCheckpointConfig(),
	})
	if err != nil {
		t.Fatalf("NewCheckpointManager: %v", err)
	}

	t.Run("non-git workspace and parallel pre_turn deduplication", func(t *testing.T) {
		ws := t.TempDir()
		writeTestFile(t, filepath.Join(ws, "hello.txt"), "v1\n")

		const workers = 6
		results := make([]workspace.Checkpoint, workers)
		errs := make([]error, workers)
		var wg sync.WaitGroup
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				results[idx], errs[idx] = mgr.Capture(t.Context(), &workspace.CaptureCheckpointRequest{
					SessionID:     "sess-1",
					TurnID:        "turn-1",
					EventSequence: 3,
					Kind:          workspace.CheckpointKindPreTurn,
					WorkspaceRoot: ws,
					Label:         "before turn 1",
				})
			}(i)
		}
		wg.Wait()

		firstID := ""
		for i := range workers {
			if errs[i] != nil {
				t.Fatalf("worker %d capture failed: %v", i, errs[i])
			}
			if firstID == "" {
				firstID = results[i].ID
			}
			if results[i].ID != firstID {
				t.Fatalf("worker %d got checkpoint %s, want %s", i, results[i].ID, firstID)
			}
		}

		list, err := mgr.List(t.Context(), "sess-1", 10)
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if len(list) != 1 {
			t.Fatalf("checkpoint count = %d, want 1", len(list))
		}
		if list[0].GitHeadOID != "" {
			t.Fatalf("non-git workspace git_head_oid = %q, want empty", list[0].GitHeadOID)
		}
		if _, err := os.Stat(filepath.Join(ws, ".git")); !os.IsNotExist(err) {
			t.Fatalf("non-git workspace must not gain .git directory")
		}
	})

	t.Run("git workspace zero dot-git pollution", func(t *testing.T) {
		insertTestSession(t, db, "sess-git")
		ws := t.TempDir()
		runGitCmd(t, ws, "init", "-b", "main")
		writeTestFile(t, filepath.Join(ws, "app.go"), "package main\n")
		runGitCmd(t, ws, "add", ".")
		runGitCmd(t, ws, "commit", "-m", "initial")
		headBefore := runGitCmd(t, ws, "rev-parse", "HEAD")
		refsBefore := runGitCmd(t, ws, "show-ref")

		chk, err := mgr.Capture(t.Context(), &workspace.CaptureCheckpointRequest{
			SessionID:     "sess-git",
			TurnID:        "turn-git-1",
			EventSequence: 1,
			Kind:          workspace.CheckpointKindPreTurn,
			WorkspaceRoot: ws,
		})
		if err != nil {
			t.Fatalf("Capture git workspace: %v", err)
		}
		if chk.GitHeadOID != headBefore {
			t.Fatalf("git_head_oid = %q, want %q", chk.GitHeadOID, headBefore)
		}
		refsAfter := runGitCmd(t, ws, "show-ref")
		if refsAfter != refsBefore {
			t.Fatalf("git refs changed: before=%q after=%q", refsBefore, refsAfter)
		}
		if status := runGitCmd(t, ws, "status", "--porcelain=v1"); status != "" {
			t.Fatalf("git status polluted: %q", status)
		}
	})
}

func TestCheckpointSkipsEscapingSymlinksAndLargeFilesAndGitignore(t *testing.T) {
	t.Parallel()
	db := openCheckpointTestDB(t)
	insertTestSession(t, db, "sess-limits")

	cfg := workspace.DefaultCheckpointConfig()
	cfg.MaxFileBytes = 64 << 10
	mgr, err := workspace.NewCheckpointManager(&workspace.CheckpointManagerDeps{
		DB:       db,
		DataRoot: t.TempDir(),
		Config:   cfg,
	})
	if err != nil {
		t.Fatalf("NewCheckpointManager: %v", err)
	}

	ws := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.txt")
	writeTestFile(t, outsideFile, "outside-secret")
	if err := os.Symlink(outsideFile, filepath.Join(ws, "escape.link")); err != nil {
		t.Fatalf("create escaping symlink: %v", err)
	}
	writeTestFile(t, filepath.Join(ws, ".gitignore"), "*.ignored\n")
	writeTestFile(t, filepath.Join(ws, "skip.ignored"), "ignored content")
	writeTestFile(t, filepath.Join(ws, "keep.txt"), "kept")
	bigData := strings.Repeat("x", (64<<10)+1024)
	writeTestFile(t, filepath.Join(ws, "huge.bin"), bigData)

	chk, err := mgr.Capture(t.Context(), &workspace.CaptureCheckpointRequest{
		SessionID:     "sess-limits",
		TurnID:        "turn-1",
		EventSequence: 1,
		Kind:          workspace.CheckpointKindPreTurn,
		WorkspaceRoot: ws,
	})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if chk.SkippedLargeFiles != 1 {
		t.Fatalf("skipped_large_files = %d, want 1", chk.SkippedLargeFiles)
	}
	if chk.SkippedSymlinks != 1 {
		t.Fatalf("skipped_symlinks = %d, want 1", chk.SkippedSymlinks)
	}
	if chk.FileCount != 2 {
		t.Fatalf("file_count = %d, want 2 (.gitignore and keep.txt)", chk.FileCount)
	}
}

func TestCheckpointDiffRestoreReversibilityAndTaintAndCascade(t *testing.T) {
	t.Parallel()
	db := openCheckpointTestDB(t)
	insertTestSession(t, db, "sess-rw")

	ws := t.TempDir()
	runGitCmd(t, ws, "init", "-b", "main")
	writeTestFile(t, filepath.Join(ws, "a.txt"), "alpha-v1\n")
	writeTestFile(t, filepath.Join(ws, "b.txt"), "beta-v1\n")
	runGitCmd(t, ws, "add", ".")
	runGitCmd(t, ws, "commit", "-m", "init")

	taintStore := workspace.NewTaintStore(db)
	tracker := workspace.NewTracker(ws, taintStore, 0, nil, nil)

	mgr, err := workspace.NewCheckpointManager(&workspace.CheckpointManagerDeps{
		DB:       db,
		DataRoot: t.TempDir(),
		Config:   workspace.DefaultCheckpointConfig(),
		Tracker:  tracker,
	})
	if err != nil {
		t.Fatalf("NewCheckpointManager: %v", err)
	}

	chk, err := mgr.Capture(t.Context(), &workspace.CaptureCheckpointRequest{
		SessionID:     "sess-rw",
		TurnID:        "turn-1",
		EventSequence: 2,
		Kind:          workspace.CheckpointKindPreTurn,
		WorkspaceRoot: ws,
	})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}

	writeTestFile(t, filepath.Join(ws, "a.txt"), "alpha-v2\n")
	if err := os.Remove(filepath.Join(ws, "b.txt")); err != nil {
		t.Fatalf("remove b.txt: %v", err)
	}
	writeTestFile(t, filepath.Join(ws, "sub", "c.txt"), "gamma-new\n")

	diff, err := mgr.Diff(t.Context(), chk.ID)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if !slices.Contains(diff.Modified, "a.txt") || !slices.Contains(diff.Deleted, "b.txt") || !slices.Contains(diff.Added, "sub/c.txt") {
		t.Fatalf("unexpected diff: %+v", diff)
	}
	if diff.TotalChanges != 3 {
		t.Fatalf("total_changes = %d, want 3", diff.TotalChanges)
	}

	listBefore, err := mgr.List(t.Context(), "sess-rw", 10)
	if err != nil {
		t.Fatalf("List before restore: %v", err)
	}
	if len(listBefore) != 1 {
		t.Fatalf("Diff must not insert DB row; got %d rows", len(listBefore))
	}

	res, err := mgr.Restore(t.Context(), chk.ID)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if res.SafetyCheckpointID == "" {
		t.Fatalf("expected non-empty safety_checkpoint_id")
	}
	gotA, err := os.ReadFile(filepath.Join(ws, "a.txt"))
	if err != nil || string(gotA) != "alpha-v1\n" {
		t.Fatalf("a.txt = %q (err=%v), want alpha-v1", string(gotA), err)
	}
	gotB, err := os.ReadFile(filepath.Join(ws, "b.txt"))
	if err != nil || string(gotB) != "beta-v1\n" {
		t.Fatalf("b.txt = %q (err=%v), want beta-v1", string(gotB), err)
	}
	if _, err := os.Stat(filepath.Join(ws, "sub", "c.txt")); !os.IsNotExist(err) {
		t.Fatalf("sub/c.txt should be deleted after restore")
	}
	if _, err := os.Stat(filepath.Join(ws, ".git", "HEAD")); err != nil {
		t.Fatalf(".git/HEAD must remain intact after restore: %v", err)
	}

	if _, err := mgr.Restore(t.Context(), res.SafetyCheckpointID); err != nil {
		t.Fatalf("Restore safety checkpoint: %v", err)
	}
	gotA2, err := os.ReadFile(filepath.Join(ws, "a.txt"))
	if err != nil || string(gotA2) != "alpha-v2\n" {
		t.Fatalf("reversing rewind: a.txt = %q (err=%v), want alpha-v2", string(gotA2), err)
	}
	gotC2, err := os.ReadFile(filepath.Join(ws, "sub", "c.txt"))
	if err != nil || string(gotC2) != "gamma-new\n" {
		t.Fatalf("reversing rewind: sub/c.txt = %q (err=%v), want gamma-new", string(gotC2), err)
	}

	if _, err := db.ExecContext(t.Context(), `DELETE FROM session WHERE id = ?`, "sess-rw"); err != nil {
		t.Fatalf("delete session: %v", err)
	}
	remaining, err := mgr.List(t.Context(), "sess-rw", 10)
	if err != nil {
		t.Fatalf("List after cascade delete: %v", err)
	}
	if len(remaining) != 0 {
		t.Fatalf("expected 0 checkpoints after session delete cascade, got %d", len(remaining))
	}
}

func TestCheckpointRetentionAndTaintPreservation(t *testing.T) {
	t.Parallel()
	db := openCheckpointTestDB(t)
	insertTestSession(t, db, "sess-ret")

	ws := t.TempDir()
	writeTestFile(t, filepath.Join(ws, "f.txt"), "v1")
	taintStore := workspace.NewTaintStore(db)
	tracker := workspace.NewTracker(ws, taintStore, 0, nil, nil)
	if _, err := taintStore.RecordWorkspaceWide(t.Context(), "untrusted_fetch", "sess-ret"); err != nil {
		t.Fatalf("RecordWorkspaceWide: %v", err)
	}

	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	cfg := workspace.DefaultCheckpointConfig()
	cfg.MaxPerSession = 2
	mgr, err := workspace.NewCheckpointManager(&workspace.CheckpointManagerDeps{
		DB:       db,
		DataRoot: t.TempDir(),
		Config:   cfg,
		Tracker:  tracker,
		Clock: func() time.Time {
			now = now.Add(time.Second)
			return now
		},
	})
	if err != nil {
		t.Fatalf("NewCheckpointManager: %v", err)
	}

	var firstChk workspace.Checkpoint
	for i := range 3 {
		chk, capErr := mgr.Capture(t.Context(), &workspace.CaptureCheckpointRequest{
			SessionID:     "sess-ret",
			EventSequence: uint64(i + 1),
			Kind:          workspace.CheckpointKindPreHarvest,
			WorkspaceRoot: ws,
		})
		if capErr != nil {
			t.Fatalf("Capture %d: %v", i, capErr)
		}
		if i == 0 {
			firstChk = chk
		}
		if !chk.Tainted {
			t.Fatalf("checkpoint %d tainted = false, want true", i)
		}
	}

	list, err := mgr.List(t.Context(), "sess-ret", 10)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("retention len = %d, want 2", len(list))
	}
	_, found, err := mgr.Get(t.Context(), firstChk.ID)
	if err != nil {
		t.Fatalf("Get pruned: %v", err)
	}
	if found {
		t.Fatalf("oldest checkpoint %s should have been pruned", firstChk.ID)
	}

	if _, err := mgr.ResolveTarget(t.Context(), "sess-ret", "nonexistent"); !fault.HasCode(err, workspace.ErrorCodeCheckpointNotFound) {
		t.Fatalf("ResolveTarget nonexistent err = %v, want checkpoint_not_found", err)
	}
	if _, err := mgr.List(context.Background(), "sess-ret", -1); !fault.HasCode(err, workspace.ErrorCodeInvalidArgument) {
		t.Fatalf("List negative limit err = %v, want invalid_argument", err)
	}
}

func TestCheckpointRestoreMaxPerSessionOneAndFileDirTransitions(t *testing.T) {
	t.Parallel()
	db := openCheckpointTestDB(t)
	insertTestSession(t, db, "sess-edge")

	ws := t.TempDir()
	writeTestFile(t, filepath.Join(ws, "swap"), "originally-a-file\n")
	writeTestFile(t, filepath.Join(ws, "dirswap", "nested.txt"), "originally-a-dir\n")

	cfg := workspace.DefaultCheckpointConfig()
	cfg.MaxPerSession = 1
	mgr, err := workspace.NewCheckpointManager(&workspace.CheckpointManagerDeps{
		DB:       db,
		DataRoot: t.TempDir(),
		Config:   cfg,
		LatestEventSequence: func(_ context.Context, _ string) (uint64, error) {
			return 42, nil
		},
	})
	if err != nil {
		t.Fatalf("NewCheckpointManager: %v", err)
	}

	chk, err := mgr.Capture(t.Context(), &workspace.CaptureCheckpointRequest{
		SessionID:     "sess-edge",
		TurnID:        "turn-1",
		EventSequence: 5,
		Kind:          workspace.CheckpointKindPreTurn,
		WorkspaceRoot: ws,
	})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}

	if err := os.Remove(filepath.Join(ws, "swap")); err != nil {
		t.Fatalf("remove swap file: %v", err)
	}
	writeTestFile(t, filepath.Join(ws, "swap", "child.txt"), "now-a-dir\n")

	if err := os.RemoveAll(filepath.Join(ws, "dirswap")); err != nil {
		t.Fatalf("remove dirswap dir: %v", err)
	}
	writeTestFile(t, filepath.Join(ws, "dirswap"), "now-a-file\n")

	res, err := mgr.Restore(t.Context(), chk.ID)
	if err != nil {
		t.Fatalf("Restore with MaxPerSession=1 and file<->dir transitions: %v", err)
	}
	gotSwap, err := os.ReadFile(filepath.Join(ws, "swap"))
	if err != nil || string(gotSwap) != "originally-a-file\n" {
		t.Fatalf("swap = %q (err=%v), want originally-a-file", string(gotSwap), err)
	}
	gotNested, err := os.ReadFile(filepath.Join(ws, "dirswap", "nested.txt"))
	if err != nil || string(gotNested) != "originally-a-dir\n" {
		t.Fatalf("dirswap/nested.txt = %q (err=%v), want originally-a-dir", string(gotNested), err)
	}

	safety, found, err := mgr.Get(t.Context(), res.SafetyCheckpointID)
	if err != nil || !found {
		t.Fatalf("safety checkpoint missing: found=%v err=%v", found, err)
	}
	if safety.EventSequence != 42 {
		t.Fatalf("safety checkpoint event_sequence = %d, want 42", safety.EventSequence)
	}

	if _, err := db.ExecContext(t.Context(), `UPDATE workspace_checkpoint SET shadow_repo = ? WHERE id = ?`, "/tmp/outside-shadow", safety.ID); err != nil {
		t.Fatalf("corrupt shadow_repo: %v", err)
	}
	if _, err := mgr.Diff(t.Context(), safety.ID); !fault.HasCode(err, workspace.ErrorCodeCheckpointCorrupt) {
		t.Fatalf("escaped shadow_repo err = %v, want workspace_checkpoint_corrupt", err)
	}

	if _, err := db.ExecContext(t.Context(), `UPDATE workspace_checkpoint SET tree_oid = ? WHERE id = ?`, "-badflag"+strings.Repeat("0", 32), safety.ID); err != nil {
		t.Fatalf("corrupt tree_oid: %v", err)
	}
	if _, err := mgr.Diff(t.Context(), safety.ID); !fault.HasCode(err, workspace.ErrorCodeCheckpointCorrupt) {
		t.Fatalf("non-hex tree_oid err = %v, want workspace_checkpoint_corrupt", err)
	}
}

func TestCheckpointMultiFolderPreTurnUniqueness(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openCheckpointTestDB(t)
	insertTestSession(t, db, "sess-multi")
	dataRoot := t.TempDir()

	mgr, err := workspace.NewCheckpointManager(&workspace.CheckpointManagerDeps{
		DB:       db,
		DataRoot: dataRoot,
		Config:   workspace.DefaultCheckpointConfig(),
	})
	if err != nil {
		t.Fatalf("NewCheckpointManager: %v", err)
	}

	folderA := t.TempDir()
	folderB := t.TempDir()
	writeTestFile(t, filepath.Join(folderA, "a.txt"), "alpha-v1\n")
	writeTestFile(t, filepath.Join(folderB, "b.txt"), "beta-v1\n")

	chkA, err := mgr.Capture(ctx, &workspace.CaptureCheckpointRequest{
		SessionID:     "sess-multi",
		TurnID:        "turn-multi-1",
		EventSequence: 5,
		Kind:          workspace.CheckpointKindPreTurn,
		WorkspaceRoot: folderA,
		ProjectID:     "proj_multi",
		FolderID:      "pfld_a",
		Label:         "before folder A mutation",
	})
	if err != nil {
		t.Fatalf("Capture folder A: %v", err)
	}

	chkB, err := mgr.Capture(ctx, &workspace.CaptureCheckpointRequest{
		SessionID:     "sess-multi",
		TurnID:        "turn-multi-1",
		EventSequence: 5,
		Kind:          workspace.CheckpointKindPreTurn,
		WorkspaceRoot: folderB,
		ProjectID:     "proj_multi",
		FolderID:      "pfld_b",
		Label:         "before folder B mutation",
	})
	if err != nil {
		t.Fatalf("Capture folder B: %v", err)
	}

	if chkA.ID == chkB.ID {
		t.Fatalf("two mutated folders in same turn collided on checkpoint ID %q", chkA.ID)
	}
	if chkA.ProjectID != "proj_multi" || chkA.FolderID != "pfld_a" {
		t.Fatalf("chkA metadata = (%q, %q), want (proj_multi, pfld_a)", chkA.ProjectID, chkA.FolderID)
	}
	if chkB.ProjectID != "proj_multi" || chkB.FolderID != "pfld_b" {
		t.Fatalf("chkB metadata = (%q, %q), want (proj_multi, pfld_b)", chkB.ProjectID, chkB.FolderID)
	}

	dupA, err := mgr.Capture(ctx, &workspace.CaptureCheckpointRequest{
		SessionID:     "sess-multi",
		TurnID:        "turn-multi-1",
		EventSequence: 5,
		Kind:          workspace.CheckpointKindPreTurn,
		WorkspaceRoot: folderA,
		ProjectID:     "proj_multi",
		FolderID:      "pfld_a",
		Label:         "duplicate folder A",
	})
	if err != nil {
		t.Fatalf("Capture duplicate folder A: %v", err)
	}
	if dupA.ID != chkA.ID {
		t.Fatalf("same (session, turn, folder) returned new id %q, want %q", dupA.ID, chkA.ID)
	}

	byProject, err := mgr.ListByProjectFolder(ctx, "proj_multi", "", 10)
	if err != nil || len(byProject) != 2 {
		t.Fatalf("ListByProjectFolder(proj_multi, '') = (%d, %v), want 2", len(byProject), err)
	}
	onlyA, err := mgr.ListByProjectFolder(ctx, "proj_multi", "pfld_a", 10)
	if err != nil || len(onlyA) != 1 || onlyA[0].ID != chkA.ID {
		t.Fatalf("ListByProjectFolder(proj_multi, pfld_a) = (%+v, %v), want [%s]", onlyA, err, chkA.ID)
	}

	writeTestFile(t, filepath.Join(folderA, "a.txt"), "alpha-v2\n")
	res, err := mgr.Restore(ctx, chkA.ID)
	if err != nil {
		t.Fatalf("Restore chkA: %v", err)
	}
	safety, found, err := mgr.Get(ctx, res.SafetyCheckpointID)
	if err != nil || !found {
		t.Fatalf("Get safety checkpoint: found=%v err=%v", found, err)
	}
	if safety.ProjectID != "proj_multi" || safety.FolderID != "pfld_a" {
		t.Fatalf("safety checkpoint lost project/folder metadata: (%q, %q)", safety.ProjectID, safety.FolderID)
	}
}
