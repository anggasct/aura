package staff

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type fakeTaskSnapshotter struct {
	mu      sync.Mutex
	enabled bool
	delay   time.Duration
	err     error
	result  TaskSnapshotResult
	calls   []TaskSnapshotRequest
}

func (s *fakeTaskSnapshotter) Enabled() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled
}

func (s *fakeTaskSnapshotter) CaptureTaskSnapshot(ctx context.Context, req *TaskSnapshotRequest) (TaskSnapshotResult, error) {
	s.mu.Lock()
	delay := s.delay
	retErr := s.err
	res := s.result
	if req != nil {
		s.calls = append(s.calls, *req)
	}
	s.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return TaskSnapshotResult{}, ctx.Err()
		}
	}
	if retErr != nil {
		return TaskSnapshotResult{}, retErr
	}
	if res.CheckpointID == "" {
		res.CheckpointID = "chk-fake-1"
	}
	return res, nil
}

func TestDefaultAccessIsReadAndActingToolReturnsAccessTooLow(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)
	h.cfg.Enabled = true

	ops := NewOperations(h.svc, h.clarSvc)
	var delegateHandler operation.Handler
	for _, b := range ops.Bindings() {
		if b.ID == operationDelegate {
			delegateHandler = b.Handle
		}
	}

	res, err := delegateHandler(ctx, &operation.Call{
		Input: json.RawMessage(`{"agent_id":"coder","task":"inspect code","done_when":"report findings"}`),
		Caller: operation.Caller{
			Surface:     operation.SurfaceAgent,
			Class:       principal.ClassOwner,
			PrincipalID: principal.OwnerID,
			AgentID:     "main",
			SessionID:   "sess-1",
			TurnID:      "turn-read-default",
		},
	})
	if err != nil {
		t.Fatalf("delegate without access: %v", err)
	}
	var out DelegateResponse
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(out.Delegations) != 1 {
		t.Fatalf("delegations len = %d, want 1", len(out.Delegations))
	}
	d := out.Delegations[0]
	if d.Access != TaskAccessRead || d.ToolCount != 1 || d.DoneWhen != "report findings" {
		t.Fatalf("delegation metadata = (access=%q, tools=%d, done_when=%q), want (read, 1, report findings)", d.Access, d.ToolCount, d.DoneWhen)
	}
	if len(h.backend.spawnRequests) != 1 {
		t.Fatalf("spawnRequests len = %d, want 1", len(h.backend.spawnRequests))
	}
	spawn := h.backend.spawnRequests[0]
	if !slices.Equal(spawn.AllowedTools, []string{"read_file"}) || spawn.Access != TaskAccessRead || !spawn.ToolsResolved {
		t.Fatalf("spawned read task tools = %v access=%q resolved=%v, want [read_file] read true", spawn.AllowedTools, spawn.Access, spawn.ToolsResolved)
	}
	if !strings.Contains(spawn.Task, "Done when:\nreport findings") || !strings.Contains(spawn.Task, "Access: read") {
		t.Fatalf("worker prompt missing structured order sections:\n%s", spawn.Task)
	}

	groupsBefore, _ := h.store.ListGroups(ctx, "sess-1", "", 100)
	spawnsBefore := len(h.backend.spawnRequests)
	_, err = h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-1",
		ParentTurnID:       "turn-low",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{{
			AgentID: "coder",
			Task:    "modify a file without write access",
			Tools:   []string{"write_file"},
		}},
	})
	if !fault.HasCode(err, ErrorCodeAccessTooLow) {
		t.Fatalf("read + write_file err = %v, want %s", err, ErrorCodeAccessTooLow)
	}
	_, err = h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-1",
		ParentTurnID:       "turn-low-codeexec",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{{
			AgentID: "coder",
			Task:    "run code_execute in read mode",
			Access:  TaskAccessRead,
			Tools:   []string{"code_execute"},
		}},
	})
	if !fault.HasCode(err, ErrorCodeAccessTooLow) {
		t.Fatalf("read + code_execute err = %v, want %s", err, ErrorCodeAccessTooLow)
	}
	groupsAfter, _ := h.store.ListGroups(ctx, "sess-1", "", 100)
	if len(groupsAfter) != len(groupsBefore) || len(h.backend.spawnRequests) != spawnsBefore {
		t.Fatalf("pre-flight staff_access_too_low must leave zero groups or spawns")
	}

	legacyGroupID := "sg_legacy_row"
	legacyReqJSON, marshalErr := json.Marshal(StoredTaskRequest{
		Prompt:         "legacy stored task without access or ToolsResolved",
		AllowedTools:   []string{"read_file", "write_file", "code_execute", "plan_submit", "aura_staff_delegate"},
		RequestedTools: []string{"read_file", "write_file", "code_execute", "plan_submit"},
		BudgetTokens:   64000,
		OwnerID:        principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
	})
	if marshalErr != nil {
		t.Fatalf("marshal legacy request: %v", marshalErr)
	}
	now := h.clock.Now()
	if err := h.store.CreateGroup(ctx, &GroupRecord{
		ID:             legacyGroupID,
		SessionID:      "sess-1",
		ParentAgentID:  "main",
		ParentOrigin:   string(turn.OriginApp),
		IdempotencyKey: "legacy-idem",
		RequestDigest:  "legacy-digest",
		Title:          "Legacy",
		State:          GroupStateWorking,
		Round:          1,
		MaxCostMicros:  defaultGroupMaxCostMicros,
		DeadlineAt:     now.Add(time.Hour),
		CheckState:     CheckStateNone,
		CreatedAt:      now,
		UpdatedAt:      now,
	}, []GroupTaskRecord{{
		GroupID:     legacyGroupID,
		Position:    1,
		Title:       "Legacy task",
		AgentID:     "coder",
		RequestJSON: string(legacyReqJSON),
		AfterJSON:   "[]",
		State:       TaskStateWaiting,
		Attempt:     1,
		CreatedAt:   now,
		UpdatedAt:   now,
	}}); err != nil {
		t.Fatalf("CreateGroup legacy: %v", err)
	}
	if err := h.dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce legacy: %v", err)
	}
	legacySpawn := h.backend.spawnRequests[len(h.backend.spawnRequests)-1]
	if legacySpawn.Access != TaskAccessRead || !slices.Equal(legacySpawn.AllowedTools, []string{"read_file"}) {
		t.Fatalf("legacy stored row must default to read and strip acting/forbidden tools, got access=%q tools=%v", legacySpawn.Access, legacySpawn.AllowedTools)
	}
}

