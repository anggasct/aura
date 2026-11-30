package app

import (
	"encoding/json"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	capabilityeval "github.com/anggasct/aura/internal/modules/eval/capability"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/usage"
)

func TestCapabilityEvalAppRunnerDeterministicAndLiveMetered(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, capabilityeval.Schema())
	clock := durabletest.NewManualClock(operationtest.Epoch)
	store, err := capabilityeval.NewSQLiteStore(db, clock.Now)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	seedCase := func(slug, kind, spec string) {
		t.Helper()
		canon, err := capabilityeval.ValidateAndCanonicalizeSpec(kind, json.RawMessage(spec), nil)
		if err != nil {
			t.Fatalf("ValidateAndCanonicalizeSpec(%s): %v", slug, err)
		}
		if _, err := store.CreateActiveFromLimitation(t.Context(), &capabilityeval.CreateActiveInput{
			Slug:            slug,
			Title:           "Case " + slug,
			CapabilityGroup: "kb",
			AgentID:         "main",
			Kind:            kind,
			CanonicalSpec:   canon,
			ContentDigest:   capabilityeval.ContentDigest(kind, "main", "kb", canon),
			Surface:         "cli",
		}); err != nil {
			t.Fatalf("seed %s: %v", slug, err)
		}
	}
	seedCase("app-op-avail", capabilityeval.KindDeterministic, `{"check":"operation_available","operation_id":"evals.list"}`)
	seedCase("app-trace-grade", capabilityeval.KindDeterministic, `{"check":"trace_grade","scripted_turns":["hello"],"expectation":{"outcome":"completed","required_kinds":["adk_event"],"min_score":100}}`)
	seedCase("app-rubric-live", capabilityeval.KindRubric, `{"turns":["hello"],"rubric":"respond clearly","min_score":0.8}`)

	cfg := appconfig.Default()
	models, _, _ := fakeBehaviorModels(t, `{"score":0.92,"reason":"clear response"}`)
	cfg.Models.Definitions = map[string]model.Definition{
		"primary":   {Provider: "openai", Model: "scripted-persona"},
		"auxiliary": {Provider: "openai", Model: "scripted-judge"},
	}
	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:    "primary",
		Capability:           "chat",
		Currency:             "USD",
		MicrosPerInputToken:  10,
		MicrosPerOutputToken: 20,
		MaxReservationRate:   100,
		EffectiveFrom:        time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
		Source:               "test",
	}); err != nil {
		t.Fatalf("prices.Put: %v", err)
	}
	agentReg, err := buildAgentRegistry(&cfg)
	if err != nil {
		t.Fatalf("buildAgentRegistry: %v", err)
	}
	runner, err := newCapabilityEvalRunner(&cfg, store, agentReg, models.models, prices, nil, nil)
	if err != nil {
		t.Fatalf("newCapabilityEvalRunner: %v", err)
	}

	detReport, err := runner.Run(t.Context(), &capabilityeval.RunRequest{
		Mode:    capabilityeval.ModeDeterministic,
		AgentID: "main",
		Label:   "app-det",
	})
	if err != nil {
		t.Fatalf("deterministic Run: %v", err)
	}
	if detReport.Status != capabilityeval.RunStatusPassed || detReport.CasesPassed != 2 || detReport.CostMicros != 0 {
		t.Fatalf("detReport = %+v", detReport)
	}

	liveBudget := int64(500000)
	liveReport, err := runner.Run(t.Context(), &capabilityeval.RunRequest{
		Mode:         capabilityeval.ModeLive,
		AgentID:      "main",
		Label:        "app-live-pass",
		BudgetMicros: &liveBudget,
	})
	if err != nil {
		t.Fatalf("live Run: %v", err)
	}
	if liveReport.Status != capabilityeval.RunStatusPassed || liveReport.CasesPassed != 1 || liveReport.MeanScore < 0.9 {
		t.Fatalf("liveReport = %+v", liveReport)
	}

	zeroBudget := int64(0)
	_, budgetErr := runner.Run(t.Context(), &capabilityeval.RunRequest{
		Mode:         capabilityeval.ModeLive,
		AgentID:      "main",
		Label:        "app-live-zero",
		BudgetMicros: &zeroBudget,
	})
	if !fault.HasCode(budgetErr, capabilityeval.ErrorCodeBudgetExhausted) {
		t.Fatalf("zero-budget live Run err = %v, want %s", budgetErr, capabilityeval.ErrorCodeBudgetExhausted)
	}
}
