package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"slices"
	"testing"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

type goalTestObserver struct {
	calls []goalCompletionCall
	err   error
}

type goalCompletionCall struct {
	runID     string
	goalID    string
	status    string
	summary   string
	errorCode string
	tainted   bool
}

func (o *goalTestObserver) OnWorkflowCompleted(_ context.Context, run *RunSummary, summaryText, errorCode string, tainted bool) error {
	o.calls = append(o.calls, goalCompletionCall{
		runID:     run.ID,
		goalID:    run.Origin.GoalID,
		status:    run.Status,
		summary:   summaryText,
		errorCode: errorCode,
		tainted:   tainted,
	})
	return o.err
}

type goalTestAppender struct {
	calls int
}

func (a *goalTestAppender) AppendSessionText(context.Context, string, string, string, string, time.Time) error {
	a.calls++
	return nil
}

type goalTestDeliverer struct {
	calls int
}

func (d *goalTestDeliverer) DeliverReply(context.Context, *ReplyTarget, string) error {
	d.calls++
	return nil
}

type goalTestTurns struct {
	seen []*turn.TurnRequest
	err  error
}

func (g *goalTestTurns) Execute(_ context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	return func(yield func(turn.Event, error) bool) {
		g.seen = append(g.seen, req)
		if g.err != nil {
			yield(turn.Event{}, g.err)
			return
		}
		yieldEvent(yield, llm.RoleModel, "main", 42, llm.NewPartFromText("done"))
	}
}

type goalTestBroker struct {
	defs     map[string]tools.Definition
	executed []*toolbroker.ToolRequest
	domains  [][]string
}

func (b *goalTestBroker) Definition(name, _ string) (tools.Definition, bool) {
	d, ok := b.defs[name]
	return d, ok
}

func (b *goalTestBroker) Execute(ctx context.Context, req *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
	b.executed = append(b.executed, req)
	b.domains = append(b.domains, turn.AllowedDomainsFrom(ctx))
	return toolbroker.ToolResult{Output: json.RawMessage(`{"ok":true}`)}, nil
}

func (b *goalTestBroker) ExactCallText(string, json.RawMessage) (string, error) {
	return "call", nil
}

func (b *goalTestBroker) GrantUntil(_ context.Context, _ *toolbroker.ToolRequest, _ time.Time) (approval.ApprovalGrant, error) {
	return approval.ApprovalGrant{GrantID: "grant-1"}, nil
}

func (b *goalTestBroker) StandingApprovalAllowed(context.Context, *toolbroker.ToolRequest) (bool, error) {
	return false, nil
}

func goalTestRegistry(t *testing.T, toolNames []string) *auraagent.Registry {
	t.Helper()
	known := []string{"read_file", "list_dir", "web_search", "web_fetch", "email_send", "delete_all"}
	if len(toolNames) == 0 {
		toolNames = []string{"read_file"}
	}
	overrides := []auraagent.Persona{{
		ID:           "main",
		Description:  "Main persona",
		Instructions: "Help.",
		Audience:     auraagent.AudienceOwner,
		Tools:        toolNames,
	}}
	reg, err := auraagent.Build(overrides, known, ceilingTestCatalog(), []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("auraagent.Build: %v", err)
	}
	return reg
}

