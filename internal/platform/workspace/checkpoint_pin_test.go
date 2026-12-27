package workspace_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/workspace"
)

func TestCheckpointPinExemptFromSessionCapAndCountsSymlinks(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openCheckpointTestDB(t)
	insertTestSession(t, db, "sess-pin")

	wsRoot := t.TempDir()
	writeTestFile(t, filepath.Join(wsRoot, "notes.txt"), "original\n")
	writeTestFile(t, filepath.Join(wsRoot, "target.txt"), "inside\n")
	if err := os.Symlink(filepath.Join(wsRoot, "target.txt"), filepath.Join(wsRoot, "link-inside.txt")); err != nil {
		t.Fatalf("symlink inside: %v", err)
	}
	outsideFile := filepath.Join(t.TempDir(), "outside.txt")
	writeTestFile(t, outsideFile, "outside\n")
	if err := os.Symlink(outsideFile, filepath.Join(wsRoot, "link-outside.txt")); err != nil {
		t.Fatalf("symlink outside: %v", err)
	}

	cfg := workspace.DefaultCheckpointConfig()
	cfg.MaxPerSession = 50
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	mgr, err := workspace.NewCheckpointManager(&workspace.CheckpointManagerDeps{
		DB:       db,
		DataRoot: t.TempDir(),
		Config:   cfg,
		Clock:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewCheckpointManager: %v", err)
	}

	pinned, err := mgr.Capture(ctx, &workspace.CaptureCheckpointRequest{
		SessionID:     "sess-pin",
		EventSequence: 1,
		Kind:          workspace.CheckpointKindPreTurn,
		WorkspaceRoot: wsRoot,
		Label:         "before shared task",
		PinnedUntil:   now.Add(14 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("Capture pinned: %v", err)
	}
	if pinned.PinnedUntil.IsZero() {
		t.Fatal("expected non-zero PinnedUntil on pinned checkpoint")
	}
	if pinned.SkippedSymlinks != 2 {
		t.Fatalf("SkippedSymlinks = %d, want 2", pinned.SkippedSymlinks)
	}

	for i := range 55 {
		now = now.Add(time.Second)
		writeTestFile(t, filepath.Join(wsRoot, "notes.txt"), fmt.Sprintf("version-%d\n", i))
		if _, err := mgr.Capture(ctx, &workspace.CaptureCheckpointRequest{
			SessionID:     "sess-pin",
			EventSequence: uint64(i + 2),
			Kind:          workspace.CheckpointKindPreTurn,
			WorkspaceRoot: wsRoot,
			Label:         fmt.Sprintf("turn-%d", i),
		}); err != nil {
			t.Fatalf("Capture unpinned %d: %v", i, err)
		}
	}

	got, found, err := mgr.Get(ctx, pinned.ID)
	if err != nil || !found {
		t.Fatalf("pinned checkpoint must survive >50 unpinned captures: found=%v err=%v", found, err)
	}
	if got.SkippedSymlinks != 2 {
		t.Fatalf("reloaded SkippedSymlinks = %d, want 2", got.SkippedSymlinks)
	}

	if _, err := mgr.Restore(ctx, pinned.ID); err != nil {
		t.Fatalf("Restore pinned: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(wsRoot, "notes.txt"))
	if err != nil {
		t.Fatalf("read restored notes.txt: %v", err)
	}
	if string(data) != "original\n" {
		t.Fatalf("restored notes.txt = %q, want %q", string(data), "original\n")
	}
}

func TestPathCanonicalizationAndOverlapRules(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	projA := filepath.Join(base, "project")
	projSub := filepath.Join(projA, "sub", "deep")
	projSibling := filepath.Join(base, "project2")
	for _, dir := range []string{projSub, projSibling} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	linkToA := filepath.Join(base, "alias-link")
	if err := os.Symlink(projA, linkToA); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	canonA, err := workspace.CanonicalizePath(projA)
	if err != nil {
		t.Fatalf("CanonicalizePath(projA): %v", err)
	}
	canonSub, err := workspace.CanonicalizePath(projSub)
	if err != nil {
		t.Fatalf("CanonicalizePath(projSub): %v", err)
	}
	canonSibling, err := workspace.CanonicalizePath(projSibling)
	if err != nil {
		t.Fatalf("CanonicalizePath(projSibling): %v", err)
	}
	canonLink, err := workspace.CanonicalizePath(linkToA)
	if err != nil {
		t.Fatalf("CanonicalizePath(link): %v", err)
	}
	canonMissing, err := workspace.CanonicalizePath(filepath.Join(linkToA, "future", "leaf"))
	if err != nil {
		t.Fatalf("CanonicalizePath(missing leaf): %v", err)
	}

	if canonLink != canonA {
		t.Fatalf("symlink canonicalized to %q, want %q", canonLink, canonA)
	}
	if !workspace.PathsOverlap(canonA, canonLink) {
		t.Fatal("same directory via symlink must overlap")
	}
	if !workspace.PathsOverlap(canonA, canonSub) || !workspace.PathsOverlap(canonSub, canonA) {
		t.Fatal("parent and nested subdirectory must overlap")
	}
	if !workspace.PathsOverlap(canonA, canonMissing) {
		t.Fatal("nonexistent leaf under symlinked project must overlap project")
	}
	if workspace.PathsOverlap(canonA, canonSibling) {
		t.Fatalf("sibling prefix directories %q and %q must not overlap", canonA, canonSibling)
	}
	if workspace.IsPathWithin(canonA, canonSibling) {
		t.Fatalf("sibling prefix directory %q must not be within %q", canonSibling, canonA)
	}

	outsideTarget := filepath.Join(projSibling, "secret-future.txt")
	danglingEscape := filepath.Join(projA, "dangling-link")
	if err := os.Symlink(outsideTarget, danglingEscape); err != nil {
		t.Fatalf("dangling symlink: %v", err)
	}
	canonDangling, err := workspace.CanonicalizePath(danglingEscape)
	if err != nil {
		t.Fatalf("CanonicalizePath(dangling): %v", err)
	}
	if workspace.IsPathWithin(canonA, canonDangling) {
		t.Fatalf("dangling symlink %q resolved to %q, must not be within %q", danglingEscape, canonDangling, canonA)
	}
	if !workspace.IsPathWithin(canonSibling, canonDangling) {
		t.Fatalf("dangling symlink %q resolved to %q, want inside %q", danglingEscape, canonDangling, canonSibling)
	}

	deepDir := filepath.Join(projA, "a", "b", "c", "d")
	shallowDir := filepath.Join(projA, "x")
	for _, dir := range []string{deepDir, shallowDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	linkUp := filepath.Join(deepDir, "link_up")
	if err := os.Symlink(shallowDir, linkUp); err != nil {
		t.Fatalf("symlink link_up: %v", err)
	}
	relDangling := filepath.Join(shallowDir, "escape")
	if err := os.Symlink(filepath.Join("..", "..", "outside", "nope"), relDangling); err != nil {
		t.Fatalf("symlink escape: %v", err)
	}
	canonDepthEscape, err := workspace.CanonicalizePath(filepath.Join(linkUp, "escape"))
	if err != nil {
		t.Fatalf("CanonicalizePath(depth-shortening escape): %v", err)
	}
	if workspace.IsPathWithin(canonA, canonDepthEscape) {
		t.Fatalf("relative dangling symlink via depth-shortening symlink resolved to %q, must not be within %q", canonDepthEscape, canonA)
	}
	canonOutside, err := workspace.CanonicalizePath(filepath.Join(base, "outside", "nope"))
	if err != nil {
		t.Fatalf("CanonicalizePath(expected outside): %v", err)
	}
	if canonDepthEscape != canonOutside {
		t.Fatalf("relative dangling symlink via depth-shortening symlink = %q, want %q", canonDepthEscape, canonOutside)
	}

	loopA := filepath.Join(projA, "loop-a")
	loopB := filepath.Join(projA, "loop-b")
	if err := os.Symlink(loopB, loopA); err != nil {
		t.Fatalf("symlink loopA: %v", err)
	}
	if err := os.Symlink(loopA, loopB); err != nil {
		t.Fatalf("symlink loopB: %v", err)
	}
	if _, err := workspace.CanonicalizePath(loopA); err == nil {
		t.Fatal("symlink loop must fail CanonicalizePath")
	}

	for _, pair := range [][2]string{{"", canonA}, {canonA, ""}, {"   ", canonA}, {canonA, "   "}} {
		if workspace.IsPathWithin(pair[0], pair[1]) {
			t.Fatalf("IsPathWithin(%q, %q) = true, want false", pair[0], pair[1])
		}
		if workspace.PathsOverlap(pair[0], pair[1]) {
			t.Fatalf("PathsOverlap(%q, %q) = true, want false", pair[0], pair[1])
		}
	}
}

func TestInspectGitRepoAndWorktreeFailureCodes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	nonGit := t.TempDir()
	if st := workspace.InspectGitRepo(ctx, nonGit); st.IsGitRepo {
		t.Fatalf("expected non-git dir to have IsGitRepo=false, got %+v", st)
	}

	emptyRepo := t.TempDir()
	runGitCmd(t, emptyRepo, "init")
	stEmpty := workspace.InspectGitRepo(ctx, emptyRepo)
	if !stEmpty.IsGitRepo || stEmpty.HasCommit {
		t.Fatalf("empty git repo status = %+v, want IsGitRepo=true HasCommit=false", stEmpty)
	}
	_, err := workspace.CreateWorktree(ctx, &workspace.CreateWorktreeOptions{
		RepoPath:        emptyRepo,
		WorktreeBaseDir: t.TempDir(),
		ID:              "ch-no-commit",
	})
	if !fault.HasCode(err, workspace.ErrorCodeWorktreeNoCommit) {
		t.Fatalf("CreateWorktree on empty repo err = %v, want %s", err, workspace.ErrorCodeWorktreeNoCommit)
	}

	writeTestFile(t, filepath.Join(emptyRepo, "file.txt"), "v1\n")
	runGitCmd(t, emptyRepo, "add", "file.txt")
	runGitCmd(t, emptyRepo, "commit", "-m", "initial")

	stClean := workspace.InspectGitRepo(ctx, emptyRepo)
	if !stClean.IsGitRepo || !stClean.HasCommit || stClean.Uncommitted {
		t.Fatalf("clean repo status = %+v, want IsGitRepo=true HasCommit=true Uncommitted=false", stClean)
	}
	writeTestFile(t, filepath.Join(emptyRepo, "file.txt"), "dirty\n")
	stDirty := workspace.InspectGitRepo(ctx, emptyRepo)
	if !stDirty.Uncommitted {
		t.Fatalf("dirty repo status = %+v, want Uncommitted=true", stDirty)
	}

	_, err = workspace.CreateWorktree(ctx, &workspace.CreateWorktreeOptions{
		RepoPath:        emptyRepo,
		WorktreeBaseDir: t.TempDir(),
		ID:              "ch-no-space",
		MinFreeBytes:    100 << 20,
		FreeSpaceFn:     func(string) (int64, error) { return 1024, nil },
	})
	if !fault.HasCode(err, workspace.ErrorCodeWorktreeNoSpace) {
		t.Fatalf("CreateWorktree with full disk err = %v, want %s", err, workspace.ErrorCodeWorktreeNoSpace)
	}

	subDir := filepath.Join(emptyRepo, "sub")
	if err := os.MkdirAll(subDir, 0o700); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	if _, err := workspace.CreateWorktree(ctx, &workspace.CreateWorktreeOptions{
		RepoPath:        subDir,
		ConfineRoot:     subDir,
		WorktreeBaseDir: t.TempDir(),
		ID:              "ch-escape-create",
	}); !fault.HasCode(err, workspace.ErrorCodeOutside) {
		t.Fatalf("CreateWorktree escaping ConfineRoot err = %v, want %s", err, workspace.ErrorCodeOutside)
	}
	if _, _, err := workspace.EnsureWorktree(ctx, &workspace.CreateWorktreeOptions{
		RepoPath:        subDir,
		ConfineRoot:     subDir,
		WorktreeBaseDir: t.TempDir(),
		ID:              "ch-escape-ensure",
	}); !fault.HasCode(err, workspace.ErrorCodeOutside) {
		t.Fatalf("EnsureWorktree escaping ConfineRoot err = %v, want %s", err, workspace.ErrorCodeOutside)
	}
}
