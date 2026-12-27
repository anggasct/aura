package staff

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
)

type fakeBackend struct {
	mu             sync.Mutex
	db             *sql.DB
	t              *testing.T
	nextID         int
	spawnRequests  []SpawnDelegationRequest
	msgRequests    []MessageDelegationRequest
	records        map[string]DelegationRecord
	bySession      map[string]string
	settlementSubs map[int]func(string)
	nextSubID      int
	cancelledKeys  []string
	onSpawn        func(rec DelegationRecord)
	onSubscribe    func()
}

func newFakeBackend(db *sql.DB, t *testing.T) *fakeBackend {
	return &fakeBackend{
		db:             db,
		t:              t,
		records:        make(map[string]DelegationRecord),
		bySession:      make(map[string]string),
		settlementSubs: make(map[int]func(string)),
	}
}

func (b *fakeBackend) putRecord(rec DelegationRecord) {
	b.mu.Lock()
	b.records[rec.ChildID] = rec
	if rec.ChildSessionID != "" {
		b.bySession[rec.ChildSessionID] = rec.ChildID
	}
	b.mu.Unlock()
}

func (b *fakeBackend) settle(childID, state, output string, tokens, cost int64, tainted bool) {
	b.mu.Lock()
	rec := b.records[childID]
	rec.State = state
	rec.Status = state
	rec.Output = output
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

func (b *fakeBackend) Spawn(ctx context.Context, req *SpawnDelegationRequest) (SpawnedDelegation, error) {
	b.mu.Lock()
	b.nextID++
	id := strings.TrimSpace(req.ChildID)
	if id == "" {
		id = fmt.Sprintf("ch-%d", b.nextID)
	}
	childSess := "child:" + id
	b.spawnRequests = append(b.spawnRequests, *req)
	rec := DelegationRecord{
		ChildID:                id,
		ChildSessionID:         childSess,
		ParentSessionID:        req.ParentSessionID,
		ParentTurnID:           req.ParentTurnID,
		ParentAgentID:          req.ParentAgentID,
		AgentID:                req.TargetAgentID,
		TaskSummary:            req.TaskSummary,
		DurableKey:             "child:" + id,
		State:                  "running",
		BudgetTokens:           req.BudgetTokens,
		Tainted:                req.ParentTainted,
		Private:                req.Private,
		GroupBound:             req.GroupBound,
		ParentOrigin:           string(req.ParentOrigin),
		ParentReplyContextJSON: req.ParentReplyContextJSON,
		ParentWakeupDepth:      req.ParentWakeupDepth,
	}
	b.records[id] = rec
	b.bySession[childSess] = id
	onSpawn := b.onSpawn
	b.mu.Unlock()

	if b.db != nil {
		seedStaffTestSessionAndChild(ctx, b.t, b.db, req.ParentSessionID, childSess, id)
	}
	if onSpawn != nil {
		onSpawn(rec)
	}
	return SpawnedDelegation{
		ChildID:        id,
		ChildSessionID: childSess,
		AgentID:        req.TargetAgentID,
		DurableKey:     rec.DurableKey,
		State:          "running",
	}, nil
}

func (b *fakeBackend) Get(_ context.Context, childID string) (DelegationRecord, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rec, ok := b.records[childID]
	return rec, ok, nil
}

func (b *fakeBackend) GetByChildSession(_ context.Context, childSessionID string) (DelegationRecord, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	id, ok := b.bySession[childSessionID]
	if !ok {
		return DelegationRecord{}, false, nil
	}
	return b.records[id], true, nil
}

func (b *fakeBackend) List(_ context.Context, filter *DelegationFilter) ([]DelegationRecord, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]DelegationRecord, 0, len(b.records))
	for id := range b.records {
		rec := b.records[id]
		if filter != nil {
			if filter.ParentSessionID != "" && rec.ParentSessionID != filter.ParentSessionID {
				continue
			}
			if filter.State != "" && rec.State != filter.State {
				continue
			}
		}
		out = append(out, rec)
	}
	return out, nil
}