func TestOneWriterPerFolderNestedSymlinkCrossGroupRestartAndConfinement(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)
	snap := &fakeTaskSnapshotter{enabled: true}
	h.dispatcher.snapshotter = snap
	h.svc.snapshotter = snap

	base := t.TempDir()
	projRoot := filepath.Join(base, "proj")
	subDir := filepath.Join(projRoot, "nested")
	siblingPrefix := filepath.Join(base, "proj2")
	outsideDir := filepath.Join(base, "outside")
	for _, dir := range []string{subDir, siblingPrefix, outsideDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	linkDir := filepath.Join(base, "proj-link")
	if err := os.Symlink(projRoot, linkDir); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	escapeLink := filepath.Join(projRoot, "escape")
	if err := os.Symlink(outsideDir, escapeLink); err != nil {
		t.Fatalf("symlink escape: %v", err)
	}

	targetProj := &turn.ExecutionTarget{
		Mode:      turn.ExecutionTargetModeStation,
		ProjectID: "proj_1",
		Folders: []turn.ResolvedProjectFolder{
			{ID: "f_proj", Alias: "proj", Location: turn.ExecutionTargetModeStation, RootPath: projRoot, IsPrimary: true},
			{ID: "f_sib", Alias: "proj2", Location: turn.ExecutionTargetModeStation, RootPath: siblingPrefix},
			{ID: "f_link", Alias: "link", Location: turn.ExecutionTargetModeStation, RootPath: linkDir},
		},
	}

	if _, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-1",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		ExecutionTarget:    targetProj,
		Background:         true,
		Tasks: []DelegationTaskSpec{{
			AgentID:  "coder",
			Task:     "try traversal",
			Access:   TaskAccessWrite,
			RepoPath: "../outside",
		}},
	}); !fault.HasCode(err, ErrorCodePermissionDenied) {
		t.Fatalf("traversal repo_path err = %v, want %s", err, ErrorCodePermissionDenied)
	}
	if _, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-1",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		ExecutionTarget:    targetProj,
		Background:         true,
		Tasks: []DelegationTaskSpec{{
			AgentID:  "coder",
			Task:     "try symlink escape",
			Access:   TaskAccessWrite,
			RepoPath: "escape",
		}},
	}); !fault.HasCode(err, ErrorCodePermissionDenied) {
		t.Fatalf("symlink escape repo_path err = %v, want %s", err, ErrorCodePermissionDenied)
	}

	g1, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-1",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		ExecutionTarget:    targetProj,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "WriteRoot", AgentID: "coder", Task: "write root", Access: TaskAccessWrite},
			{Title: "WriteSub", AgentID: "coder", Task: "write nested", Access: TaskAccessWrite, RepoPath: "nested"},
			{Title: "WriteSibling", AgentID: "coder", Task: "write sibling", Access: TaskAccessWrite, RepoPath: siblingPrefix},
		},
	})
	if err != nil {
		t.Fatalf("Delegate g1: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	t1, _ := h.store.ListGroupTasks(ctx, g1.GroupID)
	if t1[0].State != TaskStateRunning {
		t.Fatalf("task 1 root writer state = %q, want running", t1[0].State)
	}
	if t1[1].State != TaskStateWaiting {
		t.Fatalf("task 2 nested subdir writer state = %q, want waiting behind root", t1[1].State)
	}
	if t1[2].State != TaskStateRunning {
		t.Fatalf("task 3 sibling prefix writer state = %q, want running in parallel", t1[2].State)
	}

	restartedDispatcher, err := NewDispatcher(&DispatcherDeps{
		Config:        h.cfg,
		Store:         h.store,
		Catalog:       h.catalog,
		Backend:       h.backend,
		GroupAdmitter: h.admitter,
		Privacy:       h.privacy,
		UsageCaps:     h.caps,
		ToolInspector: h.inspector,
		Snapshotter:   snap,
		Approvals:     h.approvals,
		GroupBus:      NewGroupBus(),
		Now:           h.clock.Now,
	})
	if err != nil {
		t.Fatalf("NewDispatcher restarted: %v", err)
	}
	restartedSvc, err := NewService(&ServiceDeps{
		Config:        h.cfg,
		Catalog:       h.catalog,
		Backend:       h.backend,
		Store:         h.store,
		Dispatcher:    restartedDispatcher,
		Privacy:       h.privacy,
		UsageCaps:     h.caps,
		ToolInspector: h.inspector,
		Snapshotter:   snap,
		Approvals:     h.approvals,
		Now:           h.clock.Now,
	})
	if err != nil {
		t.Fatalf("NewService restarted: %v", err)
	}

	g2, err := restartedSvc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-1",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		ExecutionTarget:    targetProj,
		Background:         true,
		Tasks: []DelegationTaskSpec{{
			Title:    "WriteViaSymlink",
			AgentID:  "coder",
			Task:     "write through symlink in second group",
			Access:   TaskAccessWrite,
			RepoPath: linkDir,
		}},
	})
	if err != nil {
		t.Fatalf("Delegate g2: %v", err)
	}
	_ = restartedDispatcher.DispatchOnce(ctx)
	t2, _ := h.store.ListGroupTasks(ctx, g2.GroupID)
	if t2[0].State != TaskStateWaiting {
		t.Fatalf("cross-group symlink writer after restart state = %q, want waiting", t2[0].State)
	}

	h.backend.settle(t1[0].ChildID, "succeeded", "root done", 10, 10, false)
	_ = restartedDispatcher.DispatchOnce(ctx)
	t1, _ = h.store.ListGroupTasks(ctx, g1.GroupID)
	t2, _ = h.store.ListGroupTasks(ctx, g2.GroupID)
	switch {
	case t1[1].State == TaskStateRunning && t2[0].State == TaskStateWaiting:
		h.backend.settle(t1[1].ChildID, "succeeded", "nested done", 10, 10, false)
		_ = restartedDispatcher.DispatchOnce(ctx)
		t2, _ = h.store.ListGroupTasks(ctx, g2.GroupID)
		if t2[0].State != TaskStateRunning {
			t.Fatalf("after nested settled: symlink writer state = %q, want running", t2[0].State)
		}
	case t1[1].State == TaskStateWaiting && t2[0].State == TaskStateRunning:
		h.backend.settle(t2[0].ChildID, "succeeded", "symlink done", 10, 10, false)
		_ = restartedDispatcher.DispatchOnce(ctx)
		t1, _ = h.store.ListGroupTasks(ctx, g1.GroupID)
		if t1[1].State != TaskStateRunning {
			t.Fatalf("after symlink settled: nested writer state = %q, want running", t1[1].State)
		}
	default:
		t.Fatalf("after root settled: expected exactly one overlapping writer running and one waiting, got nested=%q symlink=%q", t1[1].State, t2[0].State)
	}

	repo := initStaffTestGitRepo(t)
	gitTarget := &turn.ExecutionTarget{
		Mode:      turn.ExecutionTargetModeStation,
		ProjectID: "proj_git",
		Folders: []turn.ResolvedProjectFolder{{
			ID:        "f_git",
			Alias:     "repo",
			Location:  turn.ExecutionTargetModeStation,
			RootPath:  repo,
			IsPrimary: true,
		}},
	}
	gWT, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-1",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		ExecutionTarget:    gitTarget,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "WT1", AgentID: "coder", Task: "edit in copy 1", Access: TaskAccessWrite},
			{Title: "WT2", AgentID: "coder", Task: "edit in copy 2", Access: TaskAccessWrite},
		},
	})
	if err != nil {
		t.Fatalf("Delegate parallel worktrees: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	tWT, _ := h.store.ListGroupTasks(ctx, gWT.GroupID)
	if tWT[0].State != TaskStateRunning || tWT[1].State != TaskStateRunning {
		t.Fatalf("worktree tasks must run in parallel, got states (%s, %s)", tWT[0].State, tWT[1].State)
	}
	if tWT[0].WorkspaceMode != WorkspaceModeWorktree || tWT[1].WorkspaceMode != WorkspaceModeWorktree {
		t.Fatalf("expected server to select worktree mode for git repo write tasks, got (%q, %q)", tWT[0].WorkspaceMode, tWT[1].WorkspaceMode)
	}
}

func TestSnapshotFailureBlocksSharedWriteAndTimeoutUnclampingAndLimits(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)

	nonGitDir := t.TempDir()
	target := &turn.ExecutionTarget{
		Mode:      turn.ExecutionTargetModeStation,
		ProjectID: "proj_nongit",
		Folders: []turn.ResolvedProjectFolder{{
			ID:        "f_ng",
			Alias:     "docs",
			Location:  turn.ExecutionTargetModeStation,
			RootPath:  nonGitDir,
			IsPrimary: true,
		}},
	}

	h.dispatcher.snapshotter = &fakeTaskSnapshotter{enabled: false}
	respDisabled, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-1",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		ExecutionTarget:    target,
		Background:         true,
		Tasks:              []DelegationTaskSpec{{AgentID: "coder", Task: "edit doc", Access: TaskAccessWrite}},
	})
	if err != nil {
		t.Fatalf("Delegate with disabled snapshotter: %v", err)
	}
	if len(respDisabled.Delegations) != 1 || respDisabled.Delegations[0].State != TaskStateFailed || respDisabled.Delegations[0].ErrorCode != string(ErrorCodeSnapshotFailed) {
		t.Fatalf("disabled snapshotter outcome = %+v, want failed with %s", respDisabled.Delegations, ErrorCodeSnapshotFailed)
	}
	if len(h.backend.spawnRequests) != 0 {
		t.Fatalf("disabled snapshotter must not spawn worker, got %d spawns", len(h.backend.spawnRequests))
	}

	h.dispatcher.snapshotter = &fakeTaskSnapshotter{enabled: true, delay: 200 * time.Millisecond}
	h.dispatcher.snapshotTimeoutDur = 20 * time.Millisecond
	respTimedOut, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-1",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		ExecutionTarget:    target,
		Background:         true,
		Tasks:              []DelegationTaskSpec{{AgentID: "coder", Task: "edit doc timeout", Access: TaskAccessWrite}},
	})
	if err != nil {
		t.Fatalf("Delegate with timed out snapshotter: %v", err)
	}
	if len(respTimedOut.Delegations) != 1 || respTimedOut.Delegations[0].ErrorCode != string(ErrorCodeSnapshotFailed) {
		t.Fatalf("timed out snapshotter outcome = %+v, want %s", respTimedOut.Delegations, ErrorCodeSnapshotFailed)
	}

	h.dispatcher.snapshotter = &fakeTaskSnapshotter{
		enabled: true,
		result:  TaskSnapshotResult{CheckpointID: "chk-ok-1", SkippedLargeFiles: 2, SkippedSymlinks: 1},
	}
	h.dispatcher.snapshotTimeoutDur = 5 * time.Second
	respSnapOK, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-1",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		ExecutionTarget:    target,
		Background:         true,
		ParentDeadline:     h.clock.Now().Add(1 * time.Minute),
		ParentBudgetTokens: 10000,
		ParentBudgetTools:  5,
		Tasks:              []DelegationTaskSpec{{AgentID: "coder", Task: "long background task", Access: TaskAccessWrite}},
	})
	if err != nil {
		t.Fatalf("Delegate background unclamped: %v", err)
	}
	if len(respSnapOK.Delegations) != 1 {
		t.Fatalf("expected 1 delegation, got %d", len(respSnapOK.Delegations))
	}
	dOK := respSnapOK.Delegations[0]
	if dOK.CheckpointID != "chk-ok-1" || dOK.SkippedLargeFiles != 2 || dOK.SkippedSymlinks != 1 {
		t.Fatalf("snapshot metadata = (chk=%q, large=%d, sym=%d), want (chk-ok-1, 2, 1)", dOK.CheckpointID, dOK.SkippedLargeFiles, dOK.SkippedSymlinks)
	}
	bgSpawn := h.backend.spawnRequests[len(h.backend.spawnRequests)-1]
	if bgSpawn.Timeout != 30*time.Minute || bgSpawn.BudgetTokens != 400000 || bgSpawn.BudgetTools != 200 {
		t.Fatalf("background spawn must not clamp to parent: timeout=%s tokens=%d tools=%d", bgSpawn.Timeout, bgSpawn.BudgetTokens, bgSpawn.BudgetTools)
	}

	if _, err := h.svc.Message(ctx, &MessageRequest{
		PrincipalClass:  principal.ClassOwner,
		OwnerID:         principal.OwnerID,
		ParentSessionID: "sess-1",
		ParentDeadline:  h.clock.Now().Add(-time.Minute),
		ChildID:         dOK.ChildID,
		Message:         "background follow-up must ignore expired parent deadline",
		Background:      true,
	}); err != nil {
		t.Fatalf("background Message must not clamp to ParentDeadline: %v", err)
	}

	h.backend.settleWithError(dOK.ChildID, "deadline_exceeded", "partial findings ready", "deadline_exceeded", "timed out", 500, 1000, false)
	_ = h.dispatcher.DispatchOnce(ctx)
	shown, err := h.svc.ShowGroup(ctx, &ShowGroupRequest{GroupID: respSnapOK.GroupID, IsOwnerSurface: true})
	if err != nil {
		t.Fatalf("ShowGroup: %v", err)
	}
	if shown.Tasks[0].LimitReached != "time" || shown.Tasks[0].Output != "partial findings ready" {
		t.Fatalf("limit reached task view = (limit=%q, output=%q), want (time, partial findings ready)", shown.Tasks[0].LimitReached, shown.Tasks[0].Output)
	}

	seqResp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-1",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "Step 1", AgentID: "researcher", Task: "first 35m step"},
			{Title: "Step 2", AgentID: "researcher", Task: "second 25m step", After: []int{1}},
		},
	})
	if err != nil {
		t.Fatalf("Delegate sequential 2-task group: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	seqTasks, _ := h.store.ListGroupTasks(ctx, seqResp.GroupID)
	h.clock.Advance(35 * time.Minute)
	_ = h.dispatcher.DispatchOnce(ctx)
	grpMid, _, _ := h.store.GetGroup(ctx, seqResp.GroupID)
	if grpMid.State != GroupStateWorking {
		t.Fatalf("sequential 2-task group must not expire at 35m, got state %s", grpMid.State)
	}
	h.backend.settle(seqTasks[0].ChildID, "succeeded", "step 1 done", 100, 100, false)
	_ = h.dispatcher.DispatchOnce(ctx)
	seqTasks, _ = h.store.ListGroupTasks(ctx, seqResp.GroupID)
	if seqTasks[1].State != TaskStateRunning {
		t.Fatalf("step 2 state = %s, want running", seqTasks[1].State)
	}
	h.clock.Advance(25 * time.Minute)
	h.backend.settle(seqTasks[1].ChildID, "succeeded", "step 2 done", 100, 100, false)
	_ = h.dispatcher.DispatchOnce(ctx)
	grpEnd, _, _ := h.store.GetGroup(ctx, seqResp.GroupID)
	if grpEnd.State != GroupStateDone {
		t.Fatalf("sequential 2-task group final state = %s, want done", grpEnd.State)
	}

	if err := h.svc.DelegateSyncClampCheck(ctx, h.clock.Now()); err != nil {
		t.Fatalf("sync clamp check: %v", err)
	}
}

func (s *Service) DelegateSyncClampCheck(ctx context.Context, now time.Time) error {
	_, err := s.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-1",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		Background:         false,
		ParentDeadline:     now.Add(-time.Second),
		Tasks:              []DelegationTaskSpec{{AgentID: "researcher", Task: "sync expired"}},
	})
	if !fault.HasCode(err, ErrorCodeBudgetExceeded) {
		return errors.New("sync delegation must still fail on expired ParentDeadline")
	}
	return nil
}

