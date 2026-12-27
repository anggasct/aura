package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/modules/goals"
	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/modules/workflow"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

type staticProactiveSource struct {
	name string
	obs  []proactive.Observation
}

func (s *staticProactiveSource) Name() string { return s.name }

func (s *staticProactiveSource) Observe(context.Context, time.Time) ([]proactive.Observation, error) {
	return s.obs, nil
}

func TestGoalsConfigDestinationAliasValidation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	yamlBody := `version: 1
goals:
  enabled: true
  destination_alias: missing_alias
`
	if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := appconfig.Load(cfgPath); err == nil {
		t.Fatal("expected goals.destination_alias referencing unknown broadcast destination to fail config load")
	}
}

func TestGoalsAppIntegrationProactiveHandoffBriefAndWorkflowCompletion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(now)

	cfg := appconfig.Default()
	cfg.Proactive.Enabled = false
	cfg.Goals.Enabled = true
	cfg.Broadcast.QuietHours.Enabled = false
	cfg.Broadcast.Destinations = map[string]string{"me": "telegram:owner"}
	cfg.Broadcast.OwnerDestination = "me"

	broadcastStore, err := broadcast.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	broadcaster, err := broadcast.NewBroadcaster(
		broadcast.Policy{
			Destinations:   cfg.Broadcast.Destinations,
			Quiet:          broadcast.QuietConfig{Enabled: false, Location: time.UTC},
			MaxDigestItems: cfg.Broadcast.MaxDigestItems,
			MaxDigestBytes: cfg.Broadcast.MaxDigestBytes,
		},
		fixedBroadcastChannels{"telegram": true},
		broadcastStore,
		nil,
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	prices := usage.NewPriceRegistry()
	usageDefaults := usage.Default()
	ledger, err := usage.NewTurnLedger(&usageDefaults, nil, db, prices, nil)
	if err != nil {
		t.Fatal(err)
	}

	emailSource := &staticProactiveSource{
		name: proactive.SourceEmail,
		obs: []proactive.Observation{{
			Source:     proactive.SourceEmail,
			ExternalID: "vendor-pricing",
			Category:   "price_drop",
			StateKey:   "price:99",
			Priority:   proactive.PriorityWarning,
			Title:      "Vendor dropped price to $99",
			Summary:    "Price is now below $100",
			OccurredAt: now,
			Untrusted:  true,
		}},
	}
	proactiveMod, err := proactive.New(&proactive.ModuleDeps{
		Config:           cfg.Proactive,
		DB:               db,
		Notifier:         &proactiveNotifier{broadcaster: broadcaster},
		OwnerDestination: &proactiveOwnerDest{cfg: &cfg.Broadcast},
		Budget:           ledger,
		Sources:          []proactive.Source{emailSource},
		Now:              clock.Now,
		Logger:           slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}

	wfStore, err := workflow.NewStore(db, turnstore.NewTurnStore(db))
	if err != nil {
		t.Fatal(err)
	}
	goalsMod, err := buildGoalsModule(ctx, &goalsModuleWiring{
		cfg:          &cfg,
		db:           db,
		workflowPort: &lateGoalWorkflowPort{store: wfStore},
		proactiveSvc: proactiveMod.Service(),
		broadcaster:  broadcaster,
		ledger:       ledger,
		now:          clock.Now,
		logger:       slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}

	sourceAdapter := &goalsProactiveSource{service: goalsMod.Service()}
	proactiveMod.RegisterSource(sourceAdapter)

	caller := &goals.Caller{
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		SessionID:      "sess-e2e",
	}
	g, err := goalsMod.Service().CreateGoal(ctx, caller, &goals.CreateGoalInput{
		Title:    "Track vendor discount",
		Intent:   "Watch vendor pricing page and alert when price drops below $100.",
		Deadline: now.Add(30 * 24 * time.Hour).Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := goalsMod.Service().PlanGoal(ctx, caller, &goals.PlanGoalInput{
		GoalID:  g.ID,
		Summary: "Arm web price watcher",
		Watchers: []goals.WatcherSpec{{
			Key:           "price_drop",
			Name:          "Price below $100",
			Kind:          "conditional",
			Source:        proactive.SourceEmail,
			ConditionJSON: json.RawMessage(`{"predicates":[{"field":"category","op":"eq","value":"price_drop"}]}`),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := goalsMod.Service().ApproveGoal(ctx, caller, g.ID, 1, plan.Plan.PlanDigest); err != nil {
		t.Fatal(err)
	}

	out, err := goalsMod.Reconciler().RunCheck(ctx, g.ID, true)
	if err != nil {
		t.Fatalf("RunCheck with proactive.enabled=false: %v", err)
	}
	if out.EvaluatedTriggers != 1 || out.ProcessedHandoffs != 1 {
		t.Fatalf("expected goal watcher to evaluate and handoff even with proactive.enabled=false: %+v", out)
	}
	detail, err := goalsMod.Service().GetGoal(ctx, caller, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !detail.Goal.TaintedExternal {
		t.Fatal("expected untrusted web handoff to monotonically taint goal")
	}

	briefObs, err := sourceAdapter.Observe(ctx, now.Add(-time.Hour))
	if err != nil || len(briefObs) != 1 || briefObs[0].Source != proactive.SourceGoals {
		t.Fatalf("SourceGoals brief observations = %+v, %v", briefObs, err)
	}

	if err := goalsMod.Store().UpsertGoalRun(ctx, &goals.GoalRun{
		ID:            "grn_e2e_1",
		GoalID:        g.ID,
		PlanRevision:  1,
		SlotName:      "budget_test",
		DurableKey:    "goal:" + g.ID + ":rev:1:slot:budget_test",
		WorkflowRunID: "wf_run_e2e_1",
		Status:        goals.RunRunning,
		CreatedAt:     now,
		UpdatedAt:     now,
	}); err != nil {
		t.Fatal(err)
	}
	observer := &goalsWorkflowCompletionAdapter{reconciler: goalsMod.Reconciler()}
	if err := observer.OnWorkflowCompleted(ctx, &workflow.RunSummary{
		ID:     "wf_run_e2e_1",
		Status: "failed",
	}, "budget cap hit", string(workflow.ErrorCodeScopeBudgetExhausted), false); err != nil {
		t.Fatalf("OnWorkflowCompleted: %v", err)
	}
	afterBudget, err := goalsMod.Service().GetGoal(ctx, caller, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterBudget.Goal.Status != goals.StatusPausedBudget {
		t.Fatalf("goal status after workflow_scope_budget_exhausted = %q, want %q", afterBudget.Goal.Status, goals.StatusPausedBudget)
	}
}

type staticHealthChecker struct {
	findings []health.Finding
}

func (c staticHealthChecker) Check(context.Context) []health.Finding {
	return c.findings
}

func TestBuildGoalModelResolverAgainstRealRegistry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	cfg := appconfig.Default()
	cfg.Models.Definitions = map[string]model.Definition{
		"primary": {
			Protocol: model.ProtocolOpenAIChatCompat,
			Model:    "gpt-4o-mini",
			BaseURL:  "http://127.0.0.1:11434/v1",
		},
	}
	reg, err := model.NewRegistry(ctx, &model.RegistryOptions{
		Logger: slog.New(slog.DiscardHandler),
		Models: cfg.Models,
		Routes: cfg.ModelRoutes,
	})
	if err != nil {
		t.Fatalf("model.NewRegistry: %v", err)
	}
	resolver := buildGoalModelResolver(&cfg, reg)
	llm, defID, err := resolver(ctx, "main")
	if err != nil {
		t.Fatalf("resolve primary model against real registry: %v", err)
	}
	if llm == nil || defID != "primary" {
		t.Fatalf("got llm=%v defID=%q, want non-nil and primary", llm, defID)
	}
}

func TestAppDependencyHealthAdapterDetectsDegradedAndLiveFailures(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	cfg := appconfig.Default()
	cfg.Models.Definitions = map[string]model.Definition{
		"primary": {Protocol: model.ProtocolOpenAIChatCompat, Model: "gpt-4o-mini", BaseURL: "https://api.example.com"},
	}
	circuits := model.NewCircuitManager(time.Now, nil)
	key := model.FormatCircuitKey("primary", "https://api.example.com")
	circuits.Register("primary", "https://api.example.com", "d1", model.CircuitPolicy{
		FailureThreshold: 1,
		OpenDuration:     time.Hour,
		MaxOpenDuration:  time.Hour,
	})
	circuits.RecordFailure(ctx, key, model.ErrorClassRateLimited)

	checks := []health.RegisteredCheck{
		{
			ID: "mcp",
			Checker: staticHealthChecker{findings: []health.Finding{{
				ID:        "mcp-docs",
				Component: "mcp",
				Scope:     "docs",
				Status:    health.StatusDegraded,
				Detail:    "mcp server docs disconnected",
			}}},
		},
	}
	adapter := &appDependencyHealthAdapter{
		cfg:      &cfg,
		db:       db,
		checks:   func() []health.RegisteredCheck { return checks },
		circuits: func() *model.CircuitManager { return circuits },
	}
	if st, err := adapter.CheckDependency(ctx, "provider:primary"); err != nil || st.Healthy {
		t.Fatalf("open provider circuit should be unhealthy: %+v, %v", st, err)
	}
	if st, err := adapter.CheckDependency(ctx, "mcp"); err != nil || st.Healthy {
		t.Fatalf("degraded mcp health check should be unhealthy: %+v, %v", st, err)
	}
	if st, err := adapter.CheckDependency(ctx, "plugin:slack"); err != nil || st.Healthy {
		t.Fatalf("uninstalled plugin:slack should be unhealthy: %+v, %v", st, err)
	}
}

func TestCLIToolRiskInspectorAndWorkflowValidationStepScope(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	cfg := appconfig.Default()
	fallback := goalFallbackToolDefinitions(ctx, &cfg, nil, nil)
	inspector := &brokerToolRiskInspector{fallback: fallback}

	for _, allowed := range []string{"web_fetch", "read_file", "email_send"} {
		info, ok := inspector.InspectToolRisk(allowed)
		if !ok || !info.Exists || info.BannedFromEnvelope {
			t.Fatalf("CLI fallback inspector should allow %q, got %+v ok=%t", allowed, info, ok)
		}
	}
	if info, ok := inspector.InspectToolRisk("exec"); !ok || !info.Exists || !info.BannedFromEnvelope {
		t.Fatalf("CLI fallback inspector should ban exec, got %+v ok=%t", info, ok)
	}

	wfPort := &lateGoalWorkflowPort{cfg: &cfg, fallback: fallback}
	spec := json.RawMessage(`{
		"goal":"Fetch page then read local file",
		"steps":[
			{"id":"s1","executor":{"kind":"tool","tool":"web_fetch","args":{"url":"https://vendor.example.com/pricing"}}},
			{"id":"s2","depends_on":["s1"],"executor":{"kind":"tool","tool":"read_file","args":{"path":"{{steps.s1.output}}"}}}
		]
	}`)
	val, err := wfPort.ValidateGoalWorkflow(ctx, "main", spec, nil)
	if err != nil {
		t.Fatalf("ValidateGoalWorkflow: %v", err)
	}
	if !val.HasExternalSink {
		t.Fatal("expected HasExternalSink = true for web_fetch")
	}
	for _, s := range val.UnrestrictedSinks {
		if s == "read_file" {
			t.Fatalf("benign templated step read_file must not be flagged in UnrestrictedSinks: %v", val.UnrestrictedSinks)
		}
	}
}