func (b *fakeBackend) SubscribeSettlement(fn func(childID string)) func() {
	b.mu.Lock()
	b.nextSubID++
	id := b.nextSubID
	b.settlementSubs[id] = fn
	onSubscribe := b.onSubscribe
	b.mu.Unlock()
	if onSubscribe != nil {
		onSubscribe()
	}
	return func() {
		b.mu.Lock()
		delete(b.settlementSubs, id)
		b.mu.Unlock()
	}
}

func (b *fakeBackend) PrepareCancelOne(_ context.Context, parentSessionID, childID string, _ time.Time) (CancelTarget, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rec, ok := b.records[childID]
	if !ok {
		return CancelTarget{}, Errorf(ErrorCodeNotFound, "child %q not found", childID)
	}
	if parentSessionID != "" && rec.ParentSessionID != parentSessionID {
		return CancelTarget{}, Errorf(ErrorCodePermissionDenied, "session does not own child %q", childID)
	}
	rec.State = "cancelled"
	b.records[childID] = rec
	return CancelTarget{ChildID: childID, DurableKey: rec.DurableKey, State: "cancelled"}, nil
}

func (b *fakeBackend) PrepareCancelAll(_ context.Context, parentSessionID, _ string, _ time.Time) ([]CancelTarget, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var targets []CancelTarget
	for id := range b.records {
		rec := b.records[id]
		if parentSessionID != "" && rec.ParentSessionID != parentSessionID {
			continue
		}
		if isTerminalChildState(rec.State) {
			continue
		}
		rec.State = "cancelled"
		b.records[id] = rec
		targets = append(targets, CancelTarget{ChildID: id, DurableKey: rec.DurableKey, State: "cancelled"})
	}
	return targets, nil
}

func (b *fakeBackend) CancelDurable(_ context.Context, durableKey string) error {
	b.mu.Lock()
	b.cancelledKeys = append(b.cancelledKeys, durableKey)
	b.mu.Unlock()
	return nil
}

func (b *fakeBackend) Message(_ context.Context, req *MessageDelegationRequest) (MessageDelegationOutcome, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.msgRequests = append(b.msgRequests, *req)
	rec, ok := b.records[req.ChildID]
	if !ok {
		return MessageDelegationOutcome{}, Errorf(ErrorCodeNotFound, "child %q not found", req.ChildID)
	}
	if req.ParentSessionID != "" && rec.ParentSessionID != req.ParentSessionID {
		return MessageDelegationOutcome{}, Errorf(ErrorCodePermissionDenied, "session does not own child %q", req.ChildID)
	}
	if req.ParentTainted {
		rec.Tainted = true
	}
	mode := "queued_followup"
	if req.Interrupt {
		mode = "interrupted"
	} else if isTerminalChildState(rec.State) {
		mode = "new_generation"
		rec.State = "running"
	}
	b.records[req.ChildID] = rec
	return MessageDelegationOutcome{
		ChildID:       rec.ChildID,
		SessionID:     rec.ChildSessionID,
		MessageID:     "msg-" + req.ChildID,
		Generation:    2,
		State:         rec.State,
		DeliveredMode: mode,
		Created:       true,
	}, nil
}

func testSpecialistCatalog() *stubCatalog {
	res := SpecialistInfo{
		ID:          "researcher",
		Name:        "Research Specialist",
		Description: "Web research and evidence synthesis",
		RoutingTags: []string{"research"},
		MemoryScope: "persona",
		Tools:       []string{"web_search", "read_file"},
	}
	cod := SpecialistInfo{
		ID:          "coder",
		Name:        "Code Specialist",
		Description: "Go implementation and review",
		RoutingTags: []string{"coding"},
		MemoryScope: "persona",
		Tools:       []string{"read_file", "write_file"},
	}
	return &stubCatalog{
		specialists: map[string][]SpecialistInfo{"main": {res, cod}},
		byID:        map[string]SpecialistInfo{"researcher": res, "coder": cod},
		tools: map[string][]string{
			"main->researcher": {"web_search", "read_file"},
			"main->coder":      {"read_file", "write_file"},
		},
	}
}