func TestWorktreeCopyUnavailableEndsTaskFailedWithReason(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)
	h.backend.spawnErrFn = func(*SpawnDelegationRequest) error {
		return CopyUnavailableError(CopyUnavailableNoCommit, "repository has no commits yet", nil)
	}
	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-1",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		Background:         true,
		Tasks: []DelegationTaskSpec{{
			AgentID:       "coder",
			Task:          "change files",
			Access:        TaskAccessWrite,
			WorkspaceMode: WorkspaceModeWorktree,
		}},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	if len(resp.Delegations) != 1 {
		t.Fatalf("delegations = %d, want 1", len(resp.Delegations))
	}
	d := resp.Delegations[0]
	if d.State != TaskStateFailed || d.ErrorCode != string(ErrorCodeCopyUnavailable) || d.CopyUnavailableReason != string(CopyUnavailableNoCommit) {
		t.Fatalf("copy unavailable delegation = %+v, want failed/%s/%s", d, ErrorCodeCopyUnavailable, CopyUnavailableNoCommit)
	}
}

func TestDispatcherBackfillsCanonicalWorkDirAndRejectsLegacyActingOnlyTools(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)
	h.dispatcher.snapshotter = &fakeTaskSnapshotter{
		enabled: true,
		result:  TaskSnapshotResult{CheckpointID: "chk-backfill-1"},
	}
	now := h.clock.Now()
	rawWorkDir := t.TempDir()
	canonWorkDir, err := workspace.CanonicalizePath(rawWorkDir)
	if err != nil {
		t.Fatalf("CanonicalizePath: %v", err)
	}

	reqBackfill, err := json.Marshal(StoredTaskRequest{
		Prompt:          "edit files",
		Access:          TaskAccessWrite,
		WorkspaceMode:   WorkspaceModeShared,
		ResolvedWorkDir: canonWorkDir,
		AllowedTools:    []string{"read_file", "write_file"},
		RequestedTools:  []string{"read_file", "write_file"},
		ToolsResolved:   true,
		OwnerID:         principal.OwnerID,
		PrincipalClass:  principal.ClassOwner,
	})
	if err != nil {
		t.Fatalf("marshal reqBackfill: %v", err)
	}
	reqSecondWriter, err := json.Marshal(StoredTaskRequest{
		Prompt:          "second writer same folder",
		Access:          TaskAccessWrite,
		WorkspaceMode:   WorkspaceModeShared,
		ResolvedWorkDir: canonWorkDir,
		AllowedTools:    []string{"read_file", "write_file"},
		RequestedTools:  []string{"read_file", "write_file"},
		ToolsResolved:   true,
		OwnerID:         principal.OwnerID,
		PrincipalClass:  principal.ClassOwner,
	})
	if err != nil {
		t.Fatalf("marshal reqSecondWriter: %v", err)
	}
	if err := h.store.CreateGroup(ctx, &GroupRecord{
		ID:             "grp-backfill",
		SessionID:      "sess-1",
		ParentAgentID:  "main",
		IdempotencyKey: "idem-backfill",
		RequestDigest:  "dig-backfill",
		Title:          "Backfill",
		State:          GroupStateWorking,
		CheckState:     CheckStateNone,
		Round:          1,
		MaxCostMicros:  1_000_000,
		ParentOrigin:   string(turn.OriginApp),
		DeadlineAt:     now.Add(time.Hour),
		CreatedAt:      now,
		UpdatedAt:      now,
	}, []GroupTaskRecord{
		{
			GroupID:         "grp-backfill",
			Position:        1,
			Title:           "CanonicalBackfill",
			AgentID:         "coder",
			State:           TaskStateWaiting,
			Access:          TaskAccessWrite,
			WorkspaceMode:   WorkspaceModeShared,
			ResolvedWorkDir: "",
			RequestJSON:     string(reqBackfill),
			CreatedAt:       now,
			UpdatedAt:       now,
		},
		{
			GroupID:         "grp-backfill",
			Position:        2,
			Title:           "ConcurrentWriter",
			AgentID:         "coder",
			State:           TaskStateWaiting,
			Access:          TaskAccessWrite,
			WorkspaceMode:   WorkspaceModeShared,
			ResolvedWorkDir: canonWorkDir,
			RequestJSON:     string(reqSecondWriter),
			CreatedAt:       now,
			UpdatedAt:       now,
		},
	}); err != nil {
		t.Fatalf("CreateGroup backfill: %v", err)
	}
	if err := h.dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce backfill: %v", err)
	}
	backfillTasks, err := h.store.ListGroupTasks(ctx, "grp-backfill")
	if err != nil {
		t.Fatalf("ListGroupTasks backfill: %v", err)
	}
	if backfillTasks[0].State != TaskStateRunning || backfillTasks[0].ResolvedWorkDir != canonWorkDir {
		t.Fatalf("backfilled task = (state=%q, resolved_work_dir=%q), want (running, %q)", backfillTasks[0].State, backfillTasks[0].ResolvedWorkDir, canonWorkDir)
	}
	if backfillTasks[1].State != TaskStateWaiting {
		t.Fatalf("second concurrent writer state = %q, want waiting (blocked by persisted resolved_work_dir)", backfillTasks[1].State)
	}

	reqLegacy, err := json.Marshal(StoredTaskRequest{
		Prompt:         "legacy acting only",
		Access:         TaskAccessRead,
		AllowedTools:   []string{"read_file", "write_file"},
		RequestedTools: []string{"write_file"},
		ToolsResolved:  false,
		OwnerID:        principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
	})
	if err != nil {
		t.Fatalf("marshal reqLegacy: %v", err)
	}
	if err := h.store.CreateGroup(ctx, &GroupRecord{
		ID:             "grp-legacy-empty-req",
		SessionID:      "sess-1",
		ParentAgentID:  "main",
		IdempotencyKey: "idem-legacy-empty-req",
		RequestDigest:  "dig-legacy-empty-req",
		Title:          "Legacy",
		State:          GroupStateWorking,
		CheckState:     CheckStateNone,
		Round:          1,
		MaxCostMicros:  1_000_000,
		ParentOrigin:   string(turn.OriginApp),
		DeadlineAt:     now.Add(time.Hour),
		CreatedAt:      now,
		UpdatedAt:      now,
	}, []GroupTaskRecord{{
		GroupID:     "grp-legacy-empty-req",
		Position:    1,
		Title:       "LegacyActingOnly",
		AgentID:     "coder",
		State:       TaskStateWaiting,
		Access:      TaskAccessRead,
		RequestJSON: string(reqLegacy),
		CreatedAt:   now,
		UpdatedAt:   now,
	}}); err != nil {
		t.Fatalf("CreateGroup legacy: %v", err)
	}
	if err := h.dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce legacy: %v", err)
	}
	legacyTasks, err := h.store.ListGroupTasks(ctx, "grp-legacy-empty-req")
	if err != nil {
		t.Fatalf("ListGroupTasks legacy: %v", err)
	}
	if legacyTasks[0].State != TaskStateFailed || legacyTasks[0].ErrorCode != string(ErrorCodeNoTools) {
		t.Fatalf("legacy acting-only task = (state=%q, err=%q), want (failed, %s)", legacyTasks[0].State, legacyTasks[0].ErrorCode, ErrorCodeNoTools)
	}

	if got := LimitReachedKind("cost_budget_exceeded"); got != "cost" {
		t.Fatalf("LimitReachedKind(cost_budget_exceeded) = %q, want cost", got)
	}
}

