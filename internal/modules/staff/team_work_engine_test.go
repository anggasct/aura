package staff

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type manualClock struct {
	mu  sync.Mutex
	now time.Time
}

func newManualClock(start time.Time) *manualClock {
	return &manualClock{now: start.UTC()}
}

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type fakeGroupAdmitter struct {
	mu      sync.Mutex
	wakeups []GroupWakeup
	errFn   func(req *GroupWakeup) error
}

func (a *fakeGroupAdmitter) AdmitGroupWakeup(_ context.Context, req *GroupWakeup) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.errFn != nil {
		if err := a.errFn(req); err != nil {
			return err
		}
	}
	cp := *req
	cp.Personas = append([]string(nil), req.Personas...)
	a.wakeups = append(a.wakeups, cp)
	return nil
}

func (a *fakeGroupAdmitter) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.wakeups)
}

func (a *fakeGroupAdmitter) list() []GroupWakeup {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]GroupWakeup, len(a.wakeups))
	copy(out, a.wakeups)
	return out
}

type fakeUsageCapStore struct {
	mu   sync.Mutex
	caps map[string]int64
	used map[string]int64
}

func newFakeUsageCapStore() *fakeUsageCapStore {
	return &fakeUsageCapStore{
		caps: make(map[string]int64),
		used: make(map[string]int64),
	}
}

func (s *fakeUsageCapStore) SetGroupCap(_ context.Context, groupKey string, capMicros int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.caps[groupKey] = capMicros
	return nil
}

func (s *fakeUsageCapStore) GroupUsedMicros(_ context.Context, groupKey string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.used[groupKey], nil
}

func (s *fakeUsageCapStore) ListGroupCapKeys(_ context.Context, prefix string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keys []string
	for k := range s.caps {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys, nil
}

func (s *fakeUsageCapStore) DeleteGroupCaps(_ context.Context, groupKeys []string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for _, k := range groupKeys {
		if _, ok := s.caps[k]; ok {
			delete(s.caps, k)
			n++
		}
	}
	return n, nil
}

type fakePrivacyResolver struct {
	modes      map[string]privacy.Mode
	localRoute map[string]bool
}

func (r *fakePrivacyResolver) EffectiveMode(agentID string) privacy.Mode {
	if r == nil {
		return privacy.ModeHybrid
	}
	if m, ok := r.modes[agentID]; ok {
		return m
	}
	return privacy.ModeHybrid
}

func (r *fakePrivacyResolver) HasLocalModelRoute(agentID string) bool {
	if r == nil {
		return false
	}
	return r.localRoute[agentID]
}

type fakeToolInspector struct {
	mu     sync.Mutex
	calls  map[string][]ChildToolCall
	acting map[string]bool
	defs   []tools.Definition
}

func newFakeToolInspector() *fakeToolInspector {
	return &fakeToolInspector{
		calls:  make(map[string][]ChildToolCall),
		acting: make(map[string]bool),
		defs: []tools.Definition{
			{Name: "read_file"},
			{Name: "grep_search"},
			{Name: "web_search", ReachesNetwork: true},
			{Name: "write_file", Effectful: true, StateChanging: true},
			{Name: "exec", Effectful: true, StateChanging: true},
			{Name: "code_execute", Effectful: true},
		},
	}
}

func (i *fakeToolInspector) ListChildToolCalls(_ context.Context, childSessionID string) ([]ChildToolCall, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]ChildToolCall(nil), i.calls[childSessionID]...), nil
}

func (i *fakeToolInspector) IsActingTool(name string) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	if v, ok := i.acting[name]; ok {
		return v
	}
	for idx := range i.defs {
		if i.defs[idx].Name == name {
			return IsActingToolDefinition(&i.defs[idx])
		}
	}
	return true
}

func (i *fakeToolInspector) ReadOnlyTools(allowedNames, activeCapabilities []string) []string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return FilterReadOnlyDefinitions(i.defs, allowedNames, activeCapabilities)
}

type fakeApprovalInspector struct {
	mu      sync.Mutex
	pending map[string]bool
}

func (a *fakeApprovalInspector) HasPendingApprovalForChildren(_ context.Context, childIDs []string) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, id := range childIDs {
		if a.pending[id] || a.pending["child:"+id] {
			return true, nil
		}
	}
	return false, nil
}

func (a *fakeApprovalInspector) CancelApprovalsForChildren(_ context.Context, childIDs []string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, id := range childIDs {
		delete(a.pending, id)
		delete(a.pending, "child:"+id)
	}
	return nil
}

type fakeCheckObserver struct {
	mu     sync.Mutex
	events []CheckFailureEvent
}

func (o *fakeCheckObserver) ObserveCheckFailure(_ context.Context, ev *CheckFailureEvent) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.events = append(o.events, *ev)
}

type richBackend struct {
	*fakeBackend
	maxPerParent int
	maxGlobal    int
	spawnErrFn   func(req *SpawnDelegationRequest) error
	msgErrFn     func(req *MessageDelegationRequest) error
	wtBaseDir    string
	wtCreated    map[string]int
}

func newRichBackend(t *testing.T, store *SQLiteStore) *richBackend {
	t.Helper()
	return &richBackend{
		fakeBackend:  newFakeBackend(store.db, t),
		maxPerParent: 4,
		maxGlobal:    8,
		wtBaseDir:    t.TempDir(),
		wtCreated:    make(map[string]int),
	}
}

func (b *richBackend) SlotLimits() (maxPerParent, maxGlobal int) {
	return b.maxPerParent, b.maxGlobal
}

func (b *richBackend) ActiveCounts(_ context.Context, parentSessionID string) (parentActive, globalActive int, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id := range b.records {
		rec := b.records[id]
		if isTerminalChildState(rec.State) {
			continue
		}
		globalActive++
		if rec.ParentSessionID == parentSessionID {
			parentActive++
		}
	}
	return parentActive, globalActive, nil
}

func (b *richBackend) Spawn(ctx context.Context, req *SpawnDelegationRequest) (SpawnedDelegation, error) {
	b.mu.Lock()
	errFn := b.spawnErrFn
	b.mu.Unlock()
	if errFn != nil {
		if err := errFn(req); err != nil {
			return SpawnedDelegation{}, err
		}
	}
	var wt workspace.WorktreeInfo
	if req.WorkspaceMode == "worktree" && req.RepoPath != "" {
		info, created, err := workspace.EnsureWorktree(ctx, &workspace.CreateWorktreeOptions{
			RepoPath:        req.RepoPath,
			WorktreeBaseDir: b.wtBaseDir,
			ID:              req.ChildID,
			BaseRef:         req.BaseCommit,
		})
		if err != nil {
			return SpawnedDelegation{}, err
		}
		wt = info
		if created {
			b.mu.Lock()
			b.wtCreated[req.ChildID]++
			b.mu.Unlock()
		}
	}
	res, err := b.fakeBackend.Spawn(ctx, req)
	if err != nil {
		return SpawnedDelegation{}, err
	}
	if wt.Path != "" {
		res.WorkspaceRoot = wt.Path
		res.WorktreeBranch = wt.Branch
		res.WorktreeRepo = wt.RepoRoot
		res.BaseCommit = wt.BaseCommit
		b.mu.Lock()
		rec := b.records[res.ChildID]
		rec.WorkspaceRoot = wt.Path
		rec.WorktreeBranch = wt.Branch
		rec.WorktreeRepo = wt.RepoRoot
		rec.WorktreeBaseCommit = wt.BaseCommit
		b.records[res.ChildID] = rec
		b.mu.Unlock()
	}
	return res, nil
}

func (b *richBackend) Message(ctx context.Context, req *MessageDelegationRequest) (MessageDelegationOutcome, error) {
	b.mu.Lock()
	errFn := b.msgErrFn
	b.mu.Unlock()
	if errFn != nil {
		if err := errFn(req); err != nil {
			return MessageDelegationOutcome{}, err
		}
	}
	return b.fakeBackend.Message(ctx, req)
}

func (b *richBackend) settleWithError(childID, state, output, errCode, errMsg string, tokens, cost int64, tainted bool) {
	b.mu.Lock()
	rec := b.records[childID]
	rec.State = state
	rec.Status = state
	rec.Output = output
	rec.ErrorCode = errCode
	rec.ErrorMessage = errMsg
	rec.TokensUsed = tokens
	rec.CostMicros = cost
	rec.Tainted = tainted
	b.records[childID] = rec
	subs := make([]func(string), 0, len(b.settlementSubs))
	for _, fn := range b.settlementSubs {
		subs = append(subs, fn)
	}
	b.mu.Unlock()
	for _, fn := range subs {
		fn(childID)
	}
}

func initStaffTestGitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo, "-c", "core.hooksPath=/dev/null"}, args...)...)
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=tester@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=tester@example.com",
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	run("init")
	if err := os.WriteFile(filepath.Join(repo, "app.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatalf("write app.txt: %v", err)
	}
	run("add", "app.txt")
	run("commit", "-m", "initial")
	return repo
}

type teamWorkHarness struct {
	store      *SQLiteStore
	backend    *richBackend
	admitter   *fakeGroupAdmitter
	caps       *fakeUsageCapStore
	privacy    *fakePrivacyResolver
	inspector  *fakeToolInspector
	approvals  *fakeApprovalInspector
	observer   *fakeCheckObserver
	clock      *manualClock
	cfg        *Config
	dispatcher *Dispatcher
	svc        *Service
	clarSvc    *ClarificationService
	catalog    *stubCatalog
}

