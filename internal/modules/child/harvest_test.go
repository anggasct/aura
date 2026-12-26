package child_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

func runChildGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_AUTHOR_NAME=Worker",
		"GIT_AUTHOR_EMAIL=worker@example.com",
		"GIT_COMMITTER_NAME=Worker",
		"GIT_COMMITTER_EMAIL=worker@example.com",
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

func writeChildFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func TestChildrenDiffInspectionAuthorizationAndSecretRedaction(t *testing.T) {
	t.Parallel()
	vault := secret.New()
	const fakeSecret = "sk-live-super-secret-value-99999"
	vault.Set("API_KEY", fakeSecret)

	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema(), operation.Schema(), workspace.Schema(), child.Schema())
	now := time.Now().UTC().Truncate(time.Millisecond)
	parentSess := "main/terminal/owner"
	sessSvc := turnstore.NewSessionService(db)
	if err := sessSvc.Create(ctx, &turn.Session{
		ID: parentSess, OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create parent session: %v", err)
	}
	if err := sessSvc.Create(ctx, &turn.Session{
		ID: "child/c-diff", OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create child session: %v", err)
	}

	repoDir := t.TempDir()
	runChildGit(t, repoDir, "init", "-b", "main")
	writeChildFile(t, filepath.Join(repoDir, "README.md"), "base\n")
	runChildGit(t, repoDir, "add", ".")
	runChildGit(t, repoDir, "commit", "-m", "initial")

	wt, err := workspace.CreateWorktree(ctx, &workspace.CreateWorktreeOptions{
		RepoPath:        repoDir,
		WorktreeBaseDir: t.TempDir(),
		ID:              "c-diff",
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	const fakeAWSKey = "AKIAIOSFODNN7EXAMPLE"
	writeChildFile(t, filepath.Join(wt.Path, "secret_file.txt"), "token="+fakeSecret+"\naws="+fakeAWSKey+"\n")
	runChildGit(t, wt.Path, "add", "secret_file.txt")
	runChildGit(t, wt.Path, "commit", "-m", "add secret file")
	writeChildFile(t, filepath.Join(wt.Path, "README.md"), "dirty edit\n")

	store, err := child.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	if err := store.InsertRun(ctx, &child.Run{
		ID:                 "c-diff",
		IdempotencyKey:     "idemp-c-diff",
		ParentSessionID:    parentSess,
		ParentTurnID:       "turn-1",
		ParentInvocation:   "inv-c-diff",
		ChildSessionID:     "child/c-diff",
		DurableKey:         "dur-c-diff",
		ContextDigest:      "sha256:abc",
		GrantsJSON:         `{}`,
		BudgetJSON:         `{}`,
		State:              child.StatusSucceeded,
		Deadline:           now.Add(time.Hour),
		CreatedAt:          now,
		UpdatedAt:          now,
		WorkspaceRoot:      wt.Path,
		WorktreeBranch:     wt.Branch,
		WorktreeRepo:       wt.RepoRoot,
		WorktreeBaseCommit: wt.BaseCommit,
	}); err != nil {
		t.Fatalf("InsertRun: %v", err)
	}

	ops, err := child.NewOperations(&child.OperationDeps{
		Store:    store,
		Harvests: store,
		Sessions: sessSvc,
		Vault:    vault,
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{child.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})

	var diffDesc *operation.Descriptor
	for i := range child.Catalog().Descriptors {
		d := child.Catalog().Descriptors[i]
		if d.ID == "children.diff" {
			diffDesc = &d
		}
	}
	if diffDesc == nil || !diffDesc.UntrustedOutput || diffDesc.Risk != operation.RiskRead {
		t.Fatalf("children.diff descriptor = %+v, want RiskRead + UntrustedOutput=true", diffDesc)
	}

	unauthReq := operationtest.RequestFor(operation.ToolName("children.diff"), json.RawMessage(`{"id":"c-diff"}`), "unauth-diff")
	unauthReq.PrincipalID = "other-user"
	unauthReq.SessionID = "other-session"
	if execOut := rig.Execute(ctx, unauthReq); execOut.Class != toolbroker.ResultPolicyDenied && !fault.HasCode(execOut.Err, operation.ErrorCodePolicyDenied) {
		t.Fatalf("unauthorized children.diff: class=%s err=%v, want policy_denied", execOut.Class, execOut.Err)
	}

	crossSessReq := operationtest.RequestFor(operation.ToolName("children.diff"), json.RawMessage(`{"id":"c-diff"}`), "cross-sess-diff")
	crossSessReq.PrincipalID = principal.OwnerID
	crossSessReq.PrincipalClass = principal.ClassOwner
	crossSessReq.SessionID = "other-owner-session"
	if execOut := rig.Execute(ctx, crossSessReq); execOut.Class != toolbroker.ResultPolicyDenied && !fault.HasCode(execOut.Err, operation.ErrorCodePolicyDenied) {
		t.Fatalf("cross-session agent children.diff: class=%s err=%v, want policy_denied", execOut.Class, execOut.Err)
	}

	agentReq := operationtest.RequestFor(operation.ToolName("children.diff"), json.RawMessage(`{"id":"c-diff"}`), "auth-diff")
	agentReq.PrincipalID = principal.OwnerID
	agentReq.PrincipalClass = principal.ClassOwner
	agentReq.SessionID = parentSess
	execRes := rig.Execute(ctx, agentReq)
	if execRes.Err != nil || execRes.Class != toolbroker.ResultOK {
		t.Fatalf("children.diff via agent broker: class=%s err=%v output=%s", execRes.Class, execRes.Err, execRes.Output)
	}
	var out struct {
		ID           string   `json:"id"`
		CommitsAhead int      `json:"commits_ahead"`
		Dirty        bool     `json:"dirty"`
		ChangedFiles []string `json:"changed_files"`
		Patch        string   `json:"patch"`
	}
	if err := json.Unmarshal([]byte(execRes.Output), &out); err != nil {
		t.Fatalf("decode diff: %v", err)
	}
	if out.CommitsAhead != 1 || !out.Dirty {
		t.Fatalf("diff = %+v, want commits_ahead=1 dirty=true", out)
	}
	if !slices.Contains(out.ChangedFiles, "secret_file.txt") || !slices.Contains(out.ChangedFiles, "README.md") {
		t.Fatalf("changed_files = %v", out.ChangedFiles)
	}
	if strings.Contains(out.Patch, fakeSecret) || strings.Contains(out.Patch, fakeAWSKey) {
		t.Fatalf("children.diff leaked secret or built-in credential pattern in patch")
	}
}

type allowAllMergeGuard struct{}

func (allowAllMergeGuard) CheckAgentMerge(context.Context, string, int) error { return nil }

func TestChildrenMergeStrategiesCheckpointConflictTaintAndDiscard(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema(), operation.Schema(), workspace.Schema(), child.Schema())
	now := time.Now().UTC().Truncate(time.Millisecond)
	parentSess := "main/terminal/owner"
	sessSvc := turnstore.NewSessionService(db)
	if err := sessSvc.Create(ctx, &turn.Session{
		ID: parentSess, OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create parent session: %v", err)
	}

	repoDir := t.TempDir()
	wtBase := t.TempDir()
	runChildGit(t, repoDir, "init", "-b", "main")
	writeChildFile(t, filepath.Join(repoDir, "README.md"), "base\n")
	runChildGit(t, repoDir, "add", ".")
	runChildGit(t, repoDir, "commit", "-m", "initial")

	taintStore := workspace.NewTaintStore(db)
	tracker := workspace.NewTracker(repoDir, taintStore, 0, nil, nil)
	chkMgr, err := workspace.NewCheckpointManager(&workspace.CheckpointManagerDeps{
		DB:       db,
		DataRoot: t.TempDir(),
		Config:   workspace.DefaultCheckpointConfig(),
		Tracker:  tracker,
	})
	if err != nil {
		t.Fatalf("NewCheckpointManager: %v", err)
	}
	store, err := child.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	ops, err := child.NewOperations(&child.OperationDeps{
		Store:       store,
		Harvests:    store,
		Sessions:    sessSvc,
		Checkpoints: chkMgr,
		Tracker:     tracker,
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{child.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})

	for _, id := range []string{"children.merge", "children.discard"} {
		found := false
		for _, d := range child.Catalog().Descriptors {
			if d.ID == id {
				found = true
				if d.Exposure != operation.ExposureAgent || d.Risk != operation.RiskDestructive || !d.Preview {
					t.Fatalf("%s descriptor = %+v, want ExposureAgent + RiskDestructive + Preview=true", id, d)
				}
			}
		}
		if !found {
			t.Fatalf("missing descriptor %s", id)
		}
	}

	seedChild := func(id, state string, tainted bool) workspace.WorktreeInfo {
		t.Helper()
		wt, wtErr := workspace.CreateWorktree(ctx, &workspace.CreateWorktreeOptions{
			RepoPath:        repoDir,
			WorktreeBaseDir: wtBase,
			ID:              id,
		})
		if wtErr != nil {
			t.Fatalf("CreateWorktree %s: %v", id, wtErr)
		}
		cSess := "child/" + id
		if err := sessSvc.Create(ctx, &turn.Session{
			ID: cSess, OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("create child session: %v", err)
		}
		if err := store.InsertRun(ctx, &child.Run{
			ID:                 id,
			IdempotencyKey:     "idemp-" + id,
			ParentSessionID:    parentSess,
			ParentTurnID:       "turn-1",
			ParentInvocation:   "inv-" + id,
			ChildSessionID:     cSess,
			DurableKey:         "dur-" + id,
			ContextDigest:      "sha256:abc",
			GrantsJSON:         `{}`,
			BudgetJSON:         `{}`,
			State:              state,
			Deadline:           now.Add(time.Hour),
			CreatedAt:          now,
			UpdatedAt:          now,
			ParentTainted:      tainted,
			WorkspaceRoot:      wt.Path,
			WorktreeBranch:     wt.Branch,
			WorktreeRepo:       wt.RepoRoot,
			WorktreeBaseCommit: wt.BaseCommit,
		}); err != nil {
			t.Fatalf("InsertRun %s: %v", id, err)
		}
		return wt
	}

	ownerCaller := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		SessionID:   parentSess,
		Direct:      true,
	}

	wtMerge := seedChild("c-merge", child.StatusSucceeded, true)
	writeChildFile(t, filepath.Join(wtMerge.Path, "merged.txt"), "hello merged\n")
	runChildGit(t, wtMerge.Path, "add", "merged.txt")
	runChildGit(t, wtMerge.Path, "commit", "-m", "add merged")

	preview, err := rig.Registry.Preview(ctx, "children.merge", &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"id":"c-merge","strategy":"squash"}`),
	})
	if err != nil {
		t.Fatalf("preview children.merge: %v", err)
	}
	previewJoined := strings.Join(preview.Lines, "\n")
	if !strings.Contains(previewJoined, "TAINTED") || !strings.Contains(previewJoined, "c-merge") || !strings.Contains(previewJoined, wtMerge.Branch) {
		t.Fatalf("preview missing expected fields/taint banner: %s", previewJoined)
	}

	writeChildFile(t, filepath.Join(repoDir, "README.md"), "dirty target\n")
	if _, err := rig.Registry.Invoke(ctx, "children.merge", &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"id":"c-merge","strategy":"squash"}`),
	}); !fault.HasCode(err, child.ErrorCodeHarvestDirtyTarget) {
		t.Fatalf("dirty target merge err = %v, want child_harvest_dirty_target", err)
	}
	runChildGit(t, repoDir, "checkout", "--", "README.md")

	mergeRes, err := rig.Registry.Invoke(ctx, "children.merge", &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"id":"c-merge","strategy":"squash","cleanup":true}`),
	})
	if err != nil {
		t.Fatalf("children.merge: %v", err)
	}
	var mergeOut struct {
		CommitOID          string `json:"commit_oid"`
		SafetyCheckpointID string `json:"safety_checkpoint_id"`
		CleanedUp          bool   `json:"cleaned_up"`
		HarvestState       string `json:"harvest_state"`
	}
	if err := json.Unmarshal(mergeRes.Data, &mergeOut); err != nil {
		t.Fatalf("decode merge: %v", err)
	}
	if len(mergeOut.CommitOID) != 40 || mergeOut.SafetyCheckpointID == "" || !mergeOut.CleanedUp || mergeOut.HarvestState != child.HarvestStateMerged {
		t.Fatalf("unexpected merge output: %+v", mergeOut)
	}
	if _, err := os.Stat(wtMerge.Path); !os.IsNotExist(err) {
		t.Fatalf("worktree directory should be removed when cleanup=true")
	}
	hasTaint, err := tracker.HasRecords(ctx)
	if err != nil || !hasTaint {
		t.Fatalf("tainted child harvest must propagate workspace taint (has=%v, err=%v)", hasTaint, err)
	}

	if _, err := rig.Registry.Invoke(ctx, "children.merge", &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"id":"c-merge","strategy":"squash"}`),
	}); !fault.HasCode(err, child.ErrorCodeHarvestAlreadyDone) {
		t.Fatalf("duplicate merge err = %v, want child_harvest_already_done", err)
	}

	showRes, err := rig.Registry.Invoke(ctx, "children.show", &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"id":"c-merge"}`),
	})
	if err != nil {
		t.Fatalf("children.show: %v", err)
	}
	var shown struct {
		WorktreeBranch string `json:"worktree_branch"`
		HarvestState   string `json:"harvest_state"`
		HarvestCommit  string `json:"harvest_commit"`
	}
	if err := json.Unmarshal(showRes.Data, &shown); err != nil {
		t.Fatalf("decode show: %v", err)
	}
	if shown.HarvestState != child.HarvestStateMerged || shown.HarvestCommit != mergeOut.CommitOID || shown.WorktreeBranch != wtMerge.Branch {
		t.Fatalf("children.show harvest fields = %+v", shown)
	}

	wtConflict := seedChild("c-conflict", child.StatusSucceeded, false)
	writeChildFile(t, filepath.Join(wtConflict.Path, "README.md"), "child conflict\n")
	runChildGit(t, wtConflict.Path, "add", "README.md")
	runChildGit(t, wtConflict.Path, "commit", "-m", "conflict commit")
	writeChildFile(t, filepath.Join(repoDir, "README.md"), "main conflict\n")
	runChildGit(t, repoDir, "add", "README.md")
	runChildGit(t, repoDir, "commit", "-m", "main conflict commit")
	preConflictHead := runChildGit(t, repoDir, "rev-parse", "HEAD")

	if _, err := rig.Registry.Invoke(ctx, "children.merge", &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"id":"c-conflict","strategy":"merge"}`),
	}); !fault.HasCode(err, child.ErrorCodeHarvestConflict) {
		t.Fatalf("conflict merge err = %v, want child_harvest_conflict", err)
	}
	if postHead := runChildGit(t, repoDir, "rev-parse", "HEAD"); postHead != preConflictHead {
		t.Fatalf("HEAD changed after conflict: got %s want %s", postHead, preConflictHead)
	}

	seedChild("c-running", child.StatusRunning, false)
	if _, err := rig.Registry.Invoke(ctx, "children.discard", &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"id":"c-running","force":true}`),
	}); !fault.HasCode(err, child.ErrorCodeChildConflict) {
		t.Fatalf("discard running child err = %v, want child_conflict", err)
	}

	wtDiscard := seedChild("c-discard", child.StatusSucceeded, false)
	writeChildFile(t, filepath.Join(wtDiscard.Path, "wip.txt"), "uncommitted\n")
	if _, err := rig.Registry.Invoke(ctx, "children.discard", &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"id":"c-discard"}`),
	}); !fault.HasCode(err, child.ErrorCodeChildInvalid) {
		t.Fatalf("discard dirty without force err = %v, want child_invalid", err)
	}

	discRes, err := rig.Registry.Invoke(ctx, "children.discard", &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"id":"c-discard","force":true}`),
	})
	if err != nil {
		t.Fatalf("children.discard force: %v", err)
	}
	var discOut struct {
		RemovedWorktree bool   `json:"removed_worktree"`
		DeletedBranch   bool   `json:"deleted_branch"`
		HarvestState    string `json:"harvest_state"`
	}
	if err := json.Unmarshal(discRes.Data, &discOut); err != nil {
		t.Fatalf("decode discard: %v", err)
	}
	if !discOut.RemovedWorktree || !discOut.DeletedBranch || discOut.HarvestState != child.HarvestStateDiscarded {
		t.Fatalf("discard output = %+v", discOut)
	}
	if _, err := os.Stat(wtDiscard.Path); !os.IsNotExist(err) {
		t.Fatalf("discarded worktree directory still exists")
	}

	t.Run("agent broker requires owner approval for merge and discard under AutoSafe", func(t *testing.T) {
		subCtx := t.Context()
		wtAgentMerge := seedChild("c-agent-merge", child.StatusSucceeded, false)
		writeChildFile(t, filepath.Join(wtAgentMerge.Path, "agent_merge.txt"), "agent\n")
		runChildGit(t, wtAgentMerge.Path, "add", "agent_merge.txt")
		runChildGit(t, wtAgentMerge.Path, "commit", "-m", "agent merge commit")

		wtAgentDiscard := seedChild("c-agent-discard", child.StatusSucceeded, false)
		writeChildFile(t, filepath.Join(wtAgentDiscard.Path, "agent_wip.txt"), "wip\n")

		var approvalPrompts int
		allowApproval := false
		agentRig := operationtest.NewRig(t, &operationtest.Options{
			DB:       db,
			Catalogs: []operation.Catalog{child.Catalog()},
			Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
			AnswerCards: func(_ context.Context, _ *toolbroker.ApprovalPrompt) (bool, error) {
				approvalPrompts++
				return allowApproval, nil
			},
		})

		ungroupedReq := operationtest.RequestFor(operation.ToolName("children.merge"), json.RawMessage(`{"id":"c-agent-merge","strategy":"squash"}`), "agent-merge-ungrouped")
		ungroupedReq.PrincipalID = principal.OwnerID
		ungroupedReq.PrincipalClass = principal.ClassOwner
		ungroupedReq.Origin = turn.OriginTerminal
		ungroupedReq.SessionID = parentSess
		if out := agentRig.Execute(subCtx, ungroupedReq); out.Class == toolbroker.ResultOK || !strings.Contains(out.Err.Error(), string(child.ErrorCodeStaffCheckRequired)) {
			t.Fatalf("ungrouped agent merge = (class=%s err=%v), want %s", out.Class, out.Err, child.ErrorCodeStaffCheckRequired)
		}

		if _, err := db.ExecContext(subCtx, `UPDATE child_run SET group_bound = 1 WHERE id = 'c-agent-merge'`); err != nil {
			t.Fatalf("mark c-agent-merge group_bound: %v", err)
		}
		checkedOps, err := child.NewOperations(&child.OperationDeps{
			Store:       store,
			Harvests:    store,
			Sessions:    sessSvc,
			Checkpoints: chkMgr,
			Tracker:     tracker,
			MergeGuard:  allowAllMergeGuard{},
		})
		if err != nil {
			t.Fatalf("NewOperations checked: %v", err)
		}
		checkedRig := operationtest.NewRig(t, &operationtest.Options{
			DB:       db,
			Catalogs: []operation.Catalog{child.Catalog()},
			Bindings: func(*operationtest.Stubs) []operation.Binding { return checkedOps.Bindings() },
			AnswerCards: func(_ context.Context, _ *toolbroker.ApprovalPrompt) (bool, error) {
				approvalPrompts++
				return allowApproval, nil
			},
		})

		mergeReq := operationtest.RequestFor(operation.ToolName("children.merge"), json.RawMessage(`{"id":"c-agent-merge","strategy":"squash"}`), "agent-merge-deny")
		mergeReq.PrincipalID = principal.OwnerID
		mergeReq.PrincipalClass = principal.ClassOwner
		mergeReq.Origin = turn.OriginTerminal
		mergeReq.SessionID = parentSess
		if out := checkedRig.Execute(subCtx, mergeReq); out.Class == toolbroker.ResultOK {
			t.Fatalf("rejected agent merge unexpectedly succeeded: %s", out.Output)
		} else if approvalPrompts != 1 {
			t.Fatalf("merge approval prompts = %d, want 1 (class=%s err=%v output=%s)", approvalPrompts, out.Class, out.Err, out.Output)
		}

		allowApproval = true
		mergeReq2 := operationtest.RequestFor(operation.ToolName("children.merge"), json.RawMessage(`{"id":"c-agent-merge","strategy":"squash"}`), "agent-merge-allow")
		mergeReq2.PrincipalID = principal.OwnerID
		mergeReq2.PrincipalClass = principal.ClassOwner
		mergeReq2.Origin = turn.OriginTerminal
		mergeReq2.SessionID = parentSess
		if out := checkedRig.Execute(subCtx, mergeReq2); out.Err != nil || out.Class != toolbroker.ResultOK {
			t.Fatalf("approved agent merge failed: class=%s err=%v output=%s", out.Class, out.Err, out.Output)
		}
		if approvalPrompts != 2 {
			t.Fatalf("merge approval prompts after allow = %d, want 2", approvalPrompts)
		}

		allowApproval = false
		discReq := operationtest.RequestFor(operation.ToolName("children.discard"), json.RawMessage(`{"id":"c-agent-discard","force":true}`), "agent-discard-deny")
		discReq.PrincipalID = principal.OwnerID
		discReq.PrincipalClass = principal.ClassOwner
		discReq.Origin = turn.OriginTerminal
		discReq.SessionID = parentSess
		if out := checkedRig.Execute(subCtx, discReq); out.Class == toolbroker.ResultOK {
			t.Fatalf("rejected agent discard unexpectedly succeeded: %s", out.Output)
		}
		if approvalPrompts != 3 {
			t.Fatalf("discard approval prompts = %d, want 3", approvalPrompts)
		}

		allowApproval = true
		discUncheckedReq := operationtest.RequestFor(operation.ToolName("children.discard"), json.RawMessage(`{"id":"c-agent-discard","force":true}`), "agent-discard-allow-unchecked")
		discUncheckedReq.PrincipalID = principal.OwnerID
		discUncheckedReq.PrincipalClass = principal.ClassOwner
		discUncheckedReq.Origin = turn.OriginTerminal
		discUncheckedReq.SessionID = parentSess
		if out := agentRig.Execute(subCtx, discUncheckedReq); out.Err != nil || out.Class != toolbroker.ResultOK {
			t.Fatalf("unchecked agent discard must succeed after owner approval, got class=%s err=%v output=%s", out.Class, out.Err, out.Output)
		}
		if approvalPrompts != 4 {
			t.Fatalf("discard approval prompts after allow = %d, want 4", approvalPrompts)
		}
	})
}