func TestGoalApprovalSchemaChecksAndPersonaPinsImmutability(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), Schema())
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO workflow_definition (id, version, goal, source, spec_json, spec_sha256, created_at) VALUES ('gdef', 1, 'Goal', 'generated', '{}', 'abc', ?)`,
		now,
	); err != nil {
		t.Fatalf("insert definition: %v", err)
	}
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO workflow_approval (definition_id, definition_version, spec_sha256, kind, approver_id, approved_at) VALUES ('gdef', 1, 'abc', 'goal', 'local-owner', ?)`,
		now,
	); err == nil {
		t.Fatal("expected goal approval without goal_id to fail CHECK constraint")
	}
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO workflow_approval (definition_id, definition_version, spec_sha256, kind, approver_id, goal_id, approved_at) VALUES ('gdef', 1, 'abc', 'installed', 'local-owner', 'goal_1', ?)`,
		now,
	); err == nil {
		t.Fatal("expected non-goal approval with goal_id to fail CHECK constraint")
	}
	if _, err := db.ExecContext(t.Context(),
		`INSERT INTO workflow_approval (definition_id, definition_version, spec_sha256, kind, approver_id, goal_id, persona_pins, approved_at) VALUES ('gdef', 1, 'abc', 'goal', 'local-owner', 'goal_1', '{}', ?)`,
		now,
	); err != nil {
		t.Fatalf("insert valid goal approval: %v", err)
	}
	if _, err := db.ExecContext(t.Context(),
		`UPDATE workflow_approval SET persona_pins = '{"main":{"soul_sha256":"x","model_route":""}}' WHERE definition_id = 'gdef'`,
	); err == nil {
		t.Fatal("expected persona_pins immutability trigger to survive Step 62 rebuild")
	}
}

func TestStartGoalRunIdempotentAndPropagatesBudgetAndConstraints(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), Schema())
	turnStore := turnstore.NewTurnStore(db)
	store, err := NewStore(db, turnStore)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	fake := durabletest.NewFake()
	turns := &goalTestTurns{}
	toolNames := []string{"web_fetch", "web_search"}
	registry := goalTestRegistry(t, toolNames)
	broker := &goalTestBroker{
		defs: map[string]tools.Definition{
			"web_fetch":  {Name: "web_fetch", Risk: tools.RiskRead},
			"web_search": {Name: "web_search", Risk: tools.RiskRead},
		},
	}
	validation := &ValidationDeps{
		KnownTools: toolNames,
		Agents:     registry,
		StepAllowed: func(string, principal.Class, string) (bool, bool) {
			return true, true
		},
	}
	agentRunner, err := NewAgentTurnRunner(&AgentTurnRunnerDeps{
		Turns:      turns,
		Events:     turnstore.NewEventStore(db),
		Sessions:   turnstore.NewSessionService(db),
		Tools:      broker,
		Runs:       store,
		Validation: validation,
	})
	if err != nil {
		t.Fatalf("NewAgentTurnRunner: %v", err)
	}
	interpreter, err := NewInterpreter(store, fake, &Options{
		Driver:     DriverSerial,
		AgentSteps: agentRunner,
	})
	if err != nil {
		t.Fatalf("NewInterpreter: %v", err)
	}
	interpreter.setDeps(validation)

	mainID := "main"
	spec := &Spec{
		Goal: "Track vendor quotes",
		Steps: []StepSpec{{
			ID: "analyze",
			Executor: ExecutorSpec{
				Kind:    KindAgent,
				AgentID: &mainID,
				Prompt:  "Compare quotes.",
				Tools:   []string{"web_fetch", "web_search"},
			},
			Timeout: time.Minute,
		}},
	}
	constraints := &turn.ToolRestriction{
		Allowed:           []string{"web_fetch"},
		AllowedDomains:    []string{"vendor.example"},
		AllowedRecipients: []string{"ops@example.com"},
		DenyDestructive:   true,
		DenyTrustGrant:    true,
	}
	startReq := &GoalRunStart{
		GoalID:          "goal_01",
		PlanRevision:    1,
		SlotName:        "research",
		DurableKey:      "goal:goal_01:rev:1:slot:research",
		Spec:            spec,
		AgentID:         "main",
		Tainted:         true,
		ToolConstraints: constraints,
	}
	run1, err := interpreter.StartGoalRun(ctx, startReq)
	if err != nil {
		t.Fatalf("StartGoalRun: %v", err)
	}
	run2, err := interpreter.StartGoalRun(ctx, startReq)
	if err != nil {
		t.Fatalf("StartGoalRun idempotent retry: %v", err)
	}
	if run1.ID != run2.ID {
		t.Fatalf("idempotent retry returned %s, want %s", run2.ID, run1.ID)
	}
	conflictReq := *startReq
	conflictReq.GoalID = "goal_other"
	if _, err := interpreter.StartGoalRun(ctx, &conflictReq); !fault.HasCode(err, ErrorCodeApprovalConflict) {
		t.Fatalf("conflicting goal durable key err = %v, want %s", err, ErrorCodeApprovalConflict)
	}

	loaded, err := store.Run(ctx, run1.ID)
	if err != nil {
		t.Fatalf("store.Run: %v", err)
	}
	if loaded.Origin.GoalID != "goal_01" || loaded.Origin.BudgetPool != usage.PoolProactive || loaded.Origin.BudgetScopeKey != "goal:goal_01" {
		t.Fatalf("loaded goal origin = %+v", loaded.Origin)
	}
	if loaded.Origin.SessionID != "" {
		t.Fatalf("expected empty session id, got %q", loaded.Origin.SessionID)
	}
	if loaded.Origin.ToolConstraints == nil || !slices.Equal(loaded.Origin.ToolConstraints.Allowed, []string{"web_fetch"}) {
		t.Fatalf("loaded ToolConstraints = %+v", loaded.Origin.ToolConstraints)
	}

	approvalRec, err := store.Approval(ctx, loaded.DefinitionID, loaded.DefinitionVersion)
	if err != nil {
		t.Fatalf("store.Approval: %v", err)
	}
	if approvalRec.Kind != ApprovalGoal || approvalRec.GoalID != "goal_01" {
		t.Fatalf("approval = %+v, want kind=goal goal_id=goal_01", approvalRec)
	}

	waitForRunStatus(t, store, run1.ID, RunSucceeded, 5*time.Second)
	if len(turns.seen) != 1 {
		t.Fatalf("agent turns = %d, want 1", len(turns.seen))
	}
	gotTurn := turns.seen[0]
	if gotTurn.BudgetPool != usage.PoolProactive || gotTurn.BudgetScopeKey != "goal:goal_01" {
		t.Fatalf("turn budget = pool:%q scope:%q", gotTurn.BudgetPool, gotTurn.BudgetScopeKey)
	}
	if gotTurn.ToolRestriction == nil || !slices.Equal(gotTurn.ToolRestriction.Allowed, []string{"web_fetch"}) || !gotTurn.ToolRestriction.DenyDestructive || !gotTurn.ToolRestriction.DenyTrustGrant {
		t.Fatalf("turn ToolRestriction = %+v", gotTurn.ToolRestriction)
	}
}

func TestGoalRunScopeAndPoolBudgetFailureNonRetryableAndPersisted(t *testing.T) {
	cases := []struct {
		name     string
		turnErr  error
		wantCode ErrorCode
	}{
		{
			name:     "scope budget",
			turnErr:  fault.New(usage.ErrorCodeScopeBudgetExceeded, "scope exhausted"),
			wantCode: ErrorCodeScopeBudgetExhausted,
		},
		{
			name:     "pool budget",
			turnErr:  fault.New(usage.ErrorCodePoolBudgetExceeded, "pool exhausted"),
			wantCode: ErrorCodePoolBudgetExhausted,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			db := sqlitetest.OpenMigrated(t, turnstore.Schema(), Schema())
			store, err := NewStore(db, turnstore.NewTurnStore(db))
			if err != nil {
				t.Fatal(err)
			}
			fake := durabletest.NewFake()
			turns := &goalTestTurns{err: tc.turnErr}
			registry := goalTestRegistry(t, nil)
			broker := &goalTestBroker{defs: map[string]tools.Definition{}}
			validation := &ValidationDeps{Agents: registry}
			agentRunner, err := NewAgentTurnRunner(&AgentTurnRunnerDeps{
				Turns:      turns,
				Events:     turnstore.NewEventStore(db),
				Sessions:   turnstore.NewSessionService(db),
				Tools:      broker,
				Runs:       store,
				Validation: validation,
			})
			if err != nil {
				t.Fatal(err)
			}
			interpreter, err := NewInterpreter(store, fake, &Options{Driver: DriverSerial, AgentSteps: agentRunner})
			if err != nil {
				t.Fatal(err)
			}
			interpreter.setDeps(validation)
			mainID := "main"
			run, err := interpreter.StartGoalRun(ctx, &GoalRunStart{
				GoalID:       "goal_budget",
				PlanRevision: 1,
				SlotName:     "main",
				DurableKey:   "goal:goal_budget:rev:1:slot:main",
				AgentID:      "main",
				Spec: &Spec{
					Goal: "Budget test",
					Steps: []StepSpec{{
						ID:       "think",
						Executor: ExecutorSpec{Kind: KindAgent, AgentID: &mainID, Prompt: "Think."},
						Timeout:  time.Minute,
						Retry:    RetryPolicy{Attempts: 3, Backoff: time.Millisecond},
					}},
				},
			})
			if err != nil {
				t.Fatalf("StartGoalRun: %v", err)
			}
			waitForRunStatus(t, store, run.ID, RunFailed, 5*time.Second)
			if len(turns.seen) != 1 {
				t.Fatalf("expected non-retryable budget failure to invoke turn once, got %d", len(turns.seen))
			}
			loaded, err := store.Run(ctx, run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if loaded.ErrorCode != string(tc.wantCode) {
				t.Fatalf("workflow_run.error_code = %q, want %q", loaded.ErrorCode, tc.wantCode)
			}
		})
	}
}

func TestToolStepRunnerEnforcesGoalEnvelopeAndAttachesTaintedGrant(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), Schema())
	turnStore := turnstore.NewTurnStore(db)
	store, err := NewStore(db, turnStore)
	if err != nil {
		t.Fatal(err)
	}
	registry := goalTestRegistry(t, []string{"web_fetch", "email_send", "delete_all"})
	broker := &goalTestBroker{
		defs: map[string]tools.Definition{
			"web_fetch":  {Name: "web_fetch", Risk: tools.RiskRead},
			"email_send": {Name: "email_send", Risk: tools.RiskChange},
			"delete_all": {Name: "delete_all", Risk: tools.RiskDestructive},
		},
	}
	runner, err := NewToolStepRunner(&ToolStepRunnerDeps{
		Broker:   broker,
		Registry: registry,
		Sessions: turnstore.NewSessionService(db),
		Runs:     store,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	runID := "run-goal-tool"
	if err := turnStore.CreateSession(ctx, &turn.Session{
		ID: RunSessionID(runID), OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	baseCall := StepCall{
		RunID:             runID,
		StepID:            "fetch",
		Attempt:           0,
		DefinitionID:      "goal_g1_r1_s1",
		DefinitionVersion: 1,
		DefinitionDigest:  "digest-1",
		Approval: Approval{
			DefinitionID:      "goal_g1_r1_s1",
			DefinitionVersion: 1,
			Digest:            "digest-1",
			Kind:              ApprovalGoal,
			GoalID:            "g1",
			Tainted:           true,
		},
		Origin: RunOrigin{
			PrincipalID:    principal.OwnerID,
			PrincipalClass: string(principal.ClassOwner),
			AgentID:        "main",
			Tainted:        true,
			GoalID:         "g1",
			BudgetPool:     usage.PoolProactive,
			BudgetScopeKey: "goal:g1",
			ToolConstraints: &turn.ToolRestriction{
				Allowed:           []string{"web_fetch", "email_send", "delete_all"},
				AllowedDomains:    []string{"docs.example.com"},
				AllowedRecipients: []string{"alice@example.com"},
				DenyDestructive:   true,
				DenyTrustGrant:    true,
			},
		},
	}
	stepCtx, cancel := context.WithTimeout(WithStepCall(ctx, &baseCall), time.Minute)
	defer cancel()

	if _, err := runner.Invoke(stepCtx, "delete_all", json.RawMessage(`{"target":"all"}`)); !fault.HasCode(err, ErrorCodeCapabilityExceeded) {
		t.Fatalf("destructive tool err = %v, want %s", err, ErrorCodeCapabilityExceeded)
	}
	if _, err := runner.Invoke(stepCtx, "email_send", json.RawMessage(`{"to":"Mallory <mallory@evil.test>"}`)); !fault.HasCode(err, ErrorCodeCapabilityExceeded) {
		t.Fatalf("disallowed recipient err = %v, want %s", err, ErrorCodeCapabilityExceeded)
	}
	if _, err := runner.Invoke(stepCtx, "web_fetch", json.RawMessage(`{"url":"https://evil.test/x"}`)); !fault.HasCode(err, ErrorCodeCapabilityExceeded) {
		t.Fatalf("disallowed domain err = %v, want %s", err, ErrorCodeCapabilityExceeded)
	}
	if _, err := runner.Invoke(stepCtx, "web_fetch", json.RawMessage(`{"url":"https://docs.example.com/guide"}`)); err != nil {
		t.Fatalf("allowed tainted goal tool step failed: %v", err)
	}
	if len(broker.executed) != 1 || broker.executed[0].Approval == nil {
		t.Fatalf("expected tainted goal tool step inside envelope to attach approval grant, got %+v", broker.executed)
	}
	if !slices.Equal(broker.domains[0], []string{"docs.example.com"}) {
		t.Fatalf("allowed domains in ctx = %v, want [docs.example.com]", broker.domains[0])
	}
}

func TestCompletionNotifierGoalObserverAndSuppression(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), Schema())
	store, err := NewStore(db, turnstore.NewTurnStore(db))
	if err != nil {
		t.Fatal(err)
	}
	registry := goalTestRegistry(t, nil)
	spec := &Spec{
		ID:      "goal_g1_r1_main",
		Goal:    "Check prices",
		Version: 1,
		Source:  SourceGenerated,
		Steps:   []StepSpec{{ID: "s1", Executor: ExecutorSpec{Kind: KindTool, ToolID: ptrString("web_fetch")}, Timeout: time.Minute}},
	}
	if err := store.SaveDefinition(ctx, spec); err != nil {
		t.Fatal(err)
	}
	run, err := store.createRun(ctx, &runCreate{
		Spec:       spec,
		Input:      &RunInput{},
		DurableKey: "goal:g1:rev:1:slot:main",
		Origin: &RunOrigin{
			PrincipalID:    principal.OwnerID,
			PrincipalClass: string(principal.ClassOwner),
			AgentID:        "main",
			GoalID:         "g1",
			BudgetPool:     usage.PoolProactive,
			BudgetScopeKey: "goal:g1",
			Reply:          ReplyTarget{Channel: "discord", Account: "bot", ChannelID: "123"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetRunFailure(ctx, run.ID, string(ErrorCodeScopeBudgetExhausted)); err != nil {
		t.Fatal(err)
	}

	appender := &goalTestAppender{}
	deliverer := &goalTestDeliverer{}
	observer := &goalTestObserver{err: errors.New("transient failure")}
	notifier, err := NewCompletionNotifier(&CompletionNotifierDeps{
		Runs:     store,
		Registry: registry,
		Appender: appender,
		Deliver:  deliverer,
	})
	if err != nil {
		t.Fatal(err)
	}
	notifier.BindObserver(observer)

	notifier.Sweep(ctx)
	if len(observer.calls) != 1 || observer.calls[0].errorCode != string(ErrorCodeScopeBudgetExhausted) {
		t.Fatalf("first observer calls = %+v", observer.calls)
	}
	if appender.calls != 0 || deliverer.calls != 0 {
		t.Fatalf("expected zero session appends and zero raw chat deliveries for empty-session goal run, got appender=%d deliverer=%d", appender.calls, deliverer.calls)
	}

	observer.err = nil
	notifier.Sweep(ctx)
	if len(observer.calls) != 2 {
		t.Fatalf("expected retry sweep after ReleaseCompletion, got %d calls", len(observer.calls))
	}
	notifier.Sweep(ctx)
	if len(observer.calls) != 2 {
		t.Fatalf("expected claimed completion not to redeliver, got %d calls", len(observer.calls))
	}
}

func ptrString(s string) *string { return &s }