func newTeamWorkHarness(t *testing.T) *teamWorkHarness {
	t.Helper()
	db := openStaffTestDB(t)
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	clock := newManualClock(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))
	backend := newRichBackend(t, store)
	admitter := &fakeGroupAdmitter{}
	caps := newFakeUsageCapStore()
	priv := &fakePrivacyResolver{
		modes:      make(map[string]privacy.Mode),
		localRoute: make(map[string]bool),
	}
	inspector := newFakeToolInspector()
	approvals := &fakeApprovalInspector{pending: make(map[string]bool)}
	observer := &fakeCheckObserver{}
	cfg := Default()
	catalog := testSpecialistCatalog()
	catalog.specialists["main"] = []SpecialistInfo{
		{ID: "researcher", Name: "Researcher", RoutingTags: []string{"web_search"}, Tools: []string{"read_file", "web_search"}},
		{ID: "coder", Name: "Coder", RoutingTags: []string{"repo_write"}, Tools: []string{"read_file", "write_file", "exec", "code_execute"}},
		{ID: "private_agent", Name: "Private Specialist", RoutingTags: []string{"private"}, Tools: []string{"read_file"}},
	}
	catalog.byID["main"] = SpecialistInfo{ID: "main", Name: "Coordinator", Tools: []string{"read_file", "grep_search", "write_file"}}
	catalog.byID["researcher"] = catalog.specialists["main"][0]
	catalog.byID["coder"] = catalog.specialists["main"][1]
	catalog.byID["private_agent"] = catalog.specialists["main"][2]
	catalog.tools["main->coder"] = []string{"read_file", "write_file", "exec", "code_execute"}
	catalog.tools["main->private_agent"] = []string{"read_file"}

	for _, sessID := range []string{
		"sess-1", "sess-slots", "sess-stale", "sess-dag", "sess-dag-skip",
		"sess-trans", "sess-retry", "sess-cancel-turn", "sess-wait",
		"sess-stalled", "sess-early", "sess-depth", "sess-chk-skip",
		"sess-chk-wt", "sess-cost", "sess-deadline", "sess-priv-dep",
		"sess-priv-dep-2", "sess-priv", "sess-open-no-child", "sess-old-settled",
		"sess-sec-group_title", "sess-sec-task_title", "sess-sec-task_prompt",
		"sess-chk-budget", "sess-priv-wt", "sess-followup-start", "sess-followup-wait",
		"sess-sync-msg", "sess-cancel-chk", "sess-ext-race", "sess-everywhere-1", "sess-everywhere-2",
	} {
		seedStaffTestSession(t.Context(), t, db, sessID)
	}

	groupBus := NewGroupBus()
	clarBus := NewClarificationBus()
	dispatcher, err := NewDispatcher(&DispatcherDeps{
		Config:        cfg,
		Store:         store,
		Catalog:       catalog,
		Backend:       backend,
		GroupAdmitter: admitter,
		Privacy:       priv,
		UsageCaps:     caps,
		ToolInspector: inspector,
		Approvals:     approvals,
		CheckObserver: observer,
		GroupBus:      groupBus,
		ClarBus:       clarBus,
		Now:           clock.Now,
		PollInterval:  10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	svc, err := NewService(&ServiceDeps{
		Config:        cfg,
		Catalog:       catalog,
		Backend:       backend,
		Store:         store,
		Bus:           clarBus,
		GroupBus:      groupBus,
		Dispatcher:    dispatcher,
		Privacy:       priv,
		UsageCaps:     caps,
		ToolInspector: inspector,
		Approvals:     approvals,
		Now:           clock.Now,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	clarSvc, err := NewClarificationService(&ClarificationServiceDeps{
		Config:  cfg,
		Store:   store,
		Backend: backend,
		Bus:     clarBus,
		Now:     clock.Now,
	})
	if err != nil {
		t.Fatalf("NewClarificationService: %v", err)
	}
	return &teamWorkHarness{
		store:      store,
		backend:    backend,
		admitter:   admitter,
		caps:       caps,
		privacy:    priv,
		inspector:  inspector,
		approvals:  approvals,
		observer:   observer,
		clock:      clock,
		cfg:        cfg,
		dispatcher: dispatcher,
		svc:        svc,
		clarSvc:    clarSvc,
		catalog:    catalog,
	}
}

func TestOneReportPerRoundAndIdempotentCrashRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)

	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-1",
		ParentTurnID:       "turn-1",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Title:              "Three parallel tasks",
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "First", AgentID: "researcher", Task: "Task one"},
			{Title: "Second", AgentID: "researcher", Task: "Task two"},
			{Title: "Third", AgentID: "researcher", Task: "Task three"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	if err := h.dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce: %v", err)
	}
	tasks, err := h.store.ListGroupTasks(ctx, resp.GroupID)
	if err != nil || len(tasks) != 3 {
		t.Fatalf("ListGroupTasks = (%d, %v)", len(tasks), err)
	}
	for _, tk := range tasks {
		if tk.State != TaskStateRunning || tk.ChildID == "" {
			t.Fatalf("expected running task with child_id, got %+v", tk)
		}
	}

	h.backend.settle(tasks[0].ChildID, "succeeded", "out 1", 10, 100, false)
	if err := h.dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce after 1st settle: %v", err)
	}
	if h.admitter.count() != 0 {
		t.Fatalf("report fired early after 1st task: %d", h.admitter.count())
	}

	h.backend.settle(tasks[1].ChildID, "succeeded", "out 2", 10, 100, false)
	if err := h.dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce after 2nd settle: %v", err)
	}
	if h.admitter.count() != 0 {
		t.Fatalf("report fired early after 2nd task: %d", h.admitter.count())
	}

	h.backend.settle(tasks[2].ChildID, "succeeded", "out 3", 10, 100, false)
	if err := h.dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce after 3rd settle: %v", err)
	}
	if h.admitter.count() != 1 {
		t.Fatalf("expected exactly 1 group report wakeup, got %d", h.admitter.count())
	}
	w := h.admitter.list()[0]
	if w.GroupID != resp.GroupID || w.Round != 1 || w.State != GroupStateDone {
		t.Fatalf("unexpected wakeup metadata: %+v", w)
	}
	if !strings.Contains(w.Body, "out 1") || !strings.Contains(w.Body, "out 2") || !strings.Contains(w.Body, "out 3") {
		t.Fatalf("consolidated report missing task outputs: %s", w.Body)
	}

	for range 3 {
		if err := h.dispatcher.DispatchOnce(ctx); err != nil {
			t.Fatalf("repeat DispatchOnce: %v", err)
		}
	}
	if h.admitter.count() != 1 {
		t.Fatalf("re-sweep duplicated report: %d", h.admitter.count())
	}
}

func TestSlotQueueingWorktreeDeferralAndRuntimeOverloaded(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)
	h.backend.maxPerParent = 1
	h.backend.maxGlobal = 2
	repo := initStaffTestGitRepo(t)

	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-slots",
		ParentTurnID:       "turn-slots",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "First", AgentID: "researcher", Task: "Task one"},
			{Title: "Second worktree", AgentID: "coder", Task: "Task two", WorkspaceMode: "worktree", RepoPath: repo},
		},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	if err := h.dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce 1: %v", err)
	}
	tasks, err := h.store.ListGroupTasks(ctx, resp.GroupID)
	if err != nil {
		t.Fatalf("ListGroupTasks: %v", err)
	}
	if tasks[0].State != TaskStateRunning || tasks[1].State != TaskStateWaiting {
		t.Fatalf("expected task 1 running & task 2 waiting, got %s & %s", tasks[0].State, tasks[1].State)
	}
	if len(h.backend.wtCreated) != 0 {
		t.Fatalf("waiting worktree task must not create worktree before slot opens: %+v", h.backend.wtCreated)
	}

	overloaded := true
	h.backend.spawnErrFn = func(req *SpawnDelegationRequest) error {
		if overloaded && req.TargetAgentID == "coder" {
			overloaded = false
			return Errorf(ErrorCodeRuntimeOverloaded, "durable runtime busy")
		}
		return nil
	}

	h.backend.settle(tasks[0].ChildID, "succeeded", "done 1", 10, 100, false)
	if err := h.dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce overloaded: %v", err)
	}
	tasks, _ = h.store.ListGroupTasks(ctx, resp.GroupID)
	if tasks[1].State != TaskStateWaiting {
		t.Fatalf("runtime_overloaded must return task to waiting, got %s (err=%s)", tasks[1].State, tasks[1].ErrorCode)
	}

	if err := h.dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce after overload clears: %v", err)
	}
	tasks, _ = h.store.ListGroupTasks(ctx, resp.GroupID)
	if tasks[1].State != TaskStateRunning || h.backend.wtCreated[tasks[1].ChildID] != 1 {
		t.Fatalf("expected task 2 running with 1 worktree created, got state=%s wt=%+v", tasks[1].State, h.backend.wtCreated)
	}
}

func TestStaleClaimTakeoverReusesChildIDAndBaseCommit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)
	repo := initStaffTestGitRepo(t)
	blockInitial := true
	h.backend.spawnErrFn = func(*SpawnDelegationRequest) error {
		if blockInitial {
			return Errorf(ErrorCodeRuntimeOverloaded, "hold waiting before stale claim setup")
		}
		return nil
	}

	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-stale",
		ParentTurnID:       "turn-stale",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "Worktree job", AgentID: "coder", Task: "Edit file", WorkspaceMode: "worktree", RepoPath: repo},
		},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	blockInitial = false
	if _, err := h.store.db.ExecContext(ctx, `DELETE FROM staff_group_child WHERE group_id = ?`, resp.GroupID); err != nil {
		t.Fatalf("clear initial attempt child row: %v", err)
	}
	staleChildID := "ch_stale_1"
	claimedAt := h.clock.Now()
	if _, err := h.store.db.ExecContext(ctx,
		`UPDATE staff_group_task SET state = ?, child_id = ?, claimed_at = ? WHERE group_id = ? AND position = 1`,
		TaskStateStarting, staleChildID, claimedAt.UTC().Format(time.RFC3339Nano), resp.GroupID,
	); err != nil {
		t.Fatalf("force stale starting: %v", err)
	}
	if _, err := h.store.db.ExecContext(ctx,
		`INSERT INTO staff_group_child (child_id, group_id, role, position, attempt, round, base_commit, check_digest, created_at)
		 VALUES (?, ?, 'worker', 1, 1, 1, '', '', ?)`,
		staleChildID, resp.GroupID, claimedAt.UTC().Format(time.RFC3339Nano),
	); err != nil {
		t.Fatalf("seed staff_group_child: %v", err)
	}

	h.clock.Advance(61 * time.Second)
	if err := h.dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce stale takeover: %v", err)
	}
	tasks, err := h.store.ListGroupTasks(ctx, resp.GroupID)
	if err != nil {
		t.Fatalf("ListGroupTasks: %v", err)
	}
	if tasks[0].State != TaskStateRunning || tasks[0].ChildID != staleChildID {
		t.Fatalf("expected stale takeover to reuse child_id=%s and reach running, got %+v", staleChildID, tasks[0])
	}
	children, err := h.store.ListGroupChildren(ctx, resp.GroupID)
	if err != nil {
		t.Fatalf("ListGroupChildren: %v", err)
	}
	if len(children) != 1 || children[0].ChildID != staleChildID || children[0].BaseCommit == "" {
		t.Fatalf("expected single staff_group_child with resolved base_commit, got %+v", children)
	}
}

