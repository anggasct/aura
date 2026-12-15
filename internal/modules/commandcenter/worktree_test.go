package commandcenter

import (
	"context"
	"slices"
	"testing"
	"time"

	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type worktreeFakeLauncher struct {
	spawnReq  *WorkerSpawnRequest
	cleanedUp []string
}

func (f *worktreeFakeLauncher) SpawnWorker(_ context.Context, req *WorkerSpawnRequest) (WorkerSpawnResult, error) {
	cp := *req
	f.spawnReq = &cp
	return WorkerSpawnResult{
		ChildID:        "ch-wt-1",
		ChildSessionID: "child:ch-wt-1",
		AgentID:        req.TargetAgentID,
		State:          "queued",
		WorkspaceRoot:  "/tmp/worktrees/ch-wt-1",
		WorktreeBranch: "aura/wt/ch-wt-1",
	}, nil
}

func (f *worktreeFakeLauncher) MessageWorker(_ context.Context, _, _, _ string, _, _ bool, _ string) error {
	return nil
}

func (f *worktreeFakeLauncher) CancelWorker(_ context.Context, _ string) (string, error) {
	return "cancelled", nil
}

func (f *worktreeFakeLauncher) GetWorker(_ context.Context, childID string) (WorkerStateView, bool, error) {
	return WorkerStateView{
		ChildID:        childID,
		ChildSessionID: "child:" + childID,
		State:          "succeeded",
		Generation:     1,
	}, true, nil
}

func (f *worktreeFakeLauncher) SubscribeSettlements(_ func(childID string)) func() {
	return func() {}
}

func (f *worktreeFakeLauncher) CleanupWorkerWorktree(_ context.Context, childID string) error {
	f.cleanedUp = append(f.cleanedUp, childID)
	return nil
}

func TestCommandCenterWorkerWorktreeMetadataAndFinishCleanup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openCommandCenterTestDB(t)
	seedTestSession(ctx, t, db, "sess-wt")
	seedTestSession(ctx, t, db, "child:ch-wt-1")
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	launcher := &worktreeFakeLauncher{}
	mgr, err := NewManager(&ManagerDeps{
		Config:   Default(),
		Store:    store,
		Launcher: launcher,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	snap, err := mgr.StartRun(ctx, &StartRunInput{
		SessionID:     "sess-wt",
		ParentTurnID:  "turn-1",
		ParentAgentID: "main",
		ParentOrigin:  turn.OriginHTTP,
		Title:         "Parallel refactor",
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	rec, err := mgr.SpawnWorker(ctx, &SpawnWorkerInput{
		RunID:          snap.RunID,
		WorkerName:     "worker-a",
		Role:           cc.WorkerRoleSpecialist,
		SessionID:      "sess-wt",
		TargetAgentID:  "engineer",
		Task:           "Refactor module A",
		WorkspaceMode:  "worktree",
		RepoPath:       "repo-a",
		BaseRef:        "main",
		PrincipalClass: principal.ClassOwner,
		Timeout:        time.Minute,
	})
	if err != nil {
		t.Fatalf("SpawnWorker: %v", err)
	}
	if launcher.spawnReq == nil || launcher.spawnReq.WorkspaceMode != "worktree" || launcher.spawnReq.RepoPath != "repo-a" || launcher.spawnReq.BaseRef != "main" {
		t.Fatalf("spawnReq = %+v, want worktree/repo-a/main", launcher.spawnReq)
	}
	if rec.WorkspaceRoot != "/tmp/worktrees/ch-wt-1" || rec.WorktreeBranch != "aura/wt/ch-wt-1" {
		t.Fatalf("rec worktree = (%q, %q), want (/tmp/worktrees/ch-wt-1, aura/wt/ch-wt-1)", rec.WorkspaceRoot, rec.WorktreeBranch)
	}

	gotSnap, err := mgr.GetSnapshot(ctx, snap.RunID, false)
	if err != nil {
		t.Fatalf("GetSnapshot: %v", err)
	}
	if len(gotSnap.Workers) != 1 || gotSnap.Workers[0].WorktreeBranch != "aura/wt/ch-wt-1" || gotSnap.Workers[0].WorkspaceRoot != "/tmp/worktrees/ch-wt-1" {
		t.Fatalf("snapshot workers = %+v, want worktree metadata", gotSnap.Workers)
	}

	mgr.SyncWorkerSettlement(ctx, "ch-wt-1")

	if _, err := mgr.FinishRun(ctx, snap.RunID, "sess-wt", cc.RunStateSucceeded); err != nil {
		t.Fatalf("FinishRun: %v", err)
	}
	if !slices.Contains(launcher.cleanedUp, "ch-wt-1") {
		t.Fatalf("cleanedUp = %v, want ch-wt-1", launcher.cleanedUp)
	}
}
