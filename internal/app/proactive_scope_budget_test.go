package app

import (
	"context"
	"iter"
	"log/slog"
	"testing"
	"time"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/anggasct/aura/internal/channels/terminal"
	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	runtimeadk "github.com/anggasct/aura/internal/platform/turn/adk"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

type staticModelSource struct {
	llm adkmodel.LLM
}

func (s staticModelSource) LLM(context.Context, string) (adkmodel.LLM, error) {
	return s.llm, nil
}

type noopLLM struct{}

func (noopLLM) Name() string { return "noop" }

func (noopLLM) GenerateContent(context.Context, *adkmodel.LLMRequest, bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	return func(yield func(*adkmodel.LLMResponse, error) bool) {
		yield(&adkmodel.LLMResponse{
			Content:      &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{genai.NewPartFromText(`{"match":true}`)}},
			TurnComplete: true,
		}, nil)
	}
}

func TestProactiveJudgmentRunnerPreservesScopeBudgetExceededAcrossEngine(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), usage.Schema())
	reg := usage.NewPriceRegistry()
	if err := reg.Put(&usage.Price{
		ModelDefinitionID:    "primary",
		Currency:             "USD",
		MicrosPerInputToken:  10,
		MicrosPerOutputToken: 10,
		MaxReservationRate:   1000,
		EffectiveFrom:        time.Unix(0, 0).UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices:           reg,
		Currency:         "USD",
		DailyCapMicros:   1_000_000_000,
		MonthlyCapMicros: 1_000_000_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.SetPoolCap(ctx, usage.PoolProactive, 1_000_000_000, 1_000_000_000); err != nil {
		t.Fatal(err)
	}
	if err := ledger.SetScopeCap(ctx, "goal:g-exhausted", 1); err != nil {
		t.Fatal(err)
	}

	sessions := turnstore.NewSessionService(db)
	logger := slog.New(slog.DiscardHandler)
	executor, err := runtimeadk.NewADKExecutor(
		"aura", "noop", staticModelSource{llm: noopLLM{}}, sessions, terminal.DenyPolicy{}, nil, logger,
		runtimeadk.WithBudgetLedger(ledger, "primary"),
	)
	if err != nil {
		t.Fatal(err)
	}
	engine, err := runtimeengine.New(&runtimeengine.Deps{
		Events:         turnstore.NewEventStore(db),
		Dedupe:         turnstore.NewDedupeStore(db),
		Executor:       executor,
		Logger:         logger,
		Config:         engineLimits(4, 16),
		DefaultAgentID: "main",
	})
	if err != nil {
		t.Fatal(err)
	}
	runner := &proactiveJudgmentRunner{engine: engine, sessions: sessions}
	_, err = runner.RunReadOnly(ctx, &proactive.JudgmentRequest{
		Kind:           proactive.CheckKindTriggerEval,
		Prompt:         "Check condition",
		Data:           "payload",
		BudgetScopeKey: "goal:g-exhausted",
	})
	if !fault.HasCode(err, usage.ErrorCodeScopeBudgetExceeded) {
		t.Fatalf("RunReadOnly err = %v, want %s", err, usage.ErrorCodeScopeBudgetExceeded)
	}
}
