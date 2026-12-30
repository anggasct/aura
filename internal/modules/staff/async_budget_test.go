package staff

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type testBudgetCatalog struct {
	specialists map[string][]SpecialistInfo
	allowed     map[string][]string
}

func (c *testBudgetCatalog) SpecialistsFor(coordinatorID string) []SpecialistInfo {
	return c.specialists[coordinatorID]
}

func (c *testBudgetCatalog) ResolveSpecialist(coordinatorID string, _ []string, preferID *string) (SpecialistInfo, error) {
	list := c.specialists[coordinatorID]
	for i := range list {
		if preferID != nil && list[i].ID == *preferID {
			return list[i], nil
		}
	}
	return SpecialistInfo{}, Errorf(ErrorCodeSpecialistDenied, "specialist not found")
}

func (c *testBudgetCatalog) Lookup(agentID string) (SpecialistInfo, bool) {
	for _, list := range c.specialists {
		for i := range list {
			if list[i].ID == agentID {
				return list[i], true
			}
		}
	}
	return SpecialistInfo{}, false
}

func (c *testBudgetCatalog) EffectiveDelegatedTools(parentAgentID, targetAgentID string) ([]string, bool) {
	tools, ok := c.allowed[parentAgentID+"->"+targetAgentID]
	return tools, ok
}

func TestStaffConfigBudgetValidation(t *testing.T) {
	cfg := Default()
	cfg.Enabled = true
	if cfg.DefaultBudgetTokens != 400000 || cfg.MinBudgetTokensFloor != 32000 || cfg.DefaultToolCalls != 200 {
		t.Fatalf("defaults = (%d, %d, %d), want (400000, 32000, 200)", cfg.DefaultBudgetTokens, cfg.MinBudgetTokensFloor, cfg.DefaultToolCalls)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate default: %v", err)
	}

	bad := *cfg
	bad.DefaultBudgetTokens = 64000
	bad.MinBudgetTokensFloor = 80000
	if err := bad.Validate(); err == nil {
		t.Fatalf("expected validation error when floor > default")
	}
}