func TestAfterDAGValidationCapTaintAndSkipOnFailure(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)

	_, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-dag",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "A", AgentID: "researcher", Task: "A", After: []int{2}},
			{Title: "B", AgentID: "researcher", Task: "B", After: []int{1}},
		},
	})
	if !fault.HasCode(err, ErrorCodeTaskCycle) {
		t.Fatalf("cycle err = %v, want %s", err, ErrorCodeTaskCycle)
	}

	_, err = h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-dag",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "A", AgentID: "researcher", Task: "A"},
			{Title: "B", AgentID: "researcher", Task: strings.Repeat("x", 9001), After: []int{1}},
		},
	})
	if err == nil {
		t.Fatal("expected error for prompt > 9000 runes with after")
	}
	groups, err := h.store.ListGroups(ctx, "sess-dag", "", 10)
	if err != nil || len(groups) != 0 {
		t.Fatalf("rejected delegate calls must leave zero rows, got %d (%v)", len(groups), err)
	}

	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-dag",
		ParentTurnID:       "turn-dag",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "In1", AgentID: "researcher", Task: "Gather part 1"},
			{Title: "In2", AgentID: "researcher", Task: "Gather part 2"},
			{Title: "Synth", AgentID: "researcher", Task: "Synthesize inputs", After: []int{1, 2}},
		},
	})
	if err != nil {
		t.Fatalf("Delegate DAG: %v", err)
	}
	if err := h.dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce DAG 1: %v", err)
	}
	tasks, _ := h.store.ListGroupTasks(ctx, resp.GroupID)
	if tasks[0].State != TaskStateRunning || tasks[1].State != TaskStateRunning || tasks[2].State != TaskStateWaiting {
		t.Fatalf("unexpected initial DAG states: %s, %s, %s", tasks[0].State, tasks[1].State, tasks[2].State)
	}

	h.backend.settle(tasks[0].ChildID, "succeeded", strings.Repeat("A", 5000), 10, 100, true)
	h.backend.settle(tasks[1].ChildID, "succeeded", strings.Repeat("B", 5000), 10, 100, false)
	if err := h.dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce DAG 2: %v", err)
	}
	var synthReq *SpawnDelegationRequest
	for i := range h.backend.spawnRequests {
		if strings.Contains(h.backend.spawnRequests[i].Task, "Synthesize inputs") {
			synthReq = &h.backend.spawnRequests[i]
		}
	}
	if synthReq == nil {
		t.Fatal("expected dependent task 3 to spawn after inputs completed")
	}
	if !strings.Contains(synthReq.Task, "[untrusted_child_result") {
		t.Fatalf("dependent prompt missing untrusted_child_result wrapper: %s", synthReq.Task)
	}
	if !synthReq.ParentTainted {
		t.Fatal("dependent task must inherit taint from tainted input")
	}
	if len([]rune(synthReq.Task)) > maxAfterInputTotalRunes+1000 {
		t.Fatalf("dependent prompt input section exceeded 6000-rune cap: len=%d", len([]rune(synthReq.Task)))
	}

	respFail, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-dag-skip",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "Upstream", AgentID: "researcher", Task: "Will fail"},
			{Title: "Downstream", AgentID: "researcher", Task: "Depends on upstream", After: []int{1}},
		},
	})
	if err != nil {
		t.Fatalf("Delegate DAG skip: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	failTasks, _ := h.store.ListGroupTasks(ctx, respFail.GroupID)
	h.backend.settleWithError(failTasks[0].ChildID, "failed", "", "tool_failed", "boom", 10, 100, false)
	_ = h.dispatcher.DispatchOnce(ctx)
	failTasks, _ = h.store.ListGroupTasks(ctx, respFail.GroupID)
	if failTasks[1].State != TaskStateSkipped {
		t.Fatalf("dependent on failed input must be skipped, got %s", failTasks[1].State)
	}
}

func TestTransitionMatrixRaceAndIdempotentExtend(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)

	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-trans",
		ParentTurnID:       "turn-trans",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "T1", AgentID: "researcher", Task: "First"},
			{Title: "T2", AgentID: "researcher", Task: "Second", After: []int{1}},
		},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	tasks, _ := h.store.ListGroupTasks(ctx, resp.GroupID)

	if _, err := h.svc.Message(ctx, &MessageRequest{
		ParentSessionID: "sess-trans",
		PrincipalClass:  principal.ClassOwner,
		IsAgent:         true,
		ChildID:         tasks[0].ChildID,
		Message:         "steer while running",
		Background:      true,
	}); err != nil {
		t.Fatalf("message running task failed: %v", err)
	}

	if _, err := h.store.db.ExecContext(ctx,
		`INSERT INTO staff_group_child (child_id, group_id, role, position, attempt, round, base_commit, check_digest, created_at)
		 VALUES ('ch_checker_fake', ?, 'checker', NULL, 1, 1, '', '', ?)`,
		resp.GroupID, h.clock.Now().UTC().Format(time.RFC3339Nano),
	); err != nil {
		t.Fatalf("seed checker child: %v", err)
	}
	if _, err := h.svc.Message(ctx, &MessageRequest{
		ParentSessionID: "sess-trans",
		PrincipalClass:  principal.ClassOwner,
		IsAgent:         true,
		ChildID:         "ch_checker_fake",
		Message:         "cannot message checker",
		Background:      true,
	}); !fault.HasCode(err, ErrorCodeTaskNotMessageable) {
		t.Fatalf("message checker err = %v, want %s", err, ErrorCodeTaskNotMessageable)
	}
	_, _ = h.store.db.ExecContext(ctx, `DELETE FROM staff_group_child WHERE child_id = 'ch_checker_fake'`)

	h.backend.settle(tasks[0].ChildID, "succeeded", "done 1", 10, 100, false)
	_ = h.dispatcher.DispatchOnce(ctx)
	tasks, _ = h.store.ListGroupTasks(ctx, resp.GroupID)
	h.backend.settle(tasks[1].ChildID, "succeeded", "done 2", 10, 100, false)
	_ = h.dispatcher.DispatchOnce(ctx)

	grp, _, _ := h.store.GetGroup(ctx, resp.GroupID)
	if grp.State != GroupStateDone || grp.Round != 1 {
		t.Fatalf("expected settled round 1 done, got state=%s round=%d", grp.State, grp.Round)
	}

	msgResp, err := h.svc.Message(ctx, &MessageRequest{
		ParentSessionID: "sess-trans",
		PrincipalClass:  principal.ClassOwner,
		IsAgent:         true,
		ChildID:         tasks[0].ChildID,
		Message:         "follow-up starts round 2",
		Background:      true,
	})
	if err != nil {
		t.Fatalf("message settled task failed: %v", err)
	}
	if msgResp.Round != 2 {
		t.Fatalf("expected new round 2, got %+v", msgResp)
	}
	tasksAfterMsg, _ := h.store.ListGroupTasks(ctx, resp.GroupID)
	if !tasksAfterMsg[1].StaleInput {
		t.Fatal("dependent task 2 must be flagged stale_input after upstream follow-up")
	}

	if _, err := h.svc.Retry(ctx, &RetryRequest{
		GroupID:         resp.GroupID,
		ParentSessionID: "sess-trans",
		CheckSession:    true,
		IsAgent:         true,
		Positions:       []int{2},
	}); err != nil {
		t.Fatalf("retry task 2 while group working failed: %v", err)
	}

	ext1, err := h.svc.Extend(ctx, &ExtendRequest{
		IdempotencyKey:  "ext-key-1",
		GroupID:         resp.GroupID,
		ParentSessionID: "sess-trans",
		CheckSession:    true,
		IsAgent:         false,
		AmountMicros:    500_000,
	})
	if err != nil {
		t.Fatalf("Extend 1: %v", err)
	}
	ext2, err := h.svc.Extend(ctx, &ExtendRequest{
		IdempotencyKey:  "ext-key-1",
		GroupID:         resp.GroupID,
		ParentSessionID: "sess-trans",
		CheckSession:    true,
		IsAgent:         false,
		AmountMicros:    500_000,
	})
	if err != nil {
		t.Fatalf("Extend 2: %v", err)
	}
	if ext1.MaxCostMicros != ext2.MaxCostMicros || ext1.MaxCostMicros != h.cfg.GroupMaxCostMicros+500_000 {
		t.Fatalf("idempotent extend raised cap twice: %+v vs %+v", ext1, ext2)
	}

	var wg sync.WaitGroup
	var finishSuccess atomic.Int32
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, fErr := h.svc.Finish(ctx, &FinishRequest{
				GroupID:         resp.GroupID,
				ParentSessionID: "sess-trans",
				CheckSession:    true,
			}); fErr == nil {
				finishSuccess.Add(1)
			}
		}()
	}
	wg.Wait()
	grpFinal, _, _ := h.store.GetGroup(ctx, resp.GroupID)
	if !IsSettledGroupState(grpFinal.State) {
		t.Fatalf("group must be settled after concurrent finish, got %s", grpFinal.State)
	}
}

