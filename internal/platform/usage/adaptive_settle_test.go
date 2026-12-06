package usage

import (
	"context"
	"iter"
	"log/slog"
	"testing"
	"time"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type fixedMetadataModel struct {
	resp *adkmodel.LLMResponse
}

func (m *fixedMetadataModel) Name() string { return "adaptive" }

func (m *fixedMetadataModel) GenerateContent(_ context.Context, _ *adkmodel.LLMRequest, _ bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	return func(yield func(*adkmodel.LLMResponse, error) bool) {
		yield(m.resp, nil)
	}
}

func TestBudgetedSettlesAgainstActualModelDefinitionID(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())
	prices := NewPriceRegistry()
	if err := prices.Put(&Price{
		ModelDefinitionID:    "primary",
		Currency:             "USD",
		MicrosPerInputToken:  1000,
		MicrosPerOutputToken: 2000,
		EffectiveFrom:        time.Unix(0, 0),
		MaxReservationRate:   100,
		Source:               "config",
	}); err != nil {
		t.Fatalf("Put(primary): %v", err)
	}
	if err := prices.Put(&Price{
		ModelDefinitionID:    "fast_def",
		Currency:             "USD",
		MicrosPerInputToken:  10,
		MicrosPerOutputToken: 20,
		EffectiveFrom:        time.Unix(0, 0),
		MaxReservationRate:   100,
		Source:               "config",
	}); err != nil {
		t.Fatalf("Put(fast_def): %v", err)
	}
	ledger, err := NewLedger(db, &LedgerOptions{Prices: prices, Currency: "USD"})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}
	inner := &fixedMetadataModel{
		resp: &adkmodel.LLMResponse{
			Content:      &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{Text: "ok"}}},
			TurnComplete: true,
			UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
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
	for _, err := range wrapped.GenerateContent(t.Context(), &adkmodel.LLMRequest{
		Contents: []*genai.Content{{Role: genai.RoleUser, Parts: []*genai.Part{{Text: "hi"}}}},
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