func TestPrivateTaskRedactsSnapshotAndCopyMetadataForCloudCaller(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)
	h.privacy.modes["coder"] = privacy.ModeLocalOnly
	h.dispatcher.snapshotter = &fakeTaskSnapshotter{
		enabled: true,
		result:  TaskSnapshotResult{CheckpointID: "chk-secret-1", SkippedLargeFiles: 3, SkippedSymlinks: 2},
	}
	workDir := t.TempDir()
	target := &turn.ExecutionTarget{
		Mode:      turn.ExecutionTargetModeStation,
		ProjectID: "proj_priv",
		Folders: []turn.ResolvedProjectFolder{{
			ID:        "f_priv",
			Alias:     "priv",
			Location:  turn.ExecutionTargetModeStation,
			RootPath:  workDir,
			IsPrimary: true,
		}},
	}
	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-1",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		ExecutionTarget:    target,
		Background:         true,
		Tasks: []DelegationTaskSpec{{
			Title:   "PrivateWrite",
			AgentID: "coder",
			Task:    "edit private notes",
			Access:  TaskAccessWrite,
		}},
	})
	if err != nil {
		t.Fatalf("Delegate private: %v", err)
	}
	if len(resp.Delegations) != 1 {
		t.Fatalf("delegations = %d, want 1", len(resp.Delegations))
	}
	cloudOut := resp.Delegations[0]
	if cloudOut.CheckpointID != "" || cloudOut.SkippedLargeFiles != 0 || cloudOut.SkippedSymlinks != 0 || cloudOut.UncommittedLeftOut || cloudOut.CopyUnavailableReason != "" {
		t.Fatalf("cloud Delegate leaked private copy/snapshot metadata: %+v", cloudOut)
	}

	cloudView, err := h.svc.ShowGroup(ctx, &ShowGroupRequest{
		GroupID:        resp.GroupID,
		CallerAgentID:  "main",
		IsOwnerSurface: false,
	})
	if err != nil {
		t.Fatalf("ShowGroup cloud: %v", err)
	}
	ct := cloudView.Tasks[0]
	if ct.CheckpointID != "" || ct.SkippedLargeFiles != 0 || ct.SkippedSymlinks != 0 || ct.UncommittedLeftOut || ct.CopyUnavailableReason != "" {
		t.Fatalf("cloud ShowGroup leaked private copy/snapshot metadata: %+v", ct)
	}

	ownerView, err := h.svc.ShowGroup(ctx, &ShowGroupRequest{
		GroupID:        resp.GroupID,
		IsOwnerSurface: true,
	})
	if err != nil {
		t.Fatalf("ShowGroup owner: %v", err)
	}
	ot := ownerView.Tasks[0]
	if ot.CheckpointID != "chk-secret-1" || ot.SkippedLargeFiles != 3 || ot.SkippedSymlinks != 2 {
		t.Fatalf("owner ShowGroup missing snapshot metadata: %+v", ot)
	}
}
