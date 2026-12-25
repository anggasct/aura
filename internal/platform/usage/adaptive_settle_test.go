package usage

import (
	"context"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"log/slog"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type fixedMetadataModel struct {
	resp *llm.LLMResponse
}

func (m *fixedMetadataModel) Name() string { return "adaptive" }

func (m *fixedMetadataModel) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		yield(m.resp, nil)
	}
}

func TestBudgetedSettlesAgainstActualModelDefinitionID(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())
	prices := NewPriceRegistry()
	if err := prices.Put(&Price{
		ModelDefinitionID:            "primary",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  1000000000,
		MicrosPerMillionOutputTokens: 2000000000,
		EffectiveFrom:                time.Unix(0, 0),
		MaxReservationRate:           100,
		Source:                       "config",
	}); err != nil {
		t.Fatalf("Put(primary): %v", err)
	}
	if err := prices.Put(&Price{
		ModelDefinitionID:            "fast_def",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  10000000,
		MicrosPerMillionOutputTokens: 20000000,
		EffectiveFrom:                time.Unix(0, 0),
		MaxReservationRate:           100,
		Source:                       "config",
	}); err != nil {
		t.Fatalf("Put(fast_def): %v", err)
	}
	ledger, err := NewLedger(db, &LedgerOptions{Prices: prices, Currency: "USD"})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}
	inner := &fixedMetadataModel{
		resp: &llm.LLMResponse{
			Content:      &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{{Text: "ok"}}},
			TurnComplete: true,
			UsageMetadata: &llm.UsageMetadata{
				PromptTokenCount:     100,
				CandidatesTokenCount: 50,
			},
			CustomMetadata: map[string]any{"model_definition_id": "fast_def"},
		},
	}
	wrapped, err := NewBudgeted(inner, ledger, "primary", &Attribution{AgentID: "main", PrincipalID: "owner", PrincipalClass: "owner"}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewBudgeted: %v", err)
	}
	for _, err := range wrapped.GenerateContent(t.Context(), &llm.LLMRequest{
		Contents: []*llm.Content{{Role: llm.RoleUser, Parts: []*llm.Part{{Text: "hi"}}}},
	}, false) {
		if err != nil {
			t.Fatalf("GenerateContent: %v", err)
		}
	}

	var persistedModel string
	var costMicros int64
	if err := db.QueryRowContext(t.Context(), `
		SELECT r.model_definition_id, e.cost_micros
		FROM usage_reservation r
		JOIN usage_entry e ON e.reservation_id = r.id
	`).Scan(&persistedModel, &costMicros); err != nil {
		t.Fatalf("query settled usage: %v", err)
	}
	if persistedModel != "fast_def" {
		t.Errorf("persisted model_definition_id = %q, want fast_def", persistedModel)
	}
	wantFastCost := int64(100*10 + 50*20)
	if costMicros != wantFastCost {
		t.Errorf("settled cost_micros = %d, want %d (fast_def pricing)", costMicros, wantFastCost)
	}
}
