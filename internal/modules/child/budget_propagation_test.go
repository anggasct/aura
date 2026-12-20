package child

import (
	"context"
	"encoding/json"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"slices"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	aurausage "github.com/anggasct/aura/internal/platform/usage"
)

type captureChildTurnExecutor struct {
	seen []*turn.TurnRequest
}

func (c *captureChildTurnExecutor) Execute(_ context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	return func(yield func(turn.Event, error) bool) {
		c.seen = append(c.seen, req)
		payload, err := json.Marshal(map[string]any{
			"content": &llm.Content{
				Role:  llm.RoleModel,
				Parts: []*llm.Part{llm.NewPartFromText("child complete")},
			},
		})
		if err != nil {
			yield(turn.Event{}, err)
			return
		}
		yield(turn.Event{
			Kind:          turnstore.EventKindMessage,
			SchemaVersion: 1,
			Author:        "main",
			Payload:       payload,
		}, nil)
	}
}

func TestChildBudgetAndToolRestrictionSurviveDurableBoundary(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), Schema())
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	sessions := turnstore.NewSessionService(db)
	turnsStore := turnstore.NewTurnStore(db)
	now := time.Now().UTC()
	if err := turnsStore.CreateSession(ctx, &turn.Session{
		ID: "parent-sess", OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	reg, err := NewStoreRegistry(store, sessions)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(reg)
	if err != nil {
		t.Fatal(err)
	}
	capture := &captureChildTurnExecutor{}
	runner, err := NewSessionRunner(&SessionRunnerDeps{
		Store:    store,
		Sessions: sessions,
		Events:   turnstore.NewEventStore(db),
		Turns:    capture,
	})
	if err != nil {
		t.Fatal(err)
	}
	runs, err := NewStoreHandlerRuns(store)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(&HandlerDeps{Runs: runs, Exec: runner})
	if err != nil {
		t.Fatal(err)
	}
	fake := durabletest.NewFake()
	fake.RegisterHandler(HandlerName, func(workerCtx context.Context, inv durable.Invocation) error {
		return handler.HandleDurable(context.WithoutCancel(workerCtx), inv, func() time.Time { return now })
	})
	launcher, err := AdaptRuntime(fake)
	if err != nil {
		t.Fatal(err)
	}
	starter, err := NewStarter(svc, launcher, nil)
	if err != nil {
		t.Fatal(err)
	}

	spawn, created, err := starter.StartChild(ctx, &Spec{
		ID:               "ch-budget-1",
		IdempotencyKey:   "idem-budget-1",
		ParentSessionID:  "parent-sess",
		ParentTurnID:     "turn-1",
		ParentInvocation: "inv-1",
		OwnerID:          principal.OwnerID,
		ChildSessionID:   "child:ch-budget-1",
		ParentGrants:     []Grant{{Capability: "web_fetch"}},
		RequestedGrants:  []Grant{{Capability: "web_fetch"}},
		Task:             "fetch approved docs",
		AgentID:          "main",
		Budget: Budget{
			MaxTokens:         10000,
			MaxTools:          4,
			Timeout:           time.Minute,
			BudgetPool:        aurausage.PoolProactive,
			BudgetScopeKey:    "goal:g-child",
			AllowedRecipients: []string{"ops@example.com"},
			AllowedDomains:    []string{"docs.example.com"},
			DenyDestructive:   true,
			DenyTrustGrant:    true,
			ExecutionTarget: &turn.ExecutionTarget{
				ProjectID:      "proj_child_target",
				Mode:           turn.ExecutionTargetModeNode,
				DeviceID:       "dev-laptop-9",
				WorkspaceAlias: "repo",
			},
		},
	}, now)
	if err != nil || !created {
		t.Fatalf("StartChild = %+v, %v, %v", spawn, created, err)
	}

	var finalState string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		run, found, getErr := store.GetRun(ctx, spawn.ID)
		if getErr == nil && found && isTerminalState(run.State) {
			finalState = run.State
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if len(capture.seen) != 1 {
		t.Fatalf("child turns executed = %d (final state=%q), want 1", len(capture.seen), finalState)
	}
	got := capture.seen[0]
	if got.BudgetPool != aurausage.PoolProactive || got.BudgetScopeKey != "goal:g-child" {
		t.Fatalf("child turn budget = pool:%q scope:%q, want proactive/goal:g-child", got.BudgetPool, got.BudgetScopeKey)
	}
	if got.ToolRestriction == nil ||
		!slices.Equal(got.ToolRestriction.AllowedDomains, []string{"docs.example.com"}) ||
		!slices.Equal(got.ToolRestriction.AllowedRecipients, []string{"ops@example.com"}) ||
		!got.ToolRestriction.DenyDestructive ||
		!got.ToolRestriction.DenyTrustGrant {
		t.Fatalf("child turn ToolRestriction = %+v", got.ToolRestriction)
	}
	if got.ExecutionTarget == nil || got.ExecutionTarget.ProjectID != "proj_child_target" || got.ExecutionTarget.DeviceID != "" || got.ExecutionTarget.Mode != "" {
		t.Fatalf("child turn ExecutionTarget = %+v, want only project_id=proj_child_target across durable JSON", got.ExecutionTarget)
	}
	if got.Delegation == nil || got.Delegation.ExecutionTarget == nil || got.Delegation.ExecutionTarget.ProjectID != "proj_child_target" || got.Delegation.ExecutionTarget.DeviceID != "" {
		t.Fatalf("child turn Delegation.ExecutionTarget = %+v, want project_id=proj_child_target with server-only fields stripped", got.Delegation)
	}
}