func TestAutoRetryZeroActingToolsPolicy(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)

	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-retry",
		ParentTurnID:       "turn-retry",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "ReadOnlyTools", AgentID: "coder", Task: "safe retry"},
			{Title: "ActingCodeExecute", AgentID: "coder", Task: "unsafe retry code_execute", Access: TaskAccessWrite},
			{Title: "ActingExec", AgentID: "coder", Task: "unsafe retry exec", Access: TaskAccessWrite},
			{Title: "UnknownTool", AgentID: "coder", Task: "unsafe retry unknown"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	tasks, _ := h.store.ListGroupTasks(ctx, resp.GroupID)

	h.inspector.calls["child:"+tasks[0].ChildID] = []ChildToolCall{
		{Name: "read_file"},
		{Name: "web_search"},
	}
	h.inspector.calls["child:"+tasks[1].ChildID] = []ChildToolCall{
		{Name: "code_execute"},
	}
	h.inspector.calls["child:"+tasks[2].ChildID] = []ChildToolCall{
		{Name: "exec"},
	}
	h.inspector.calls["child:"+tasks[3].ChildID] = []ChildToolCall{
		{Name: "mcp_custom_unknown"},
	}

	h.backend.settleWithError(tasks[0].ChildID, "failed", "", "provider_rate_limited", "429", 5, 50, false)
	h.backend.settleWithError(tasks[1].ChildID, "failed", "", "provider_rate_limited", "429", 5, 50, false)
	h.backend.settleWithError(tasks[2].ChildID, "failed", "", "provider_rate_limited", "429", 5, 50, false)
	h.backend.settleWithError(tasks[3].ChildID, "failed", "", "provider_error", "500", 5, 50, false)

	_ = h.dispatcher.DispatchOnce(ctx)
	tasks, _ = h.store.ListGroupTasks(ctx, resp.GroupID)
	if tasks[0].Attempt != 2 || tasks[0].State != TaskStateRunning {
		t.Fatalf("expected task 1 auto-retried to attempt 2 running, got %+v", tasks[0])
	}
	if tasks[1].Attempt != 1 || tasks[1].State != TaskStateFailed {
		t.Fatalf("expected task 2 with code_execute NOT retried, got %+v", tasks[1])
	}
	if tasks[2].Attempt != 1 || tasks[2].State != TaskStateFailed {
		t.Fatalf("expected task 3 with exec NOT retried, got %+v", tasks[2])
	}
	if tasks[3].Attempt != 1 || tasks[3].State != TaskStateFailed {
		t.Fatalf("expected task 4 with unknown tool NOT retried, got %+v", tasks[3])
	}

	h.backend.settleWithError(tasks[0].ChildID, "failed", "", "model_unavailable", "503", 5, 50, false)
	_ = h.dispatcher.DispatchOnce(ctx)
	tasks, _ = h.store.ListGroupTasks(ctx, resp.GroupID)
	if tasks[0].Attempt != 2 || tasks[0].State != TaskStateFailed {
		t.Fatalf("auto-retry must happen at most once, got %+v", tasks[0])
	}
}

func TestCancelGroupsByTurnPreventsStartAndReport(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)
	h.backend.maxPerParent = 1

	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-cancel-turn",
		ParentTurnID:       "turn-c1",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "Running", AgentID: "researcher", Task: "Task 1"},
			{Title: "Waiting", AgentID: "researcher", Task: "Task 2"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	tasks, _ := h.store.ListGroupTasks(ctx, resp.GroupID)
	if tasks[0].State != TaskStateRunning || tasks[1].State != TaskStateWaiting {
		t.Fatalf("unexpected pre-cancel states: %s, %s", tasks[0].State, tasks[1].State)
	}

	if err := h.svc.CancelGroupsByTurn(ctx, "sess-cancel-turn", "turn-c1"); err != nil {
		t.Fatalf("CancelGroupsByTurn: %v", err)
	}
	h.backend.settle(tasks[0].ChildID, "cancelled", "", 0, 0, false)
	_ = h.dispatcher.DispatchOnce(ctx)

	grp, _, _ := h.store.GetGroup(ctx, resp.GroupID)
	if grp.State != GroupStateCancelled || grp.DeliveredRound != grp.Round {
		t.Fatalf("expected cancelled group with delivered_round=round, got state=%s delivered=%d round=%d", grp.State, grp.DeliveredRound, grp.Round)
	}
	if len(h.backend.spawnRequests) != 1 {
		t.Fatalf("waiting task must never start after CancelGroupsByTurn, spawns=%d", len(h.backend.spawnRequests))
	}
	if h.admitter.count() != 0 {
		t.Fatalf("cancelled group must never emit a report, wakeups=%d", h.admitter.count())
	}
}

func TestWaiterLeaseTakeoverCrashResumeAndEarlyReturn(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)

	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-wait",
		ParentTurnID:       "turn-wait",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "W1", AgentID: "researcher", Task: "Work 1"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	tasks, _ := h.store.ListGroupTasks(ctx, resp.GroupID)

	if ok, err := h.store.SetWaiterLease(ctx, resp.GroupID, 1, "waiter-1", h.clock.Now().Add(waiterLeaseDuration), h.clock.Now()); err != nil || !ok {
		t.Fatalf("SetWaiterLease = (%v, %v)", ok, err)
	}
	h.backend.settle(tasks[0].ChildID, "succeeded", "final answer", 10, 100, false)
	_ = h.dispatcher.DispatchOnce(ctx)

	if h.admitter.count() != 0 {
		t.Fatalf("sweeper must respect active waiter lease, got %d wakeups", h.admitter.count())
	}

	taken, err := h.store.TakeWaiterReport(ctx, resp.GroupID, 1, "waiter-1", h.clock.Now())
	if err != nil || !taken {
		t.Fatalf("TakeWaiterReport = (%v, %v), want (true, nil)", taken, err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	if h.admitter.count() != 0 {
		t.Fatalf("sweeper must not emit after waiter claimed delivery, got %d", h.admitter.count())
	}

	grp, _, _ := h.store.GetGroup(ctx, resp.GroupID)
	if grp.DeliveredTo != "waiter-1" || grp.DeliveredRound != 1 {
		t.Fatalf("expected delivered_to=waiter-1 delivered_round=1, got %q %d", grp.DeliveredTo, grp.DeliveredRound)
	}

	respStalled, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-stalled",
		ParentTurnID:       "turn-stalled",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "S1", AgentID: "researcher", Task: "Stall test"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate stalled: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	stalledTasks, _ := h.store.ListGroupTasks(ctx, respStalled.GroupID)
	_, _ = h.store.SetWaiterLease(ctx, respStalled.GroupID, 1, "waiter-stalled", h.clock.Now().Add(waiterLeaseDuration), h.clock.Now())
	h.backend.settle(stalledTasks[0].ChildID, "succeeded", "after stall", 10, 100, false)
	_ = h.dispatcher.DispatchOnce(ctx)
	if h.admitter.count() != 0 {
		t.Fatal("sweeper fired before waiter lease expired")
	}

	h.clock.Advance(61 * time.Second)
	_ = h.dispatcher.DispatchOnce(ctx)
	if h.admitter.count() != 1 {
		t.Fatalf("sweeper must take over after expired waiter lease, got %d", h.admitter.count())
	}
	takenLate, err := h.store.TakeWaiterReport(ctx, respStalled.GroupID, 1, "waiter-stalled", h.clock.Now())
	if err != nil || takenLate {
		t.Fatalf("late waiter must not also take report after sweeper delivery: (%v, %v)", takenLate, err)
	}

	respClar, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-early",
		ParentTurnID:       "turn-early",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "NeedsClar", AgentID: "researcher", Task: "Ask question"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate early: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	clarTasks, _ := h.store.ListGroupTasks(ctx, respClar.GroupID)
	openRes, err := h.clarSvc.OpenWait(ctx, &toolbroker.DurableWaitOpenRequest{
		RunKey:     "child:" + clarTasks[0].ChildID,
		SignalName: "clar-1",
		OpenedAt:   h.clock.Now(),
		Request: &toolbroker.ToolRequest{
			SessionID:      "child:" + clarTasks[0].ChildID,
			AgentID:        "researcher",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginChild,
			Arguments:      json.RawMessage(`{"question":"Which region?"}`),
		},
	})
	if err != nil || openRes.Refused {
		t.Fatalf("OpenWait = (%+v, %v)", openRes, err)
	}
	earlyResp, err := h.svc.waitForGroupRound(ctx, respClar.GroupID, 1, "waiter-clar", false, h.clock.Now().Add(time.Second))
	if err != nil {
		t.Fatalf("waitForGroupRound clarification: %v", err)
	}
	if !earlyResp.AwaitingClarification || len(earlyResp.PendingClarifications) != 1 {
		t.Fatalf("expected early return on pending clarification, got %+v", earlyResp)
	}
}

func TestWakeupDepthCapAgentVsOwner(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)

	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-depth",
		ParentTurnID:       "turn-depth",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		ParentWakeupDepth:  1,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "D1", AgentID: "researcher", Task: "Depth test"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	tasks, _ := h.store.ListGroupTasks(ctx, resp.GroupID)
	h.backend.settleWithError(tasks[0].ChildID, "failed", "", "tool_failed", "boom", 10, 100, false)
	_ = h.dispatcher.DispatchOnce(ctx)

	if _, err := h.svc.Retry(ctx, &RetryRequest{
		GroupID:           resp.GroupID,
		ParentSessionID:   "sess-depth",
		CheckSession:      true,
		IsAgent:           true,
		ParentWakeupDepth: 2,
		Positions:         []int{1},
	}); !fault.HasCode(err, ErrorCodePermissionDenied) {
		t.Fatalf("agent retry at depth 2 err = %v, want %s", err, ErrorCodePermissionDenied)
	}

	if _, err := h.svc.Retry(ctx, &RetryRequest{
		GroupID:           resp.GroupID,
		ParentSessionID:   "sess-depth",
		CheckSession:      true,
		IsAgent:           false,
		ParentWakeupDepth: 2,
		Positions:         []int{1},
	}); err != nil {
		t.Fatalf("owner retry must start fresh depth 0 and succeed, got %v", err)
	}
	grp, _, _ := h.store.GetGroup(ctx, resp.GroupID)
	if grp.WakeupDepth != 0 {
		t.Fatalf("owner round wakeup_depth = %d, want 0", grp.WakeupDepth)
	}
}

