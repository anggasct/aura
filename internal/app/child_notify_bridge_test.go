package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/staff"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

// A group reports on its own workers. Everything else that runs in the background
// has only this notification.
func TestWorkWithoutAGroupStillNotifiesTheOwner(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)
	rig := setupUnifiedNotifyRig(t, now)
	sessions := turnstore.NewSessionService(rig.db)
	childMod, err := child.New(&child.ModuleDeps{DB: rig.db, Sessions: sessions})
	if err != nil {
		t.Fatalf("child.New: %v", err)
	}
	staffMod, err := staff.New(&staff.ModuleDeps{DB: rig.db, Catalog: staffSpecialistCatalog{}, Backend: &staffDelegationBackend{}})
	if err != nil {
		t.Fatalf("staff.New: %v", err)
	}
	if err := sessions.Create(ctx, &turn.Session{ID: "main/app/s1", OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("create chat: %v", err)
	}
	repo := initRulesWorktreeRepo(ctx, t)
	worktree, err := workspace.CreateWorktree(ctx, &workspace.CreateWorktreeOptions{RepoPath: repo, WorktreeBaseDir: t.TempDir(), ID: "solo", BranchPrefix: "aura/"})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(worktree.Path, "new.txt"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write change: %v", err)
	}
	add := func(run *child.Run) {
		t.Helper()
		if err := sessions.Create(ctx, &turn.Session{ID: "child:" + run.ID, OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatalf("create child chat: %v", err)
		}
		run.IdempotencyKey, run.ChildSessionID, run.DurableKey = run.ID, "child:"+run.ID, "child/"+run.ID
		run.ParentSessionID, run.ParentTurnID, run.ParentInvocation, run.ContextDigest = "main/app/s1", "t1", "i1", "d"
		run.GrantsJSON, run.BudgetJSON, run.AgentID = "[]", "{}", "main"
		run.Background, run.Deadline, run.CreatedAt, run.UpdatedAt = true, now.Add(time.Minute), now, now
		if err := childMod.Store().InsertRun(ctx, run); err != nil {
			t.Fatalf("InsertRun(%s): %v", run.ID, err)
		}
	}
	add(&child.Run{ID: "ch-failed", State: child.StatusFailed, TaskSummary: "Sort the photos"})
	add(&child.Run{ID: "ch-grouped", State: child.StatusFailed, GroupBound: true})
	add(&child.Run{ID: "ch-ready", State: child.StatusSucceeded, SuppressCompletionWakeup: true, WorkspaceRoot: worktree.Path, WorktreeBranch: worktree.Branch, WorktreeRepo: repo, WorktreeBaseCommit: worktree.BaseCommit})
	add(&child.Run{ID: "ch-reported", State: child.StatusSucceeded, WorkspaceRoot: worktree.Path, WorktreeBranch: worktree.Branch, WorktreeRepo: repo, WorktreeBaseCommit: worktree.BaseCommit})

	bridge := newChildNotifyBridge(sessions, childMod, staffMod, rig.notifier)
	t.Cleanup(bridge.Close)
	for _, id := range []string{"ch-failed", "ch-grouped", "ch-ready", "ch-reported"} {
		childMod.ActivityBus().Publish(child.ActivityEvent{ChildID: id, Progress: true})
	}
	sent := func() map[string]string {
		t.Helper()
		if err := rig.disp.ProcessOnce(ctx); err != nil {
			t.Fatalf("ProcessOnce: %v", err)
		}
		titles := map[string]string{}
		for _, push := range rig.capSender.drain() {
			titles[push.payload.Ref] = push.payload.Title
		}
		return titles
	}
	if got := sent(); len(got) != 0 {
		t.Fatalf("progress alone notified the owner: %v", got)
	}
	for _, id := range []string{"ch-failed", "ch-grouped", "ch-ready", "ch-reported"} {
		childMod.ActivityBus().Publish(child.ActivityEvent{ChildID: id})
	}
	staffMod.Clarifications().Bus().NotifyLifecycle(&staff.ClarificationRecord{
		TokenID: "tok-1", ChildID: "ch-grouped", ParentSessionID: "main/app/s1", Question: "Which album?", State: staff.ClarificationStatePending, ExpiresAt: now.Add(time.Hour),
	})

	got := sent()
	want := map[string]string{"live_agents:child:ch-failed": "Something didn't work", "live_agents:child:ch-ready": "Changes are ready"}
	for ref, title := range want {
		if got[ref] != title {
			t.Errorf("%s = %q, want %q", ref, got[ref], title)
		}
	}
	if _, asked := got["tok-1"]; !asked {
		t.Errorf("the worker's question did not reach the phone: %v", got)
	}
	if len(got) != len(want)+1 {
		t.Errorf("notifications = %v, want only the two results and the question", got)
	}
}