func TestStaffDelegateDefaultsToBackgroundAndResolvesBudgetFloor(t *testing.T) {
	ctx := t.Context()
	db := openStaffTestDB(t)
	seedStaffTestSession(ctx, t, db, "main/app/s1")

	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	catalog := &testBudgetCatalog{
		specialists: map[string][]SpecialistInfo{
			"main": {
				{ID: "researcher", Name: "Researcher", RoutingTags: []string{"research"}, Tools: []string{"web_search"}},
				{ID: "coder", Name: "Coder", RoutingTags: []string{"code"}, Tools: []string{"bash"}, DefaultBudgetTokens: 128000},
			},
		},
		allowed: map[string][]string{
			"main->researcher": {"web_search"},
			"main->coder":      {"bash"},
		},
	}
	backend := newFakeBackend(db, t)
	cfg := Default()
	cfg.Enabled = true
	svc, err := NewService(&ServiceDeps{
		Config:        cfg,
		Catalog:       catalog,
		Backend:       backend,
		Store:         store,
		ToolInspector: newFakeToolInspector(),
		Now:           func() time.Time { return time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ops := NewOperations(svc, nil)
	var delegateHandler operation.Handler
	for _, b := range ops.Bindings() {
		if b.ID == operationDelegate {
			delegateHandler = b.Handle
		}
	}

	res, err := delegateHandler(ctx, &operation.Call{
		Input: json.RawMessage(`{"agent_id":"researcher","task":"investigate API latency"}`),
		Caller: operation.Caller{
			Surface:     operation.SurfaceAgent,
			Class:       principal.ClassOwner,
			PrincipalID: principal.OwnerID,
			AgentID:     "main",
			SessionID:   "main/app/s1",
			TurnID:      "turn-1",
		},
	})
	if err != nil {
		t.Fatalf("delegate (omitted background): %v", err)
	}
	var out DelegateResponse
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(out.Delegations) != 1 || !out.Delegations[0].Background || out.Delegations[0].BudgetTokens != 400000 {
		t.Fatalf("omitted background delegation = %+v, want Background=true BudgetTokens=400000", out.Delegations)
	}
	if len(backend.spawnRequests) != 1 || !backend.spawnRequests[0].SuppressCompletionWakeup {
		t.Fatalf("spawnRequests[0] = %+v, want SuppressCompletionWakeup=true for group child", backend.spawnRequests[0])
	}

	_, err = svc.Delegate(ctx, &DelegateRequest{
		PrincipalClass:     principal.ClassOwner,
		OwnerID:            principal.OwnerID,
		CoordinatorAgentID: "main",
		ParentSessionID:    "main/app/s1",
		ParentOrigin:       turn.OriginApp,
		Background:         true,
		Tasks: []DelegationTaskSpec{
			{AgentID: "coder", Task: "implement feature", Access: TaskAccessWrite},
			{AgentID: "researcher", Task: "low explicit budget", BudgetTokens: 5000},
		},
	})
	if err != nil {
		t.Fatalf("Delegate persona & floor: %v", err)
	}
	var coderBudget, researcherBudget int64
	for _, req := range backend.spawnRequests[1:] {
		switch req.TargetAgentID {
		case "coder":
			coderBudget = req.BudgetTokens
		case "researcher":
			researcherBudget = req.BudgetTokens
		}
	}
	if coderBudget != 128000 {
		t.Fatalf("coder budget = %d, want persona default 128000", coderBudget)
	}
	if researcherBudget != 32000 {
		t.Fatalf("researcher low explicit budget = %d, want clamped floor 32000", researcherBudget)
	}
}

func TestStaffDelegateExplicitSyncWakeupDepthAndParentBudgetCap(t *testing.T) {
	ctx := t.Context()
	db := openStaffTestDB(t)
	seedStaffTestSession(ctx, t, db, "main/app/s-sync")
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	catalog := &testBudgetCatalog{
		specialists: map[string][]SpecialistInfo{
			"main": {
				{ID: "researcher", Name: "Researcher", RoutingTags: []string{"research"}, Tools: []string{"web_search"}},
			},
		},
		allowed: map[string][]string{"main->researcher": {"web_search"}},
	}
	backend := newFakeBackend(db, t)
	backend.onSpawn = func(rec DelegationRecord) {
		backend.settle(rec.ChildID, "succeeded", "sync result", 120, 10, false)
	}
	cfg := Default()
	cfg.Enabled = true
	svc, err := NewService(&ServiceDeps{
		Config:        cfg,
		Catalog:       catalog,
		Backend:       backend,
		Store:         store,
		ToolInspector: newFakeToolInspector(),
		Now:           func() time.Time { return time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ops := NewOperations(svc, nil)
	var delegateHandler operation.Handler
	for _, b := range ops.Bindings() {
		if b.ID == operationDelegate {
			delegateHandler = b.Handle
		}
	}

	res, err := delegateHandler(ctx, &operation.Call{
		Input: json.RawMessage(`{"agent_id":"researcher","task":"sync lookup","background":false}`),
		Caller: operation.Caller{
			Surface:         operation.SurfaceAgent,
			Class:           principal.ClassOwner,
			PrincipalID:     principal.OwnerID,
			AgentID:         "main",
			SessionID:       "main/app/s-sync",
			TurnID:          "turn-1",
			BudgetMaxTokens: 10000,
		},
	})
	if err != nil {
		t.Fatalf("explicit background:false delegate: %v", err)
	}
	var out DelegateResponse
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.CompletedCount != 1 || len(out.Delegations) != 1 || out.Delegations[0].Output != "sync result" {
		t.Fatalf("sync delegate response = %+v, want CompletedCount=1", out)
	}
	if len(backend.spawnRequests) != 1 || !backend.spawnRequests[0].SuppressCompletionWakeup {
		t.Fatalf("sync spawn SuppressCompletionWakeup = false, want true")
	}
	if backend.spawnRequests[0].BudgetTokens != 10000 {
		t.Fatalf("BudgetTokens = %d, want clamped to ParentBudgetTokens=10000", backend.spawnRequests[0].BudgetTokens)
	}

	_, err = svc.Delegate(ctx, &DelegateRequest{
		PrincipalClass:     principal.ClassOwner,
		OwnerID:            principal.OwnerID,
		CoordinatorAgentID: "main",
		ParentSessionID:    "main/app/s-sync",
		ParentOrigin:       turn.OriginApp,
		ParentWakeupDepth:  maxStaffWakeupDepth,
		Background:         true,
		Tasks:              []DelegationTaskSpec{{AgentID: "researcher", Task: "too deep"}},
	})
	if err == nil {
		t.Fatal("expected wakeup-depth ceiling error for background delegation")
	}
}