func TestMandatoryReadOnlyCheckRepairAndMergeGuard(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)
	repo := initStaffTestGitRepo(t)

	respSearch, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-chk-skip",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Check:              false,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "WebOnly", AgentID: "researcher", Task: "Search docs"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate search: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	st, _ := h.store.ListGroupTasks(ctx, respSearch.GroupID)
	h.inspector.calls["child:"+st[0].ChildID] = []ChildToolCall{{Name: "web_search"}}
	h.backend.settle(st[0].ChildID, "succeeded", "found it", 10, 100, false)
	_ = h.dispatcher.DispatchOnce(ctx)
	gSkip, _, _ := h.store.GetGroup(ctx, respSearch.GroupID)
	if gSkip.CheckState != CheckStateNone || gSkip.State != GroupStateDone {
		t.Fatalf("web search alone must not trigger check, got state=%s check=%s", gSkip.State, gSkip.CheckState)
	}

	respWT, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-chk-wt",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Check:              false,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "WT1", AgentID: "coder", Task: "Edit file 1", WorkspaceMode: "worktree", RepoPath: repo},
			{Title: "WT2", AgentID: "coder", Task: "Edit file 2", WorkspaceMode: "worktree", RepoPath: repo},
		},
	})
	if err != nil {
		t.Fatalf("Delegate wt: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	wtTasks, _ := h.store.ListGroupTasks(ctx, respWT.GroupID)
	rec1, _, _ := h.backend.Get(ctx, wtTasks[0].ChildID)
	rec2, _, _ := h.backend.Get(ctx, wtTasks[1].ChildID)

	if err := os.WriteFile(filepath.Join(rec1.WorkspaceRoot, "f1.txt"), []byte("change 1\n"), 0o600); err != nil {
		t.Fatalf("write f1: %v", err)
	}
	if err := os.WriteFile(filepath.Join(rec2.WorkspaceRoot, "f2.txt"), []byte("change 2\n"), 0o600); err != nil {
		t.Fatalf("write f2: %v", err)
	}

	if err := h.svc.CheckAgentMerge(ctx, wtTasks[0].ChildID, 1); !fault.HasCode(err, ErrorCodeCheckRequired) {
		t.Fatalf("unchecked agent merge err = %v, want %s", err, ErrorCodeCheckRequired)
	}
	if err := h.svc.CheckAgentMerge(ctx, "ungrouped-child", 1); !fault.HasCode(err, ErrorCodeCheckRequired) {
		t.Fatalf("ungrouped agent merge err = %v, want %s", err, ErrorCodeCheckRequired)
	}

	h.backend.settle(wtTasks[0].ChildID, "succeeded", "edited f1", 10, 100, false)
	h.backend.settle(wtTasks[1].ChildID, "succeeded", "edited f2", 10, 100, false)
	_ = h.dispatcher.DispatchOnce(ctx)

	gChk, _, _ := h.store.GetGroup(ctx, respWT.GroupID)
	if gChk.State != GroupStateChecking || gChk.CheckState != CheckStateRunning {
		t.Fatalf("worktree changes must trigger check even with check:false, got state=%s check=%s", gChk.State, gChk.CheckState)
	}

	var checkerSpawn *SpawnDelegationRequest
	for i := range h.backend.spawnRequests {
		if h.backend.spawnRequests[i].TargetAgentID == "main" {
			checkerSpawn = &h.backend.spawnRequests[i]
		}
	}
	if checkerSpawn == nil {
		t.Fatal("expected checker spawn under coordinator persona")
	}
	for _, toolName := range checkerSpawn.AllowedTools {
		if toolName == "write_file" || toolName == "exec" {
			t.Fatalf("checker must never receive acting tool %q", toolName)
		}
	}

	checkerChildren, _ := h.store.ListGroupChildren(ctx, respWT.GroupID)
	var checkerID string
	for _, ch := range checkerChildren {
		if ch.Role == ChildRoleChecker {
			checkerID = ch.ChildID
		}
	}
	if checkerID == "" {
		t.Fatal("missing checker child row")
	}

	h.backend.settle(checkerID, "succeeded", "not valid json", 5, 50, false)
	_ = h.dispatcher.DispatchOnce(ctx)
	if len(h.backend.msgRequests) != 1 {
		t.Fatalf("expected 1 repair message to checker, got %d", len(h.backend.msgRequests))
	}

	h.backend.settle(checkerID, "succeeded", `{"verdict":"approved","summary":"Both changes look good","findings":[]}`, 5, 50, false)
	_ = h.dispatcher.DispatchOnce(ctx)

	gApproved, _, _ := h.store.GetGroup(ctx, respWT.GroupID)
	if gApproved.CheckState != CheckStateApproved || gApproved.State != GroupStateDone {
		t.Fatalf("expected approved check after repair, got state=%s check=%s", gApproved.State, gApproved.CheckState)
	}

	if err := h.svc.CheckAgentMerge(ctx, wtTasks[0].ChildID, 1); err != nil {
		t.Fatalf("first approved worktree merge refused: %v", err)
	}
	if err := h.svc.CheckAgentMerge(ctx, wtTasks[1].ChildID, 1); err != nil {
		t.Fatalf("second approved worktree merge refused: %v", err)
	}

	if err := os.WriteFile(filepath.Join(rec1.WorkspaceRoot, "f1.txt"), []byte("modified after check\n"), 0o600); err != nil {
		t.Fatalf("modify f1 after check: %v", err)
	}
	if err := h.svc.CheckAgentMerge(ctx, wtTasks[0].ChildID, 1); !fault.HasCode(err, ErrorCodeCheckRequired) {
		t.Fatalf("modified worktree after check must fail merge with %s, got %v", ErrorCodeCheckRequired, err)
	}
}

func TestGroupCostLimitPauseIdleRetryExtendAnd24hExpiry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)

	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-cost",
		ParentTurnID:       "turn-cost",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "Expensive", AgentID: "researcher", Task: "Work"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	tasks, _ := h.store.ListGroupTasks(ctx, resp.GroupID)

	h.backend.settleWithError(tasks[0].ChildID, "failed", "", "group_budget_exceeded", "group limit hit", 100, 2_000_000, false)
	_ = h.dispatcher.DispatchOnce(ctx)
	if len(h.backend.msgRequests) != 1 {
		t.Fatalf("expected 1 automatic idle retry on paused task, got %d", len(h.backend.msgRequests))
	}

	h.backend.settleWithError(tasks[0].ChildID, "failed", "", "group_budget_exceeded", "group limit hit again", 100, 2_000_000, false)
	_ = h.dispatcher.DispatchOnce(ctx)

	grp, _, _ := h.store.GetGroup(ctx, resp.GroupID)
	if grp.State != GroupStatePausedLimit || grp.PausedAt.IsZero() {
		t.Fatalf("expected paused_limit after idle retry refusal, got state=%s paused_at=%v", grp.State, grp.PausedAt)
	}

	if _, err := h.svc.Extend(ctx, &ExtendRequest{
		GroupID:         resp.GroupID,
		ParentSessionID: "sess-cost",
		CheckSession:    true,
		IsAgent:         true,
		AmountMicros:    1_000_000,
	}); !fault.HasCode(err, ErrorCodePermissionDenied) {
		t.Fatalf("agent extend must be refused, got %v", err)
	}

	extResp, err := h.svc.Extend(ctx, &ExtendRequest{
		GroupID:         resp.GroupID,
		ParentSessionID: "sess-cost",
		CheckSession:    true,
		IsAgent:         false,
		AmountMicros:    1_000_000,
	})
	if err != nil {
		t.Fatalf("owner Extend: %v", err)
	}
	if extResp.MaxCostMicros != 3_000_000 || h.caps.caps[GroupUsageKey(resp.GroupID)] != 3_000_000 {
		t.Fatalf("extend did not update group cap: resp=%+v caps=%+v", extResp, h.caps.caps)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	if len(h.backend.msgRequests) != 2 {
		t.Fatalf("expected paused task to continue same child after extend, msgRequests=%d", len(h.backend.msgRequests))
	}

	h.backend.settleWithError(tasks[0].ChildID, "failed", "", "group_budget_exceeded", "hit again", 100, 3_000_000, false)
	_ = h.dispatcher.DispatchOnce(ctx)
	h.backend.settleWithError(tasks[0].ChildID, "failed", "", "group_budget_exceeded", "hit again", 100, 3_000_000, false)
	_ = h.dispatcher.DispatchOnce(ctx)
	grp, _, _ = h.store.GetGroup(ctx, resp.GroupID)
	if grp.State != GroupStatePausedLimit {
		t.Fatalf("expected paused_limit before 24h expiry, got %s", grp.State)
	}

	h.clock.Advance(25 * time.Hour)
	_ = h.dispatcher.DispatchOnce(ctx)
	grp, _, _ = h.store.GetGroup(ctx, resp.GroupID)
	if !IsSettledGroupState(grp.State) {
		t.Fatalf("expected server to finish group after 24h in paused_limit, got %s", grp.State)
	}
}

func TestRoundDeadlineExcludesWaitingTimeAndResetsOnNewRound(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)
	h.cfg.GroupMaxDuration = configkit.Duration(10 * time.Minute)

	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-deadline",
		ParentTurnID:       "turn-dl",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "Long", AgentID: "researcher", Task: "Slow work"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	tasks, _ := h.store.ListGroupTasks(ctx, resp.GroupID)

	h.approvals.pending["child:"+tasks[0].ChildID] = true
	_ = h.dispatcher.DispatchOnce(ctx)

	h.clock.Advance(20 * time.Minute)
	_ = h.dispatcher.DispatchOnce(ctx)
	grp, _, _ := h.store.GetGroup(ctx, resp.GroupID)
	if grp.State != GroupStateWorking {
		t.Fatalf("group must not expire while waiting on approval, got %s", grp.State)
	}

	h.approvals.pending["child:"+tasks[0].ChildID] = false
	_ = h.dispatcher.DispatchOnce(ctx)
	h.clock.Advance(5 * time.Minute)
	_ = h.dispatcher.DispatchOnce(ctx)
	grp, _, _ = h.store.GetGroup(ctx, resp.GroupID)
	if grp.State != GroupStateWorking {
		t.Fatalf("group expired too early after pause resumed, got %s", grp.State)
	}

	h.clock.Advance(6 * time.Minute)
	_ = h.dispatcher.DispatchOnce(ctx)
	tasks, _ = h.store.ListGroupTasks(ctx, resp.GroupID)
	if tasks[0].ErrorCode != "deadline_exceeded" || tasks[0].State != TaskStateFailed {
		t.Fatalf("expected deadline_exceeded after active duration elapsed, got %+v", tasks[0])
	}
}

