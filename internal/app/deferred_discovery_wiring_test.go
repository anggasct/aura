package app

import (
	"log/slog"
	"testing"

	"github.com/anggasct/aura/internal/app/config"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn/harness"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

func TestDeferredDiscoveryConfigPropagatesToAllExecutorConstructors(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	sessions := turnstore.NewSessionService(db)
	ledger, err := usage.NewLedger(db, nil)
	if err != nil {
		t.Fatalf("usage.NewLedger: %v", err)
	}
	registry, err := auraagent.Build(nil, nil, nil, nil, "")
	if err != nil {
		t.Fatalf("agent.NewRegistry: %v", err)
	}

	toolsCfg := config.DefaultTools()
	toolsCfg.DeferredDiscovery = false
	toolsCfg.DeferredThreshold = 42
	toolsCfg.MaxHydratedPerTurn = 18
	toolsCfg.AutoHydrateLimit = 3

	want := harness.DeferredDiscoveryConfig{
		Enabled:            false,
		Threshold:          42,
		MaxHydratedPerTurn: 18,
		AutoHydrateLimit:   3,
	}
	dd := deferredDiscoveryFromTools(toolsCfg)
	if dd == nil || *dd != want {
		t.Fatalf("deferredDiscoveryFromTools = %+v, want %+v", dd, want)
	}

	stepExec, err := newAgentStepExecutor(&agentStepExecutorInput{
		models:            model.Set{},
		modelName:         "primary",
		sessions:          sessions,
		builtin:           catalogExecutor{},
		ledger:            ledger,
		registry:          registry,
		deferredDiscovery: dd,
		logger:            slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("newAgentStepExecutor: %v", err)
	}
	if got := stepExec.DeferredDiscovery(); got != want {
		t.Fatalf("agentStepExecutor DeferredDiscovery = %+v, want %+v", got, want)
	}

	childExec, err := newChildExecutor(&childExecutorInput{
		models:            model.Set{},
		modelName:         "primary",
		sessions:          sessions,
		ledger:            ledger,
		registry:          registry,
		deferredDiscovery: dd,
		logger:            slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("newChildExecutor: %v", err)
	}
	if got := childExec.DeferredDiscovery(); got != want {
		t.Fatalf("childExecutor DeferredDiscovery = %+v, want %+v", got, want)
	}

	appCfg := config.Default()
	appCfg.Tools = toolsCfg
	bm := &behaviorModels{
		defaultModel: "primary",
		models:       model.Set{},
		cfg:          &appCfg,
		logger:       slog.New(slog.DiscardHandler),
	}
	evalExec, err := bm.newExecutorWithAttribution(nil, sessions, &auraagent.Definition{ID: "main", Name: "aura"}, "primary")
	if err != nil {
		t.Fatalf("behaviorModels.newExecutorWithAttribution: %v", err)
	}
	if got := evalExec.DeferredDiscovery(); got != want {
		t.Fatalf("behaviorModels executor DeferredDiscovery = %+v, want %+v", got, want)
	}
}