func TestServiceParallelDelegationBudgetSplitAndConflictGuidance(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openStaffTestDB(t)
	seedStaffTestSession(t.Context(), t, db, "sess-parent")
	seedStaffTestSession(t.Context(), t, db, "sess-owner")
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	backend := newFakeBackend(db, t)
	backend.onSpawn = func(rec DelegationRecord) {
		go func() {
			time.Sleep(15 * time.Millisecond)
			if rec.AgentID == "researcher" {
				backend.settle(rec.ChildID, "succeeded", "Recommend option A based on benchmarks.", 500, 1200, true)
			} else {
				backend.settle(rec.ChildID, "succeeded", "Recommend option B for maintainability.", 700, 1800, false)
			}
		}()
	}

	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	cfg := Default()
	cfg.Enabled = true
	svc, err := NewService(&ServiceDeps{
		Config:        cfg,
		Catalog:       testSpecialistCatalog(),
		Backend:       backend,
		Store:         store,
		ToolInspector: newFakeToolInspector(),
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	resp, err := svc.Delegate(ctx, &DelegateRequest{
		IdempotencyKey:     "req-1",
		PrincipalClass:     principal.ClassOwner,
		OwnerID:            principal.OwnerID,
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-parent",
		ParentTurnID:       "turn-1",
		ParentOrigin:       turn.OriginTerminal,
		ParentBudgetTokens: 2000,
		ParentBudgetCost:   0.50,
		ParentBudgetTools:  10,
		ParentDeadline:     now.Add(2 * time.Minute),
		Tasks: []DelegationTaskSpec{
			{RoutingTags: []string{"research"}, Task: "Evaluate benchmarks"},
			{AgentID: "coder", Task: "Evaluate code maintainability", Tools: []string{"read_file"}},
		},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	if resp.CompletedCount != 2 || resp.FailedCount != 0 || resp.TimedOutCount != 0 {
		t.Fatalf("unexpected counts: %+v", resp)
	}
	if !resp.Tainted {
		t.Fatal("expected monotonic taint OR from tainted researcher output")
	}
	if len(resp.Attribution) != 2 {
		t.Fatalf("attribution len = %d, want 2", len(resp.Attribution))
	}
	if !strings.Contains(resp.Guidance, "disagree") && !strings.Contains(resp.Guidance, "conflicting") {
		t.Fatalf("expected conflict guidance for 2+ completed outputs, got: %s", resp.Guidance)
	}
	for _, req := range backend.spawnRequests {
		if req.BudgetTokens != 1000 {
			t.Fatalf("BudgetTokens = %d, want split 1000", req.BudgetTokens)
		}
		if req.BudgetCostMicros != 250000 {
			t.Fatalf("BudgetCostMicros = %d, want split 250000", req.BudgetCostMicros)
		}
		if req.Timeout > 2*time.Minute {
			t.Fatalf("Timeout = %v exceeded parent deadline clamp 2m", req.Timeout)
		}
		if !req.SuppressCompletionWakeup {
			t.Fatal("synchronous delegation must suppress duplicate completion wakeup")
		}
	}
}

func TestServiceAtomicPreflightAndGuards(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openStaffTestDB(t)
	seedStaffTestSession(t.Context(), t, db, "sess-parent")
	seedStaffTestSession(t.Context(), t, db, "sess-owner")
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	backend := newFakeBackend(db, t)
	cfg := Default()
	cfg.Enabled = true
	cfg.MaxFanOut = 2

	svc, err := NewService(&ServiceDeps{
		Config:        cfg,
		Catalog:       testSpecialistCatalog(),
		Backend:       backend,
		Store:         store,
		ToolInspector: newFakeToolInspector(),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	if _, err := svc.Delegate(ctx, &DelegateRequest{
		PrincipalClass:     principal.ClassOwner,
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-parent",
		ParentOrigin:       turn.OriginTerminal,
		Tasks: []DelegationTaskSpec{
			{AgentID: "researcher", Task: "Valid task"},
			{AgentID: "unknown-specialist", Task: "Invalid specialist"},
		},
	}); !fault.HasCode(err, ErrorCodeSpecialistDenied) {
		t.Fatalf("expected ErrorCodeSpecialistDenied, got %v", err)
	}
	if len(backend.spawnRequests) != 0 {
		t.Fatalf("atomic pre-flight must spawn 0 children on invalid batch, got %d", len(backend.spawnRequests))
	}

	if _, err := svc.Delegate(ctx, &DelegateRequest{
		PrincipalClass:     principal.ClassOwner,
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-parent",
		ParentOrigin:       turn.OriginTerminal,
		Tasks: []DelegationTaskSpec{
			{AgentID: "researcher", Task: "1"},
			{AgentID: "coder", Task: "2"},
			{AgentID: "researcher", Task: "3"},
		},
	}); !fault.HasCode(err, ErrorCodeFanOutExceeded) {
		t.Fatalf("expected ErrorCodeFanOutExceeded, got %v", err)
	}

	if _, err := svc.Delegate(ctx, &DelegateRequest{
		PrincipalClass:     principal.ClassOwner,
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-parent",
		ParentOrigin:       turn.OriginChild,
		Tasks:              []DelegationTaskSpec{{AgentID: "researcher", Task: "nested"}},
	}); !fault.HasCode(err, ErrorCodePermissionDenied) {
		t.Fatalf("expected nested OriginChild refusal, got %v", err)
	}

	if _, err := svc.Delegate(ctx, &DelegateRequest{
		PrincipalClass:     principal.ClassOwner,
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-parent",
		ParentOrigin:       turn.OriginTerminal,
		ParentWakeupDepth:  maxStaffWakeupDepth,
		Background:         true,
		Tasks:              []DelegationTaskSpec{{AgentID: "researcher", Task: "bg loop"}},
	}); !fault.HasCode(err, ErrorCodePermissionDenied) {
		t.Fatalf("expected wakeup depth refusal, got %v", err)
	}
}

func TestServiceSyncWaitReturnsEarlyOnClarificationWithoutDeadlock(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openStaffTestDB(t)
	seedStaffTestSession(t.Context(), t, db, "sess-parent")
	seedStaffTestSession(t.Context(), t, db, "sess-owner")
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	bus := NewClarificationBus()
	backend := newFakeBackend(db, t)
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	backend.onSpawn = func(rec DelegationRecord) {
		go func() {
			time.Sleep(15 * time.Millisecond)
			_ = store.Open(ctx, &ClarificationRecord{
				TokenID:           "sc_inline_1",
				ClarificationID:   "run:" + rec.ChildID + ":sig1",
				RunKey:            rec.DurableKey,
				SignalName:        "sig1",
				ChildID:           rec.ChildID,
				ChildSessionID:    rec.ChildSessionID,
				SpecialistAgentID: rec.AgentID,
				ParentSessionID:   rec.ParentSessionID,
				ParentTurnID:      rec.ParentTurnID,
				ParentAgentID:     rec.ParentAgentID,
				Question:          "Should I target staging or prod?",
				CreatedAt:         now,
				ExpiresAt:         now.Add(10 * time.Minute),
			})
			bus.Notify(rec.ChildID)
		}()
	}

	cfg := Default()
	cfg.Enabled = true
	svc, err := NewService(&ServiceDeps{
		Config:        cfg,
		Catalog:       testSpecialistCatalog(),
		Backend:       backend,
		Store:         store,
		Bus:           bus,
		ToolInspector: newFakeToolInspector(),
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	resp, err := svc.Delegate(ctx, &DelegateRequest{
		PrincipalClass:     principal.ClassOwner,
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-parent",
		ParentTurnID:       "turn-sync",
		ParentOrigin:       turn.OriginTerminal,
		Timeout:            5 * time.Second,
		Tasks:              []DelegationTaskSpec{{AgentID: "researcher", Task: "Audit deployment"}},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	if !resp.AwaitingClarification || len(resp.PendingClarifications) != 1 || resp.PendingClarifications[0].TokenID != "sc_inline_1" {
		t.Fatalf("expected early clarification return, got %+v", resp)
	}
	if !resp.Tainted {
		t.Fatal("early clarification return must mark response tainted")
	}

	rec, found, err := store.GetByToken(ctx, "sc_inline_1")
	if err != nil || !found || rec.WakeupDeliveredAt.IsZero() {
		t.Fatalf("expected wakeup_delivered_at stamped on inline handoff to prevent duplicate wakeup, got (%+v, %v, %v)", rec, found, err)
	}
}

func TestServicePartialFailureAndBackgroundMode(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openStaffTestDB(t)
	seedStaffTestSession(t.Context(), t, db, "sess-parent")
	seedStaffTestSession(t.Context(), t, db, "sess-owner")
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	backend := newFakeBackend(db, t)
	backend.onSpawn = func(rec DelegationRecord) {
		go func() {
			time.Sleep(15 * time.Millisecond)
			if rec.AgentID == "researcher" {
				backend.settle(rec.ChildID, "succeeded", "Research complete", 300, 600, false)
			} else {
				backend.settle(rec.ChildID, "failed", "", 100, 200, false)
			}
		}()
	}

	cfg := Default()
	cfg.Enabled = true
	svc, err := NewService(&ServiceDeps{
		Config:        cfg,
		Catalog:       testSpecialistCatalog(),
		Backend:       backend,
		Store:         store,
		ToolInspector: newFakeToolInspector(),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	resp, err := svc.Delegate(ctx, &DelegateRequest{
		PrincipalClass:     principal.ClassOwner,
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-parent",
		ParentOrigin:       turn.OriginTerminal,
		Tasks: []DelegationTaskSpec{
			{AgentID: "researcher", Task: "Task A"},
			{AgentID: "coder", Task: "Task B"},
		},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	if resp.CompletedCount != 1 || resp.FailedCount != 1 || len(resp.Missing) != 1 || resp.Missing[0].SpecialistID != "coder" {
		t.Fatalf("expected partial failure with missing coder, got %+v", resp)
	}

	bgResp, err := svc.Delegate(ctx, &DelegateRequest{
		PrincipalClass:     principal.ClassOwner,
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-parent",
		ParentOrigin:       turn.OriginTerminal,
		Background:         true,
		Tasks:              []DelegationTaskSpec{{AgentID: "researcher", Task: "Background watch"}},
	})
	if err != nil {
		t.Fatalf("Background Delegate: %v", err)
	}
	if len(bgResp.Delegations) != 1 || bgResp.Delegations[0].State != "running" {
		t.Fatalf("expected running background delegation, got %+v", bgResp)
	}
	lastSpawn := backend.spawnRequests[len(backend.spawnRequests)-1]
	if !lastSpawn.SuppressCompletionWakeup {
		t.Fatal("group child delegation must suppress per-child completion wakeup")
	}
}

func TestServiceSyncWaitPropagatesContextCancellation(t *testing.T) {
	t.Parallel()
	db := openStaffTestDB(t)
	seedStaffTestSession(t.Context(), t, db, "sess-parent")
	seedStaffTestSession(t.Context(), t, db, "sess-owner")
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	backend := newFakeBackend(db, t)
	cfg := Default()
	cfg.Enabled = true
	svc, err := NewService(&ServiceDeps{
		Config:        cfg,
		Catalog:       testSpecialistCatalog(),
		Backend:       backend,
		Store:         store,
		ToolInspector: newFakeToolInspector(),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	waitCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	waiting := make(chan struct{})
	var closeWaiting sync.Once
	backend.onSubscribe = func() {
		closeWaiting.Do(func() { close(waiting) })
	}
	go func() {
		select {
		case <-waiting:
			cancel()
		case <-waitCtx.Done():
		}
	}()
	_, err = svc.Delegate(waitCtx, &DelegateRequest{
		PrincipalClass:     principal.ClassOwner,
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-parent",
		ParentOrigin:       turn.OriginTerminal,
		Timeout:            5 * time.Second,
		Tasks:              []DelegationTaskSpec{{AgentID: "researcher", Task: "Never finishes"}},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on parent cancel, got %v", err)
	}
}

func TestDelegateWorktreeValidationAndExecutionTargetPassthrough(t *testing.T) {
	t.Parallel()
	db := openStaffTestDB(t)
	seedStaffTestSession(t.Context(), t, db, "sess-parent")
	seedStaffTestSession(t.Context(), t, db, "sess-owner")
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	backend := newFakeBackend(db, t)
	svc, err := NewService(&ServiceDeps{
		Config:        Default(),
		Catalog:       testSpecialistCatalog(),
		Backend:       backend,
		Store:         store,
		ToolInspector: newFakeToolInspector(),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	if _, err := svc.Delegate(t.Context(), &DelegateRequest{
		PrincipalClass:     principal.ClassOwner,
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-parent",
		ParentOrigin:       turn.OriginTerminal,
		Background:         true,
		Tasks: []DelegationTaskSpec{{
			AgentID:       "coder",
			Task:          "Edit files",
			WorkspaceMode: "invalid-mode",
		}},
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("invalid workspace_mode err = %v, want %s", err, ErrorCodeInvalidArgument)
	}

	if _, err := svc.Delegate(t.Context(), &DelegateRequest{
		PrincipalClass:     principal.ClassOwner,
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-parent",
		ParentOrigin:       turn.OriginTerminal,
		Background:         true,
		Tasks: []DelegationTaskSpec{{
			AgentID:       "coder",
			Task:          "Edit files",
			WorkspaceMode: "shared",
			BaseRef:       "main",
		}},
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("base_ref with shared mode err = %v, want %s", err, ErrorCodeInvalidArgument)
	}

	if _, err := svc.Delegate(t.Context(), &DelegateRequest{
		PrincipalClass:     principal.ClassOwner,
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-parent",
		ParentOrigin:       turn.OriginTerminal,
		Background:         true,
		Tasks: []DelegationTaskSpec{{
			AgentID:  "coder",
			Task:     "Edit files",
			RepoPath: "/repo",
		}},
	}); !fault.HasCode(err, ErrorCodePermissionDenied) {
		t.Fatalf("repo_path without attached folder err = %v, want %s", err, ErrorCodePermissionDenied)
	}

	targetDir := t.TempDir()
	target := &turn.ExecutionTarget{
		Mode:      turn.ExecutionTargetModeStation,
		ProjectID: "proj_1",
		Folders: []turn.ResolvedProjectFolder{{
			ID:        "fld_1",
			Alias:     "app",
			Location:  turn.ExecutionTargetModeStation,
			RootPath:  targetDir,
			IsPrimary: true,
		}},
	}
	resp, err := svc.Delegate(t.Context(), &DelegateRequest{
		PrincipalClass:     principal.ClassOwner,
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-parent",
		ParentOrigin:       turn.OriginTerminal,
		ExecutionTarget:    target,
		Background:         true,
		Tasks: []DelegationTaskSpec{{
			AgentID:       "coder",
			Task:          "Implement feature in worktree",
			Access:        TaskAccessWrite,
			WorkspaceMode: "worktree",
			RepoPath:      targetDir,
			BaseRef:       "main",
		}},
	})
	if err != nil {
		t.Fatalf("Delegate worktree: %v", err)
	}
	if len(resp.Delegations) != 1 || len(backend.spawnRequests) != 1 {
		t.Fatalf("unexpected delegations/spawns: %+v", resp)
	}
	gotSpawn := backend.spawnRequests[0]
	if gotSpawn.WorkspaceMode != "worktree" || gotSpawn.RepoPath != targetDir || gotSpawn.BaseRef != "main" {
		t.Fatalf("spawn worktree fields = %+v", gotSpawn)
	}
	if gotSpawn.ExecutionTarget == nil || gotSpawn.ExecutionTarget.ProjectID != "proj_1" {
		t.Fatalf("spawn ExecutionTarget = %+v, want proj_1", gotSpawn.ExecutionTarget)
	}

	spawnCountBefore := len(backend.spawnRequests)
	if _, err := svc.Delegate(t.Context(), &DelegateRequest{
		PrincipalClass:     principal.ClassOwner,
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-parent",
		ParentOrigin:       turn.OriginTerminal,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{AgentID: "coder", Task: "Valid first task", WorkspaceMode: "worktree", BaseRef: "main"},
			{AgentID: "coder", Task: "Bad ref task", WorkspaceMode: "worktree", BaseRef: "--upload-pack=evil"},
		},
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("invalid base_ref err = %v, want %s", err, ErrorCodeInvalidArgument)
	}
	if len(backend.spawnRequests) != spawnCountBefore {
		t.Fatalf("pre-flight invalid base_ref spawned %d tasks, want 0", len(backend.spawnRequests)-spawnCountBefore)
	}
	if _, err := svc.Delegate(t.Context(), &DelegateRequest{
		PrincipalClass:     principal.ClassOwner,
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-parent",
		ParentOrigin:       turn.OriginTerminal,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{AgentID: "coder", Task: "Bad repo path", WorkspaceMode: "worktree", RepoPath: "/srv/\x00bad"},
		},
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("NUL byte repo_path err = %v, want %s", err, ErrorCodeInvalidArgument)
	}
}

type staticTestSecretSource struct {
	values []string
}

func (s staticTestSecretSource) Contains(text string) bool {
	for _, v := range s.values {
		if v != "" && strings.Contains(text, v) {
			return true
		}
	}
	return false
}

func (s staticTestSecretSource) Snapshot(context.Context) (secret.Screen, error) {
	return s, nil
}

func TestMessageSteerValidationIsolationTaintAndSecretScreening(t *testing.T) {
	t.Parallel()
	db := openStaffTestDB(t)
	seedStaffTestSession(t.Context(), t, db, "sess-parent")
	seedStaffTestSession(t.Context(), t, db, "sess-owner")
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	backend := newFakeBackend(db, t)
	svc, err := NewService(&ServiceDeps{
		Config:        Default(),
		Catalog:       testSpecialistCatalog(),
		Backend:       backend,
		Store:         store,
		ToolInspector: newFakeToolInspector(),
		Secrets:       staticTestSecretSource{values: []string{"sk-live-secret-token-999"}},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	delResp, err := svc.Delegate(t.Context(), &DelegateRequest{
		PrincipalClass:     principal.ClassOwner,
		CoordinatorAgentID: "main",
		ParentSessionID:    "sess-owner",
		ParentOrigin:       turn.OriginTerminal,
		Background:         true,
		Tasks:              []DelegationTaskSpec{{AgentID: "researcher", Task: "Research topic"}},
	})
	if err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	childID := delResp.Delegations[0].ChildID

	if _, err := svc.Message(t.Context(), &MessageRequest{
		PrincipalClass:  principal.ClassPublic,
		ParentSessionID: "sess-owner",
		ChildID:         childID,
		Message:         "Steer",
		Background:      true,
	}); !fault.HasCode(err, ErrorCodePermissionDenied) {
		t.Fatalf("non-owner Message err = %v, want %s", err, ErrorCodePermissionDenied)
	}

	if _, err := svc.Message(t.Context(), &MessageRequest{
		PrincipalClass:       principal.ClassOwner,
		ParentSessionID:      "sess-other",
		RequireParentSession: true,
		ParentOrigin:         turn.OriginTerminal,
		ChildID:              childID,
		Message:              "Cross-session steer",
		Background:           true,
	}); !fault.HasCode(err, ErrorCodePermissionDenied) {
		t.Fatalf("cross-session Message err = %v, want %s", err, ErrorCodePermissionDenied)
	}

	if _, err := svc.Message(t.Context(), &MessageRequest{
		PrincipalClass:  principal.ClassOwner,
		ParentSessionID: "sess-owner",
		ParentOrigin:    turn.OriginTerminal,
		ChildID:         childID,
		Message:         "Use key sk-live-secret-token-999",
		Background:      true,
	}); !fault.HasCode(err, ErrorCodePermissionDenied) {
		t.Fatalf("secret-bearing Message err = %v, want %s", err, ErrorCodePermissionDenied)
	}

	msgResp, err := svc.Message(t.Context(), &MessageRequest{
		PrincipalClass:       principal.ClassOwner,
		ParentSessionID:      "sess-owner",
		RequireParentSession: true,
		ParentOrigin:         turn.OriginTerminal,
		ParentTainted:        true,
		ParentTaintSource:    "web_fetch",
		ChildID:              childID,
		Message:              "Focus on benchmarks only",
		Interrupt:            true,
		Background:           true,
	})
	if err != nil {
		t.Fatalf("Message steer: %v", err)
	}
	if msgResp.ChildID != childID || msgResp.DeliveredMode != "interrupted" || !msgResp.Tainted {
		t.Fatalf("unexpected MessageResponse: %+v", msgResp)
	}
	if len(backend.msgRequests) != 1 || backend.msgRequests[0].Timeout != 0 {
		t.Fatalf("omitted timeout must pass 0 to backend so child inherits config default, got %+v", backend.msgRequests)
	}

	ops := NewOperations(svc, nil)
	var msgHandle operation.Handler
	for _, b := range ops.Bindings() {
		if b.ID == operationMessage {
			msgHandle = b.Handle
			break
		}
	}
	if msgHandle == nil {
		t.Fatal("staff.message binding missing")
	}
	if _, err := msgHandle(t.Context(), &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceAgent, Class: principal.ClassOwner, Origin: string(turn.OriginTerminal)},
		Input:  json.RawMessage(`{"child_id":"` + childID + `","message":"No session on agent"}`),
	}); !fault.HasCode(err, ErrorCodePermissionDenied) {
		t.Fatalf("SurfaceAgent without session err = %v, want %s", err, ErrorCodePermissionDenied)
	}
	if _, err := msgHandle(t.Context(), &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, Class: principal.ClassOwner, Origin: string(turn.OriginApp)},
		Input:  json.RawMessage(`{"child_id":"` + childID + `","message":"All Chats owner steer","background":true}`),
	}); err != nil {
		t.Fatalf("SurfaceChat All Chats steer err = %v", err)
	}

	backend.mu.Lock()
	rec := backend.records[childID]
	rec.Generation = 1
	rec.State = "cancelled"
	rec.Output = "stale gen1 output"
	backend.records[childID] = rec
	backend.mu.Unlock()

	go func() {
		time.Sleep(40 * time.Millisecond)
		backend.mu.Lock()
		r := backend.records[childID]
		r.Generation = 2
		r.State = "succeeded"
		r.Status = "completed"
		r.Output = "gen2 settled output"
		backend.records[childID] = r
		subs := make([]func(string), 0, len(backend.settlementSubs))
		for _, fn := range backend.settlementSubs {
			subs = append(subs, fn)
		}
		backend.mu.Unlock()
		for _, fn := range subs {
			fn(childID)
		}
	}()

	syncResp, err := svc.Message(t.Context(), &MessageRequest{
		PrincipalClass:  principal.ClassOwner,
		ParentSessionID: "sess-owner",
		ParentOrigin:    turn.OriginTerminal,
		ChildID:         childID,
		Message:         "Wait for gen2",
		Interrupt:       true,
		Background:      false,
		Timeout:         2 * time.Second,
	})
	if err != nil {
		t.Fatalf("sync Message err = %v", err)
	}
	if syncResp.TimedOut || syncResp.Generation != 2 || syncResp.Output != "gen2 settled output" {
		t.Fatalf("sync Message waited on wrong generation: %+v", syncResp)
	}

	backend.mu.Lock()
	delete(backend.records, childID)
	backend.mu.Unlock()
	if _, err := svc.waitForMessageSettlement(t.Context(), &MessageDelegationOutcome{
		ChildID:    childID,
		SessionID:  "child:" + childID,
		Generation: 2,
	}, false, time.Now().UTC().Add(time.Second)); !fault.HasCode(err, ErrorCodeNotFound) {
		t.Fatalf("missing child wait err = %v, want %s", err, ErrorCodeNotFound)
	}
}