func TestLocalOnlyPrivacyEnforcementAcrossAllPaths(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)
	h.privacy.modes["private_agent"] = privacy.ModeLocalOnly
	h.privacy.modes["main"] = privacy.ModeHybrid
	h.privacy.localRoute["main"] = false

	marker := "LOCAL_ONLY_SECRET_MARKER_948271"

	_, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-priv-dep",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "Priv", AgentID: "private_agent", Task: "Analyze private note"},
			{Title: "Dep", AgentID: "researcher", Task: "Use private note", After: []int{1}},
		},
	})
	if !fault.HasCode(err, ErrorCodePrivateDependency) {
		t.Fatalf("after dependency on private task err = %v, want %s", err, ErrorCodePrivateDependency)
	}

	h.privacy.modes["main"] = privacy.ModeLocalOnly
	_, err = h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-priv-dep-2",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "Priv", AgentID: "private_agent", Task: "Analyze private note"},
			{Title: "Dep", AgentID: "researcher", Task: "Non-local dep under local coordinator", After: []int{1}},
		},
	})
	if !fault.HasCode(err, ErrorCodePrivateDependency) {
		t.Fatalf("non-local dependent on private task must fail even when coordinator is local_only, got %v", err)
	}
	h.privacy.modes["main"] = privacy.ModeHybrid

	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-priv",
		ParentTurnID:       "turn-priv",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Check:              true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "Priv1", AgentID: "private_agent", Task: "Private work 1"},
			{Title: "Priv2", AgentID: "private_agent", Task: "Private work 2"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate private: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	tasks, _ := h.store.ListGroupTasks(ctx, resp.GroupID)

	open1, err := h.clarSvc.OpenWait(ctx, &toolbroker.DurableWaitOpenRequest{
		RunKey:     "child:" + tasks[0].ChildID,
		SignalName: "clar-priv-1",
		OpenedAt:   h.clock.Now(),
		Request: &toolbroker.ToolRequest{
			SessionID:      "child:" + tasks[0].ChildID,
			AgentID:        "private_agent",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginChild,
			Arguments:      json.RawMessage(`{"question":"Clarify ` + marker + `"}`),
		},
	})
	if err != nil || open1.Refused {
		t.Fatalf("OpenWait 1 = (%+v, %v)", open1, err)
	}
	c1, found1, err := h.store.GetByToken(ctx, open1.TokenID)
	if err != nil || !found1 || !c1.OwnerOnly {
		t.Fatalf("clarification 1 = (%+v, %v, %v), want owner_only=true", c1, found1, err)
	}
	open2, err := h.clarSvc.OpenWait(ctx, &toolbroker.DurableWaitOpenRequest{
		RunKey:     "child:" + tasks[1].ChildID,
		SignalName: "clar-priv-2",
		OpenedAt:   h.clock.Now(),
		Request: &toolbroker.ToolRequest{
			SessionID:      "child:" + tasks[1].ChildID,
			AgentID:        "private_agent",
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginChild,
			Arguments:      json.RawMessage(`{"question":"Second private question ` + marker + `"}`),
		},
	})
	if err != nil || open2.Refused {
		t.Fatalf("two concurrent local_only workers must each be able to ask: (%+v, %v)", open2, err)
	}
	c2, found2, err := h.store.GetByToken(ctx, open2.TokenID)
	if err != nil || !found2 || !c2.OwnerOnly {
		t.Fatalf("clarification 2 = (%+v, %v, %v), want owner_only=true", c2, found2, err)
	}

	if _, _, err := h.clarSvc.PrepareAnswer(ctx, &AnswerInput{
		ParentSessionID:    "sess-priv",
		CheckParentSession: true,
		TokenID:            c1.TokenID,
		Answer:             "agent try",
		IsAgent:            true,
	}); !fault.HasCode(err, ErrorCodePermissionDenied) {
		t.Fatalf("agent must not answer owner_only clarification, got %v", err)
	}
	if _, _, err := h.clarSvc.PrepareAnswer(ctx, &AnswerInput{
		ParentSessionID:    "sess-priv",
		CheckParentSession: true,
		TokenID:            c1.TokenID,
		Answer:             "owner answer",
		IsAgent:            false,
	}); err != nil {
		t.Fatalf("owner answer failed: %v", err)
	}
	_, _, _ = h.clarSvc.PrepareAnswer(ctx, &AnswerInput{
		ParentSessionID:    "sess-priv",
		CheckParentSession: true,
		TokenID:            c2.TokenID,
		Answer:             "owner answer 2",
		IsAgent:            false,
	})

	h.backend.settleWithError(tasks[0].ChildID, "failed", "", "tool_failed", "leaked "+marker, 10, 100, false)
	h.backend.settle(tasks[1].ChildID, "succeeded", "secret output "+marker, 10, 100, false)
	_ = h.dispatcher.DispatchOnce(ctx)

	agentShow, err := h.svc.ShowGroup(ctx, &ShowGroupRequest{
		GroupID:         resp.GroupID,
		ParentSessionID: "sess-priv",
		CheckSession:    true,
		IsOwnerSurface:  false,
		CallerAgentID:   "main",
	})
	if err != nil {
		t.Fatalf("agent ShowGroup: %v", err)
	}
	rawAgentShow, err := json.Marshal(agentShow)
	if err != nil {
		t.Fatalf("marshal agentShow: %v", err)
	}
	if strings.Contains(string(rawAgentShow), marker) {
		t.Fatalf("private marker leaked into agent ShowGroup: %s", string(rawAgentShow))
	}
	if agentShow.CheckState != CheckStateUnavailable {
		t.Fatalf("expected check unavailable without local model route, got %s", agentShow.CheckState)
	}

	ownerShow, err := h.svc.ShowGroup(ctx, &ShowGroupRequest{
		GroupID:         resp.GroupID,
		ParentSessionID: "sess-priv",
		CheckSession:    true,
		IsOwnerSurface:  true,
	})
	if err != nil {
		t.Fatalf("owner ShowGroup: %v", err)
	}
	rawOwnerShow, err := json.Marshal(ownerShow)
	if err != nil {
		t.Fatalf("marshal ownerShow: %v", err)
	}
	if !strings.Contains(string(rawOwnerShow), marker) {
		t.Fatalf("owner ShowGroup should retain private output: %s", string(rawOwnerShow))
	}

	wakeups := h.admitter.list()
	if len(wakeups) != 1 {
		t.Fatalf("expected 1 wakeup, got %d", len(wakeups))
	}
	if strings.Contains(wakeups[0].Body, marker) {
		t.Fatalf("private marker leaked into group report: %s", wakeups[0].Body)
	}

	for _, ev := range h.observer.events {
		if strings.Contains(ev.ReasonCode, marker) {
			t.Fatalf("private marker leaked into limitation observer: %+v", ev)
		}
	}
}

func TestSecretScreeningRejectsLeavingZeroRows(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)
	h.svc.secrets = staticTestSecretSource{values: []string{"sk-super-secret-value-123456"}}

	cases := []struct {
		name  string
		title string
		task  DelegationTaskSpec
	}{
		{
			name:  "group_title",
			title: "Leak sk-super-secret-value-123456 here",
			task:  DelegationTaskSpec{Title: "Safe", AgentID: "researcher", Task: "Safe task"},
		},
		{
			name:  "task_title",
			title: "Safe group",
			task:  DelegationTaskSpec{Title: "Key sk-super-secret-value-123456", AgentID: "researcher", Task: "Safe task"},
		},
		{
			name:  "task_prompt",
			title: "Safe group",
			task:  DelegationTaskSpec{Title: "Safe", AgentID: "researcher", Task: "Use sk-super-secret-value-123456"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.svc.Delegate(ctx, &DelegateRequest{
				CoordinatorAgentID: "main",
				ParentSessionID:    "sess-sec-" + tc.name,
				OwnerID:            principal.OwnerID,
				PrincipalClass:     principal.ClassOwner,
				IsAgent:            true,
				Title:              tc.title,
				Background:         true,
				Tasks:              []DelegationTaskSpec{tc.task},
			})
			if !fault.HasCode(err, ErrorCodePermissionDenied) {
				t.Fatalf("secret in %s err = %v, want %s", tc.name, err, ErrorCodePermissionDenied)
			}
			groups, listErr := h.store.ListGroups(ctx, "sess-sec-"+tc.name, "", 10)
			if listErr != nil || len(groups) != 0 {
				t.Fatalf("secret rejection must leave zero group rows, got %d (%v)", len(groups), listErr)
			}
		})
	}
}

func TestRetentionPruneGroupsOrphanCapsAndProtectedSessions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)

	openResp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-open-no-child",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "Queued", AgentID: "researcher", Task: "Not spawned yet"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate open: %v", err)
	}

	oldResp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-old-settled",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "Old", AgentID: "researcher", Task: "Finish me"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate old: %v", err)
	}
	if _, err := h.svc.Finish(ctx, &FinishRequest{
		GroupID:         oldResp.GroupID,
		ParentSessionID: "sess-old-settled",
		CheckSession:    true,
	}); err != nil {
		t.Fatalf("Finish old: %v", err)
	}
	if err := h.dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce deliver finished report: %v", err)
	}

	h.caps.caps[GroupUsageKey("sg_orphan")] = 1_000_000

	h.clock.Advance(15 * 24 * time.Hour)
	cutoff := h.clock.Now().Add(-14 * 24 * time.Hour)

	protected, err := ProtectedSessions(ctx, h.store.db, []string{"sess-open-no-child", "sess-old-settled"}, cutoff)
	if err != nil {
		t.Fatalf("ProtectedSessions: %v", err)
	}
	if !protected["sess-open-no-child"] {
		t.Fatal("open group session with zero children must be protected")
	}
	if protected["sess-old-settled"] {
		t.Fatal("old settled group session with delivered report must not be protected")
	}

	deleted, err := h.svc.PruneGroups(ctx, 100)
	if err != nil {
		t.Fatalf("PruneGroups: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("PruneGroups deleted = %d, want 1", deleted)
	}
	if _, exists, _ := h.store.GetGroup(ctx, oldResp.GroupID); exists {
		t.Fatal("old settled group should be deleted")
	}
	if _, exists, _ := h.store.GetGroup(ctx, openResp.GroupID); !exists {
		t.Fatal("open group must survive retention prune")
	}
	if _, ok := h.caps.caps[GroupUsageKey("sg_orphan")]; ok {
		t.Fatal("orphan usage_group_cap row must be deleted during prune")
	}
	if _, ok := h.caps.caps[GroupUsageKey(openResp.GroupID)]; !ok {
		t.Fatal("open group usage_group_cap row must remain")
	}
}

func TestIsActingToolAndFilterReadOnlyDefinitions(t *testing.T) {
	t.Parallel()
	defs := []tools.Definition{
		{Name: "read_file"},
		{Name: "grep_search"},
		{Name: "web_search", ReachesNetwork: true},
		{Name: "write_file", Effectful: true, StateChanging: true},
		{Name: "code_execute", Effectful: true},
		{Name: "code_mode_run", Orchestration: true},
		{Name: "aura_staff_delegate", Operation: "staff.delegate"},
	}
	ro := FilterReadOnlyDefinitions(defs, []string{"read_file", "grep_search", "web_search", "write_file", "code_execute", "code_mode_run", "aura_staff_delegate"}, nil)
	if !slices.Equal(ro, []string{"code_mode_run", "grep_search", "read_file"}) {
		t.Fatalf("FilterReadOnlyDefinitions = %v", ro)
	}
	if !IsActingToolDefinition(&defs[4]) {
		t.Fatal("code_execute must count as an acting tool")
	}
	if !IsActingToolDefinition(&defs[3]) {
		t.Fatal("write_file must count as an acting tool")
	}
	if !IsActingToolDefinition(nil) {
		t.Fatal("unknown tool (nil def) must fail closed as acting")
	}
	if err := errors.New("check sentinel"); err == nil {
		t.Fatal("unreachable")
	}
}

