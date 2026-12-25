package child_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	aurausage "github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type countingLauncher struct {
	calls int
	keys  []string
}

func (l *countingLauncher) Start(_ context.Context, req child.StartRequest) (string, error) {
	l.calls++
	l.keys = append(l.keys, req.DurableKey)
	return req.DurableKey, nil
}

type staticPrivacyGuard struct {
	localAgents map[string]bool
}

func (g staticPrivacyGuard) IsLocalOnly(agentID string) bool {
	return g.localAgents[agentID]
}

type staticMergeGuard struct {
	allow bool
}

func (g staticMergeGuard) CheckAgentMerge(context.Context, string, int) error {
	if g.allow {
		return nil
	}
	return errors.New("not checked")
}

func TestChildDefaultsReplayQueuedStartFailureClassificationAndPrivacy(t *testing.T) {
	t.Parallel()
	cfg := child.Default()
	if cfg.MaxActivePerParent != 4 || cfg.MaxActiveGlobal != 8 {
		t.Fatalf("child defaults = (%d, %d), want (4, 8)", cfg.MaxActivePerParent, cfg.MaxActiveGlobal)
	}

	groupBudgetErr := fault.New(aurausage.ErrorCodeGroupBudgetExceeded, "group cap hit")
	code, _, _ := child.ClassifyFailure(child.StatusFailed, nil, groupBudgetErr, nil)
	if code != child.FailureCodeGroupBudgetExceeded {
		t.Fatalf("ClassifyFailure(usage_group_budget_exceeded) = %q, want %q", code, child.FailureCodeGroupBudgetExceeded)
	}

	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema(), operation.Schema(), workspace.Schema(), child.Schema())
	now := time.Now().UTC().Truncate(time.Millisecond)
	sessSvc := turnstore.NewSessionService(db)
	parentSess := "main/app/p1"
	if err := sessSvc.Create(ctx, &turn.Session{
		ID: parentSess, OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create parent session: %v", err)
	}

	store, err := child.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	reg, err := child.NewStoreRegistry(store, sessSvc, child.WithConfig(cfg))
	if err != nil {
		t.Fatalf("NewStoreRegistry: %v", err)
	}
	svc, err := child.NewService(reg)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	launcher := &countingLauncher{}
	starter, err := child.NewStarter(svc, launcher, nil)
	if err != nil {
		t.Fatalf("NewStarter: %v", err)
	}

	spec := &child.Spec{
		ID:               "ch-replay-queued",
		IdempotencyKey:   "k-replay",
		ParentSessionID:  parentSess,
		ParentTurnID:     "turn-1",
		ParentInvocation: "inv-1",
		OwnerID:          principal.OwnerID,
		ChildSessionID:   "child:ch-replay-queued",
		Task:             "private work",
		AgentID:          "local-worker",
		Budget:           child.Budget{MaxTokens: 16000, Timeout: time.Minute},
		Private:          true,
		GroupBound:       true,
	}
	spawn1, created1, err := starter.StartChild(ctx, spec, now)
	if err != nil || !created1 || launcher.calls != 1 {
		t.Fatalf("first StartChild = (%+v, %v, %v), calls=%d", spawn1, created1, err, launcher.calls)
	}
	spawn2, created2, err := starter.StartChild(ctx, spec, now.Add(time.Second))
	if err != nil || created2 || launcher.calls != 2 {
		t.Fatalf("replay queued StartChild = (%+v, %v, %v), calls=%d want 2", spawn2, created2, err, launcher.calls)
	}
	if launcher.keys[0] != launcher.keys[1] {
		t.Fatalf("replay durable keys differed: %v", launcher.keys)
	}

	childSess, err := sessSvc.Get(ctx, "child:ch-replay-queued")
	if err != nil || !strings.Contains(string(childSess.Metadata), `"private":true`) {
		t.Fatalf("private child session metadata = %q, err=%v", string(childSess.Metadata), err)
	}

	repoDir := t.TempDir()
	wtBase := t.TempDir()
	runChildGit(t, repoDir, "init", "-b", "main")
	writeChildFile(t, filepath.Join(repoDir, "README.md"), "base\n")
	runChildGit(t, repoDir, "add", ".")
	runChildGit(t, repoDir, "commit", "-m", "initial")
	wt, err := workspace.CreateWorktree(ctx, &workspace.CreateWorktreeOptions{
		RepoPath:        repoDir,
		WorktreeBaseDir: wtBase,
		ID:              "ch-priv-wt",
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	writeChildFile(t, filepath.Join(wt.Path, "secret_note.txt"), "PRIVATE_MARKER_42\n")
	runChildGit(t, wt.Path, "add", ".")
	runChildGit(t, wt.Path, "commit", "-m", "private change")

	if err := sessSvc.Create(ctx, &turn.Session{
		ID: "child:ch-priv-wt", OwnerID: principal.OwnerID, AgentID: "local-worker", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create child session: %v", err)
	}
	if err := store.InsertRun(ctx, &child.Run{
		ID:                 "ch-priv-wt",
		IdempotencyKey:     "k-priv-wt",
		ParentSessionID:    parentSess,
		ParentTurnID:       "turn-1",
		ParentInvocation:   "inv-priv",
		ChildSessionID:     "child:ch-priv-wt",
		DurableKey:         "child/ch-priv-wt/g1",
		ContextDigest:      "d-priv",
		GrantsJSON:         `[]`,
		BudgetJSON:         `{"max_tokens":16000,"timeout_ns":60000000000}`,
		State:              child.StatusFailed,
		Deadline:           now.Add(time.Minute),
		CreatedAt:          now,
		UpdatedAt:          now,
		AgentID:            "local-worker",
		TaskSummary:        "PRIVATE_SUMMARY_SECRET",
		WorkspaceRoot:      wt.Path,
		WorktreeBranch:     wt.Branch,
		WorktreeRepo:       wt.RepoRoot,
		WorktreeBaseCommit: wt.BaseCommit,
		Private:            true,
		GroupBound:         true,
	}); err != nil {
		t.Fatalf("InsertRun: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE child_run SET error_code = 'provider_error', error_message = 'PRIVATE_ERR_DETAIL' WHERE id = 'ch-priv-wt'`); err != nil {
		t.Fatalf("seed error detail: %v", err)
	}

	ops, err := child.NewOperations(&child.OperationDeps{
		Store:        store,
		Harvests:     store,
		Sessions:     sessSvc,
		MergeGuard:   staticMergeGuard{allow: false},
		PrivacyGuard: staticPrivacyGuard{localAgents: map[string]bool{"local-coord": true}},
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	handlers := make(map[string]operation.Handler)
	for _, b := range ops.Bindings() {
		handlers[b.ID] = b.Handle
	}

	cloudAgent := operation.Caller{
		Surface:     operation.SurfaceAgent,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		SessionID:   parentSess,
		AgentID:     "main",
	}
	localAgent := cloudAgent
	localAgent.AgentID = "local-coord"

	if _, err := handlers["children.show"](ctx, &operation.Call{Caller: cloudAgent, Input: json.RawMessage(`{"id":"ch-priv-wt"}`)}); err == nil || !strings.Contains(err.Error(), "staff_private_result") {
		t.Fatalf("cloud agent children.show = %v, want staff_private_result", err)
	}
	if _, err := handlers["children.diff"](ctx, &operation.Call{Caller: cloudAgent, Input: json.RawMessage(`{"id":"ch-priv-wt"}`)}); err == nil || !strings.Contains(err.Error(), "staff_private_result") {
		t.Fatalf("cloud agent children.diff = %v, want staff_private_result", err)
	}
	listRes, err := handlers["children.list"](ctx, &operation.Call{Caller: cloudAgent, Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("cloud agent children.list: %v", err)
	}
	if strings.Contains(string(listRes.Data), "PRIVATE_SUMMARY_SECRET") || strings.Contains(string(listRes.Data), "PRIVATE_ERR_DETAIL") {
		t.Fatalf("cloud agent children.list leaked private text: %s", string(listRes.Data))
	}
	if !strings.Contains(string(listRes.Data), "provider_error") {
		t.Fatalf("cloud agent children.list should retain error_code: %s", string(listRes.Data))
	}
	if _, err := handlers["children.show"](ctx, &operation.Call{Caller: localAgent, Input: json.RawMessage(`{"id":"ch-priv-wt"}`)}); err != nil {
		t.Fatalf("local_only agent children.show failed: %v", err)
	}
	if _, err := handlers["children.diff"](ctx, &operation.Call{Caller: localAgent, Input: json.RawMessage(`{"id":"ch-priv-wt"}`)}); err != nil {
		t.Fatalf("local_only agent children.diff failed: %v", err)
	}
}
