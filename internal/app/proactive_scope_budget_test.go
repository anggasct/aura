package app

import (
	"context"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"log/slog"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/terminal"
	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	"github.com/anggasct/aura/internal/platform/turn/harness"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

type staticModelSource struct {
	llm llm.LLM
}

func (s staticModelSource) LLM(context.Context, string) (llm.LLM, error) {
	return s.llm, nil
}

type noopLLM struct{}

func (noopLLM) Name() string { return "noop" }

func (noopLLM) GenerateContent(context.Context, *llm.LLMRequest, bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		yield(&llm.LLMResponse{
			Content:      &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{llm.NewPartFromText(`{"match":true}`)}},
			TurnComplete: true,
		}, nil)
	}
}

func TestProactiveJudgmentRunnerPreservesScopeBudgetExceededAcrossEngine(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), usage.Schema())
	reg := usage.NewPriceRegistry()
	if err := reg.Put(&usage.Price{
		ModelDefinitionID:            "primary",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  10000000,
		MicrosPerMillionOutputTokens: 10000000,
		MaxReservationRate:           1000,
		EffectiveFrom:                time.Unix(0, 0).UTC(),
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
	executor, err := harness.NewExecutor(
		"aura", "noop", staticModelSource{llm: noopLLM{}}, sessions, terminal.DenyPolicy{}, nil, logger,
		harness.WithBudgetLedger(ledger, "primary"),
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