func TestCheckerGroupBudgetExceededAutoRetryPauseExtendAndSettle(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)

	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-chk-budget",
		ParentTurnID:       "turn-chk-budget",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Check:              true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "Write patch", AgentID: "coder", Task: "Apply patch"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	tasks, _ := h.store.ListGroupTasks(ctx, resp.GroupID)
	h.backend.settle(tasks[0].ChildID, "succeeded", "patch applied", 20, 500_000, false)
	_ = h.dispatcher.DispatchOnce(ctx)

	checker1, ok, err := h.store.LatestCheckerChild(ctx, resp.GroupID, 1)
	if err != nil || !ok {
		t.Fatalf("LatestCheckerChild 1 = (%+v, %v, %v)", checker1, ok, err)
	}
	h.backend.settleWithError(checker1.ChildID, "failed", "", "group_budget_exceeded", "checker hit cap", 10, 1_500_000, false)
	_ = h.dispatcher.DispatchOnce(ctx)

	checker2, ok, err := h.store.LatestCheckerChild(ctx, resp.GroupID, 1)
	if err != nil || !ok || checker2.ChildID == checker1.ChildID || checker2.Attempt <= checker1.Attempt {
		t.Fatalf("expected auto-retry checker with fresh child_id & higher attempt, got c1=%+v c2=%+v (%v, %v)", checker1, checker2, ok, err)
	}
	var checkerSpawnKeys []string
	for i := range h.backend.spawnRequests {
		if h.backend.spawnRequests[i].TargetAgentID == "main" {
			checkerSpawnKeys = append(checkerSpawnKeys, h.backend.spawnRequests[i].IdempotencyKey)
		}
	}
	if len(checkerSpawnKeys) != 2 || checkerSpawnKeys[0] == checkerSpawnKeys[1] {
		t.Fatalf("checker retries must use distinct child-keyed idempotency keys, got %v", checkerSpawnKeys)
	}

	h.backend.settleWithError(checker2.ChildID, "failed", "", "group_budget_exceeded", "checker hit cap again", 10, 1_500_000, false)
	_ = h.dispatcher.DispatchOnce(ctx)

	grpPaused, _, _ := h.store.GetGroup(ctx, resp.GroupID)
	if grpPaused.State != GroupStatePausedLimit || grpPaused.CheckState != CheckStateDue {
		t.Fatalf("expected paused_limit with check_state=due, got state=%s check=%s", grpPaused.State, grpPaused.CheckState)
	}

	extResp, err := h.svc.Extend(ctx, &ExtendRequest{
		GroupID:         resp.GroupID,
		ParentSessionID: "sess-chk-budget",
		CheckSession:    true,
		IsAgent:         false,
		AmountMicros:    1_000_000,
	})
	if err != nil || extResp.MaxCostMicros != 3_000_000 {
		t.Fatalf("Extend = (%+v, %v)", extResp, err)
	}

	grpResumed, _, _ := h.store.GetGroup(ctx, resp.GroupID)
	if grpResumed.State != GroupStateChecking || grpResumed.CheckState != CheckStateRunning {
		t.Fatalf("expected extend to transition paused_limit -> checking/running, got state=%s check=%s", grpResumed.State, grpResumed.CheckState)
	}
	checker3, ok, err := h.store.LatestCheckerChild(ctx, resp.GroupID, 1)
	if err != nil || !ok || checker3.ChildID == checker2.ChildID || checker3.Attempt <= checker2.Attempt {
		t.Fatalf("expected new checker after extend, got c2=%+v c3=%+v (%v, %v)", checker2, checker3, ok, err)
	}
	h.backend.settle(checker3.ChildID, "succeeded", `{"verdict":"approved","summary":"Checked after extend","findings":[]}`, 10, 200_000, false)
	_ = h.dispatcher.DispatchOnce(ctx)

	grpDone, _, _ := h.store.GetGroup(ctx, resp.GroupID)
	if grpDone.State != GroupStateDone || grpDone.CheckState != CheckStateApproved {
		t.Fatalf("expected group done with approved check, got state=%s check=%s", grpDone.State, grpDone.CheckState)
	}
	h.dispatcher.repairMu.Lock()
	remRepair := len(h.dispatcher.checkerRepairTried)
	remBudget := len(h.dispatcher.checkerBudgetRetried)
	h.dispatcher.repairMu.Unlock()
	if remRepair != 0 || remBudget != 0 {
		t.Fatalf("expected checker trackers cleared after completion, got repair=%d budget=%d", remRepair, remBudget)
	}
}

func TestLocalOnlyWorktreeDiffMetadataRedactedFromNonLocalAgent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)
	h.privacy.modes["private_agent"] = privacy.ModeLocalOnly
	h.privacy.modes["main"] = privacy.ModeHybrid

	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-priv-wt",
		ParentTurnID:       "turn-priv-wt",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "Secret repo work", AgentID: "private_agent", Task: "Inspect private notes"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	tasks, _ := h.store.ListGroupTasks(ctx, resp.GroupID)

	h.backend.mu.Lock()
	rec := h.backend.records[tasks[0].ChildID]
	rec.WorkspaceRoot = "/secret/private-worktree-path"
	rec.WorktreeBranch = "aura/wt/secret-branch-name"
	rec.ChangedFiles = []string{"salaries_2026.csv"}
	rec.CommitsAhead = 2
	rec.Dirty = true
	rec.DiffStat = "salaries_2026.csv | 42 ++++++"
	h.backend.records[tasks[0].ChildID] = rec
	h.backend.mu.Unlock()

	if _, err := h.store.db.ExecContext(ctx,
		`UPDATE staff_group_task SET error_code = ? WHERE group_id = ? AND position = 1`,
		taskErrorBudgetRetryPending, resp.GroupID,
	); err != nil {
		t.Fatalf("set internal sentinel error_code: %v", err)
	}

	agentShow, err := h.svc.ShowGroup(ctx, &ShowGroupRequest{
		GroupID:         resp.GroupID,
		ParentSessionID: "sess-priv-wt",
		CheckSession:    true,
		IsOwnerSurface:  false,
		CallerAgentID:   "main",
	})
	if err != nil {
		t.Fatalf("agent ShowGroup: %v", err)
	}
	rawAgent, err := json.Marshal(agentShow)
	if err != nil {
		t.Fatalf("marshal agentShow: %v", err)
	}
	for _, leaked := range []string{"/secret/private-worktree-path", "secret-branch-name", "salaries_2026.csv", taskErrorBudgetRetryPending} {
		if strings.Contains(string(rawAgent), leaked) {
			t.Fatalf("agent ShowGroup leaked %q: %s", leaked, string(rawAgent))
		}
	}
	if agentShow.Tasks[0].CommitsAhead != 0 || agentShow.Tasks[0].Dirty {
		t.Fatalf("agent ShowGroup leaked commits/dirty metadata: %+v", agentShow.Tasks[0])
	}

	grp, _, _ := h.store.GetGroup(ctx, resp.GroupID)
	tasks, _ = h.store.ListGroupTasks(ctx, resp.GroupID)
	delResp := h.svc.buildGroupDelegateResponse(ctx, &grp, tasks, nil, false, false, "")
	rawDel, err := json.Marshal(delResp)
	if err != nil {
		t.Fatalf("marshal delResp: %v", err)
	}
	for _, leaked := range []string{"/secret/private-worktree-path", "secret-branch-name", "salaries_2026.csv", "42 ++++++", taskErrorBudgetRetryPending} {
		if strings.Contains(string(rawDel), leaked) {
			t.Fatalf("agent DelegateResponse leaked %q: %s", leaked, string(rawDel))
		}
	}
	if delResp.Delegations[0].CommitsAhead != 0 || delResp.Delegations[0].Dirty || delResp.Delegations[0].DiffStat != "" {
		t.Fatalf("agent DelegateResponse leaked worktree fields: %+v", delResp.Delegations[0])
	}

	ownerShow, err := h.svc.ShowGroup(ctx, &ShowGroupRequest{
		GroupID:         resp.GroupID,
		ParentSessionID: "sess-priv-wt",
		CheckSession:    true,
		IsOwnerSurface:  true,
	})
	if err != nil {
		t.Fatalf("owner ShowGroup: %v", err)
	}
	if ownerShow.Tasks[0].WorkspaceRoot != "/secret/private-worktree-path" || len(ownerShow.Tasks[0].ChangedFiles) != 1 || ownerShow.Tasks[0].CommitsAhead != 2 {
		t.Fatalf("owner ShowGroup must retain worktree metadata: %+v", ownerShow.Tasks[0])
	}
}

