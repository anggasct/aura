package app

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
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

type meteredTestModel struct {
	name       string
	reply      string
	inTok      int32
	outTk      int32
	failOnCall int
	calls      int
}

func (m *meteredTestModel) Name() string { return m.name }

func (m *meteredTestModel) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	m.calls++
	if m.failOnCall > 0 && m.calls >= m.failOnCall {
		return func(yield func(*llm.LLMResponse, error) bool) {
			yield(nil, errors.New("simulated turn failure"))
		}
	}
	return func(yield func(*llm.LLMResponse, error) bool) {
		yield(&llm.LLMResponse{
			Content: llm.NewContentFromText(m.reply, llm.RoleModel),
			UsageMetadata: &llm.UsageMetadata{
				PromptTokenCount:     m.inTok,
				CandidatesTokenCount: m.outTk,
			},
			TurnComplete: true,
		}, nil)
	}
}

func TestCapabilityEvalAppRunnerDeterministicAndLiveMetered(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, capabilityeval.Schema())
	clock := durabletest.NewManualClock(operationtest.Epoch)
	store, err := capabilityeval.NewSQLiteStore(db, clock.Now)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	seedCase := func(slug, agentID, kind, spec string) {
		t.Helper()
		canon, err := capabilityeval.ValidateAndCanonicalizeSpec(kind, json.RawMessage(spec), nil)
		if err != nil {
			t.Fatalf("ValidateAndCanonicalizeSpec(%s): %v", slug, err)
		}
		if _, err := store.CreateActiveFromLimitation(t.Context(), &capabilityeval.CreateActiveInput{
			Slug:            slug,
			Title:           "Case " + slug,
			CapabilityGroup: "kb",
			AgentID:         agentID,
			Kind:            kind,
			CanonicalSpec:   canon,
			ContentDigest:   capabilityeval.ContentDigest(kind, agentID, "kb", canon),
			Surface:         "cli",
		}); err != nil {
			t.Fatalf("seed %s: %v", slug, err)
		}
	}
	seedCase("app-op-avail", "main", capabilityeval.KindDeterministic, `{"check":"operation_available","operation_id":"evals.list"}`)
	seedCase("app-trace-grade", "main", capabilityeval.KindDeterministic, `{"check":"trace_grade","scripted_turns":["hello"],"expectation":{"outcome":"completed","required_kinds":["turn.message"],"min_score":100}}`)
	seedCase("app-rubric-live", "main", capabilityeval.KindRubric, `{"turns":["hello"],"rubric":"respond clearly","min_score":0.8}`)
	seedCase("app-op-unknown-agent", "ghost", capabilityeval.KindDeterministic, `{"check":"operation_available","operation_id":"evals.list"}`)

	cfg := appconfig.Default()
	cfg.Models.Definitions = map[string]model.Definition{
		"primary":   {Provider: "openai", Model: "metered-persona"},
		"auxiliary": {Provider: "openai", Model: "metered-judge"},
	}
	modelSet := model.Set{
		"metered-persona": &meteredTestModel{name: "metered-persona", reply: "Clear response.", inTok: 100, outTk: 50},
		"metered-judge":   &meteredTestModel{name: "metered-judge", reply: `{"score":0.92,"reason":"clear response"}`, inTok: 80, outTk: 20},
	}
	prices := usage.NewPriceRegistry()
	for _, p := range []usage.Price{
		{
			ModelDefinitionID:            "primary",
			Capability:                   "chat",
			Currency:                     "USD",
			MicrosPerMillionInputTokens:  10000000,
			MicrosPerMillionOutputTokens: 20000000,
			MaxReservationRate:           100,
			EffectiveFrom:                time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
			Source:                       "test",
		},
		{
			ModelDefinitionID:            "auxiliary",
			Capability:                   "chat",
			Currency:                     "USD",
			MicrosPerMillionInputTokens:  5000000,
			MicrosPerMillionOutputTokens: 10000000,
			MaxReservationRate:           100,
			EffectiveFrom:                time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
			Source:                       "test",
		},
	} {
		if err := prices.Put(&p); err != nil {
			t.Fatalf("prices.Put(%s): %v", p.ModelDefinitionID, err)
		}
	}
	agentReg, err := buildAgentRegistry(&cfg)
	if err != nil {
		t.Fatalf("buildAgentRegistry: %v", err)
	}
	runner, err := newCapabilityEvalRunner(&cfg, store, agentReg, modelSet, prices, nil, nil, nil)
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

	_, ghostErr := runner.Run(t.Context(), &capabilityeval.RunRequest{
		Mode:    capabilityeval.ModeDeterministic,
		AgentID: "ghost",
		Label:   "app-det-ghost",
	})
	if !fault.HasCode(ghostErr, capabilityeval.ErrorCodeRunFailed) {
		t.Fatalf("unknown agent operation_available err = %v, want %s", ghostErr, capabilityeval.ErrorCodeRunFailed)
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
	wantCost := int64(100*10 + 50*20 + 80*5 + 20*10)
	if liveReport.Status != capabilityeval.RunStatusPassed || liveReport.CasesPassed != 1 || liveReport.MeanScore < 0.9 || liveReport.CostMicros != wantCost {
		t.Fatalf("liveReport = %+v, want CostMicros=%d", liveReport, wantCost)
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

	unpricedRunner, err := newCapabilityEvalRunner(&cfg, store, agentReg, modelSet, usage.NewPriceRegistry(), nil, nil, nil)
	if err != nil {
		t.Fatalf("newCapabilityEvalRunner(unpriced): %v", err)
	}
	unpricedDet, err := unpricedRunner.Run(t.Context(), &capabilityeval.RunRequest{
		Mode:    capabilityeval.ModeDeterministic,
		AgentID: "main",
		Label:   "app-det-unpriced",
	})
	if err != nil || unpricedDet.Status != capabilityeval.RunStatusPassed {
		t.Fatalf("deterministic Run with empty prices = %+v, err=%v", unpricedDet, err)
	}
	unpricedLive, unpricedErr := unpricedRunner.Run(t.Context(), &capabilityeval.RunRequest{
		Mode:         capabilityeval.ModeLive,
		AgentID:      "main",
		Label:        "app-live-unpriced",
		BudgetMicros: &liveBudget,
	})
	if !fault.HasCode(unpricedErr, capabilityeval.ErrorCodeRunFailed) {
		t.Fatalf("unpriced live Run err = %v, want %s", unpricedErr, capabilityeval.ErrorCodeRunFailed)
	}
	unpricedResults, err := store.GetRunResults(t.Context(), unpricedLive.RunID)
	if err != nil || len(unpricedResults) != 1 || unpricedResults[0].FailureCode != string(capabilityeval.ErrorCodeModelUnpriced) {
		t.Fatalf("unpriced results = %+v, err=%v, want failure_code=%s", unpricedResults, err, capabilityeval.ErrorCodeModelUnpriced)
	}

	seedCase("app-rubric-two-turns", "main", capabilityeval.KindRubric, `{"turns":["turn 1","turn 2"],"rubric":"respond clearly","min_score":0.8}`)
	failingSet := model.Set{
		"metered-persona": &meteredTestModel{name: "metered-persona", reply: "Turn 1 ok.", inTok: 100, outTk: 50, failOnCall: 2},
		"metered-judge":   &meteredTestModel{name: "metered-judge", reply: `{"score":0.92,"reason":"ok"}`, inTok: 80, outTk: 20},
	}
	failingRunner, err := newCapabilityEvalRunner(&cfg, store, agentReg, failingSet, prices, nil, nil, nil)
	if err != nil {
		t.Fatalf("newCapabilityEvalRunner(failing): %v", err)
	}
	partialReport, partialErr := failingRunner.Run(t.Context(), &capabilityeval.RunRequest{
		Mode:         capabilityeval.ModeLive,
		AgentID:      "main",
		Cases:        []string{"app-rubric-two-turns"},
		Label:        "app-live-partial-cost",
		BudgetMicros: &liveBudget,
	})
	if !fault.HasCode(partialErr, capabilityeval.ErrorCodeRunFailed) {
		t.Fatalf("partial turn failure err = %v, want %s", partialErr, capabilityeval.ErrorCodeRunFailed)
	}
	wantTurn1Cost := int64(100*10 + 50*20)
	if partialReport.CostMicros != wantTurn1Cost {
		t.Fatalf("partialReport.CostMicros = %d, want turn-1 spend %d", partialReport.CostMicros, wantTurn1Cost)
	}
	partialResults, err := store.GetRunResults(t.Context(), partialReport.RunID)
	if err != nil || len(partialResults) != 1 || partialResults[0].CostMicros != wantTurn1Cost {
		t.Fatalf("partialResults = %+v, err=%v, want CostMicros=%d", partialResults, err, wantTurn1Cost)
	}
}