func TestFollowUpDuringStartingAndPreSpawnWaitingPreservesClaimAndAdditionalTokens(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)

	blockSpawn := true
	h.backend.spawnErrFn = func(*SpawnDelegationRequest) error {
		if blockSpawn {
			return Errorf(ErrorCodeRuntimeOverloaded, "hold before spawn")
		}
		return nil
	}

	respStart, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-followup-start",
		ParentTurnID:       "turn-fs",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "Start task", AgentID: "researcher", Task: "Initial work"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate start: %v", err)
	}
	blockSpawn = false

	claimedChildID := "ch_starting_claim_1"
	claimedAt := h.clock.Now()
	_, _ = h.store.db.ExecContext(ctx, `DELETE FROM staff_group_child WHERE group_id = ?`, respStart.GroupID)
	if _, err := h.store.db.ExecContext(ctx,
		`UPDATE staff_group_task SET state = ?, child_id = ?, claimed_at = ? WHERE group_id = ? AND position = 1`,
		TaskStateStarting, claimedChildID, claimedAt.UTC().Format(time.RFC3339Nano), respStart.GroupID,
	); err != nil {
		t.Fatalf("force starting state: %v", err)
	}
	if _, err := h.store.db.ExecContext(ctx,
		`INSERT INTO staff_group_child (child_id, group_id, role, position, attempt, round, base_commit, check_digest, created_at)
		 VALUES (?, ?, 'worker', 1, 1, 1, '', '', ?)`,
		claimedChildID, respStart.GroupID, claimedAt.UTC().Format(time.RFC3339Nano),
	); err != nil {
		t.Fatalf("insert group child: %v", err)
	}

	msgResp, err := h.svc.Message(ctx, &MessageRequest{
		ParentSessionID:  "sess-followup-start",
		PrincipalClass:   principal.ClassOwner,
		IsAgent:          true,
		ChildID:          claimedChildID,
		Message:          "extra instructions while starting",
		AdditionalTokens: 5000,
		Background:       true,
	})
	if err != nil || msgResp.DeliveredMode != "stored_pending" {
		t.Fatalf("Message while starting = (%+v, %v)", msgResp, err)
	}
	tasks, _ := h.store.ListGroupTasks(ctx, respStart.GroupID)
	if tasks[0].ClaimedAt.IsZero() {
		t.Fatal("storing pending_message on starting task must preserve claimed_at")
	}

	h.clock.Advance(61 * time.Second)
	if err := h.dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce launch initial child: %v", err)
	}
	tasks, _ = h.store.ListGroupTasks(ctx, respStart.GroupID)
	if tasks[0].State != TaskStateRunning || strings.TrimSpace(tasks[0].PendingMessage) == "" {
		t.Fatalf("initial spawn must transition to running while preserving pending_message, got %+v", tasks[0])
	}

	h.backend.settle(claimedChildID, "succeeded", "gen 1 done", 10, 100, false)
	if err := h.dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce deliver queued follow-up: %v", err)
	}
	if len(h.backend.msgRequests) != 1 {
		t.Fatalf("expected queued follow-up delivered after gen 1 settled, got %d", len(h.backend.msgRequests))
	}
	if h.backend.msgRequests[0].Message != "extra instructions while starting" || h.backend.msgRequests[0].AdditionalTokens != 5000 {
		t.Fatalf("unexpected follow-up request: %+v", h.backend.msgRequests[0])
	}

	blockSpawn = true
	respWait, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-followup-wait",
		ParentTurnID:       "turn-fw",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "Waiting task", AgentID: "researcher", Task: "Initial waiting work"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate waiting: %v", err)
	}
	blockSpawn = false
	if _, err := h.store.db.ExecContext(ctx,
		`UPDATE staff_group_task SET pending_message = ? WHERE group_id = ? AND position = 1`,
		encodePendingFollowUp("pre-spawn queued note", 3000, false), respWait.GroupID,
	); err != nil {
		t.Fatalf("seed pre-spawn pending_message: %v", err)
	}
	if err := h.dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce pre-spawn waiting: %v", err)
	}
	waitTasks, _ := h.store.ListGroupTasks(ctx, respWait.GroupID)
	if waitTasks[0].State != TaskStateRunning || waitTasks[0].ErrorCode == "spawn_failed" {
		t.Fatalf("pre-spawn waiting task with pending_message must spawn first without spawn_failed, got %+v", waitTasks[0])
	}
	h.backend.settle(waitTasks[0].ChildID, "succeeded", "waiting gen 1 done", 10, 100, false)
	if err := h.dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce deliver pre-spawn waiting follow-up: %v", err)
	}
	if len(h.backend.msgRequests) != 2 || h.backend.msgRequests[1].Message != "pre-spawn queued note" || h.backend.msgRequests[1].AdditionalTokens != 3000 {
		t.Fatalf("expected pre-spawn waiting follow-up delivered after gen 1, got %+v", h.backend.msgRequests)
	}
}

func TestSyncMessageWaiterLeaseCrashResumeAndLostRace(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)

	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-sync-msg",
		ParentTurnID:       "turn-sm",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "Sync msg", AgentID: "researcher", Task: "Work"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	tasks, _ := h.store.ListGroupTasks(ctx, resp.GroupID)
	childID := tasks[0].ChildID

	// Settle once Message is waiting: a worker that settled before the message
	// reached it would start a new generation that nothing here settles.
	h.backend.onSubscribe = sync.OnceFunc(func() {
		h.backend.mu.Lock()
		rec := h.backend.records[childID]
		rec.Generation = 2
		h.backend.records[childID] = rec
		h.backend.mu.Unlock()
		h.backend.settle(childID, "succeeded", "steered result", 15, 150, false)
	})

	syncResp, err := h.svc.Message(ctx, &MessageRequest{
		IdempotencyKey:  "sync-msg-key-1",
		ParentSessionID: "sess-sync-msg",
		PrincipalClass:  principal.ClassOwner,
		IsAgent:         true,
		ChildID:         childID,
		Message:         "finish fast",
		Background:      false,
		Timeout:         2 * time.Second,
	})
	if err != nil {
		t.Fatalf("sync Message on running group task: %v", err)
	}
	if syncResp.Output != "steered result" {
		t.Fatalf("sync Message output = %q, want steered result", syncResp.Output)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	if h.admitter.count() != 0 {
		t.Fatalf("sweeper must not double-deliver after sync Message took waiter report, got %d", h.admitter.count())
	}

	resumedResp, err := h.svc.Message(ctx, &MessageRequest{
		IdempotencyKey:  "sync-msg-key-1",
		ParentSessionID: "sess-sync-msg",
		PrincipalClass:  principal.ClassOwner,
		IsAgent:         true,
		ChildID:         childID,
		Message:         "finish fast",
		Background:      false,
		Timeout:         2 * time.Second,
	})
	if err != nil {
		t.Fatalf("crash-resume Message: %v", err)
	}
	if resumedResp.DeliveredMode != "delivered" || resumedResp.Output != "steered result" {
		t.Fatalf("crash-resume response = %+v", resumedResp)
	}
	if len(h.backend.msgRequests) != 1 {
		t.Fatalf("crash-resume must not send duplicate message to backend, got %d", len(h.backend.msgRequests))
	}
}

func TestMessageAndRetryCancelRunningChecker(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)

	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-cancel-chk",
		ParentTurnID:       "turn-cc",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Check:              true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "Task 1", AgentID: "researcher", Task: "Work 1"},
			{Title: "Task 2", AgentID: "researcher", Task: "Work 2"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	_ = h.dispatcher.DispatchOnce(ctx)
	tasks, _ := h.store.ListGroupTasks(ctx, resp.GroupID)
	h.backend.settle(tasks[0].ChildID, "succeeded", "ok 1", 10, 100, false)
	h.backend.settleWithError(tasks[1].ChildID, "failed", "", "tool_failed", "err 2", 10, 100, false)
	_ = h.dispatcher.DispatchOnce(ctx)

	checker1, ok, err := h.store.LatestCheckerChild(ctx, resp.GroupID, 1)
	if err != nil || !ok {
		t.Fatalf("expected running checker before retry: (%+v, %v, %v)", checker1, ok, err)
	}

	if _, err := h.svc.Retry(ctx, &RetryRequest{
		GroupID:         resp.GroupID,
		ParentSessionID: "sess-cancel-chk",
		CheckSession:    true,
		IsAgent:         true,
		Positions:       []int{2},
	}); err != nil {
		t.Fatalf("Retry during checking: %v", err)
	}
	if !slices.Contains(h.backend.cancelledKeys, "child:"+checker1.ChildID) {
		t.Fatalf("Retry resetting active check must cancel running checker, cancelled=%v", h.backend.cancelledKeys)
	}

	tasks, _ = h.store.ListGroupTasks(ctx, resp.GroupID)
	h.backend.settle(tasks[1].ChildID, "succeeded", "ok 2", 10, 100, false)
	_ = h.dispatcher.DispatchOnce(ctx)
	checker2, ok, err := h.store.LatestCheckerChild(ctx, resp.GroupID, 1)
	if err != nil || !ok || checker2.ChildID == checker1.ChildID {
		t.Fatalf("expected second running checker before message: (%+v, %v, %v)", checker2, ok, err)
	}

	if _, err := h.svc.Message(ctx, &MessageRequest{
		ParentSessionID: "sess-cancel-chk",
		PrincipalClass:  principal.ClassOwner,
		IsAgent:         true,
		ChildID:         tasks[0].ChildID,
		Message:         "update task 1 while checking",
		Background:      true,
	}); err != nil {
		t.Fatalf("Message during checking: %v", err)
	}
	if !slices.Contains(h.backend.cancelledKeys, "child:"+checker2.ChildID) {
		t.Fatalf("Message resetting active check must cancel running checker, cancelled=%v", h.backend.cancelledKeys)
	}
}

func TestConcurrentDirectExtendAndCancelEverywhereUngrouped(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newTeamWorkHarness(t)

	resp, err := h.svc.Delegate(ctx, &DelegateRequest{
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-ext-race",
		ParentTurnID:       "turn-er",
		OwnerID:            principal.OwnerID,
		PrincipalClass:     principal.ClassOwner,
		IsAgent:            true,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{Title: "Extend race", AgentID: "researcher", Task: "Work"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}

	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = h.svc.Extend(ctx, &ExtendRequest{
				IdempotencyKey:  "same-concurrent-key",
				GroupID:         resp.GroupID,
				ParentSessionID: "sess-ext-race",
				CheckSession:    true,
				IsAgent:         false,
				AmountMicros:    500_000,
			})
		}()
	}
	wg.Wait()
	grp, _, _ := h.store.GetGroup(ctx, resp.GroupID)
	if grp.MaxCostMicros != h.cfg.GroupMaxCostMicros+500_000 {
		t.Fatalf("concurrent direct Extend incremented cap multiple times: got %d, want %d", grp.MaxCostMicros, h.cfg.GroupMaxCostMicros+500_000)
	}

	h.backend.putRecord(DelegationRecord{
		ChildID:         "ch_ungrouped_1",
		ChildSessionID:  "child:ch_ungrouped_1",
		ParentSessionID: "sess-everywhere-1",
		DurableKey:      "child:ch_ungrouped_1",
		State:           "running",
	})
	h.backend.putRecord(DelegationRecord{
		ChildID:         "ch_ungrouped_2",
		ChildSessionID:  "child:ch_ungrouped_2",
		ParentSessionID: "sess-everywhere-2",
		DurableKey:      "child:ch_ungrouped_2",
		State:           "running",
	})

	targets, err := h.svc.PrepareCancel(ctx, &CancelRequest{
		All:        true,
		Everywhere: true,
	})
	if err != nil {
		t.Fatalf("PrepareCancel everywhere: %v", err)
	}
	if err := h.svc.FinalizeCancel(ctx, targets); err != nil {
		t.Fatalf("FinalizeCancel everywhere: %v", err)
	}
	if !slices.Contains(h.backend.cancelledKeys, "child:ch_ungrouped_1") || !slices.Contains(h.backend.cancelledKeys, "child:ch_ungrouped_2") {
		t.Fatalf("cancel --all --everywhere must also cancel active ungrouped children across sessions, got %v", h.backend.cancelledKeys)
	}
}
