package model

import (
	"context"
	"iter"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	aurallm "github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/usage"
)

type countingRawLLM struct {
	name  string
	calls *atomic.Int64
}

func (m *countingRawLLM) Name() string { return m.name }

func (m *countingRawLLM) GenerateContent(_ context.Context, _ *aurallm.LLMRequest, _ bool) iter.Seq2[*aurallm.LLMResponse, error] {
	return func(yield func(*aurallm.LLMResponse, error) bool) {
		m.calls.Add(1)
		yield(&aurallm.LLMResponse{
			TurnComplete: true,
			Content:      aurallm.NewContentFromText("ok", aurallm.RoleModel),
			UsageMetadata: &aurallm.UsageMetadata{
				PromptTokenCount:     1000,
				CandidatesTokenCount: 1000,
			},
		}, nil)
	}
}

func TestBudgetedSourceSingleEntryAndCapEnforcement(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, usage.Schema())
	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:            "openai_gpt_5_mini",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  1_000_000,
		MicrosPerMillionOutputTokens: 1_000_000,
		EffectiveFrom:                time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		MaxReservationRate:           100,
	}); err != nil {
		t.Fatalf("prices.Put: %v", err)
	}
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices:           prices,
		Currency:         "USD",
		DailyCapMicros:   6000,
		MonthlyCapMicros: 0,
	})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}

	var calls atomic.Int64
	raw := &countingRawLLM{name: "gpt-5-mini", calls: &calls}
	modelsCfg := Config{
		Definitions: map[string]Definition{
			"openai_gpt_5_mini": {
				Provider: "openai",
				Protocol: ProtocolOpenAIResponses,
				Model:    "gpt-5-mini",
			},
		},
	}
	routesCfg := map[string]ModelRoute{
		"primary": {Candidates: []string{"openai_gpt_5_mini"}},
	}

	src, err := NewBudgetedSource(&BudgetedSourceOptions{
		Source: Set{"primary": raw, "openai_gpt_5_mini": raw, "gpt-5-mini": raw},
		Ledger: ledger,
		Config: func() (Config, map[string]ModelRoute) { return modelsCfg, routesCfg },
	})
	if err != nil {
		t.Fatalf("NewBudgetedSource: %v", err)
	}

	m, err := src.WithAttribution(&usage.Attribution{BudgetPool: usage.PoolChat}).LLM(ctx, "primary")
	if err != nil {
		t.Fatalf("LLM(primary): %v", err)
	}
	req := &aurallm.LLMRequest{
		Contents: []*aurallm.Content{aurallm.NewContentFromText("hello", aurallm.RoleUser)},
		Config:   &aurallm.GenerateContentConfig{MaxOutputTokens: 2000},
	}
	for _, gerr := range m.GenerateContent(ctx, req, false) {
		if gerr != nil {
			t.Fatalf("first call failed: %v", gerr)
		}
	}
	entries, err := ledger.Entries(ctx, 50)
	if err != nil {
		t.Fatalf("ledger.Entries: %v", err)
	}
	if calls.Load() != 1 || len(entries) != 1 {
		t.Fatalf("calls=%d entries=%d, want 1 and 1", calls.Load(), len(entries))
	}
	if entries[0].ModelDefinitionID != "openai_gpt_5_mini" {
		t.Fatalf("ModelDefinitionID = %q, want openai_gpt_5_mini", entries[0].ModelDefinitionID)
	}

	if err := ledger.ApplyCaps(&usage.LedgerOptions{
		Currency:       "USD",
		DailyCapMicros: entries[0].CostMicros,
	}); err != nil {
		t.Fatalf("ApplyCaps: %v", err)
	}
	var blockedErr error
	for _, gerr := range m.GenerateContent(ctx, req, false) {
		blockedErr = gerr
	}
	if !fault.HasCode(blockedErr, usage.ErrorCodeBudgetExceeded) {
		t.Fatalf("second call err = %v, want %s", blockedErr, usage.ErrorCodeBudgetExceeded)
	}
	if calls.Load() != 1 {
		t.Fatalf("provider received %d calls after limit, want 1", calls.Load())
	}
}

func TestProviderDisplayName(t *testing.T) {
	t.Parallel()
	cases := []struct {
		id, proto, want string
	}{
		{"openai", ProtocolOpenAIResponses, "OpenAI"},
		{"anthropic", ProtocolAnthropicMessages, "Anthropic"},
		{"gemini", ProtocolGeminiNative, "Gemini"},
		{"openrouter", ProtocolOpenAIChatCompat, "OpenRouter"},
		{"opencode-go", ProtocolOpenAIResponses, "OpenCode"},
		{"ollama", ProtocolOpenAIChatCompat, "Ollama"},
		{"", ProtocolAnthropicMessages, "Anthropic"},
		{"my-host", ProtocolOpenAIChatCompat, "my-host"},
	}
	for _, tc := range cases {
		if got := ProviderDisplayName(tc.id, tc.proto); got != tc.want {
			t.Fatalf("ProviderDisplayName(%q, %q) = %q, want %q", tc.id, tc.proto, got, tc.want)
		}
	}
}

func TestBudgetedSourceResolveDefinitionID(t *testing.T) {
	t.Parallel()

	modelsCfg := Config{
		Routing: map[string]string{
			"agent":     "primary",
			"summarize": "aux",
		},
		Definitions: map[string]Definition{
			"zeta_shared":  {Protocol: ProtocolOpenAIResponses, Model: "shared-model"},
			"alpha_shared": {Protocol: ProtocolOpenAIResponses, Model: "shared-model"},
			"mid_shared":   {Protocol: ProtocolOpenAIResponses, Model: "shared-model"},
			"custom_main":  {Protocol: ProtocolOpenAIResponses, Model: "gpt-custom"},
		},
	}
	routesCfg := map[string]ModelRoute{
		"primary": {Candidates: []string{"custom_main"}},
		"aux":     {Candidates: []string{"zeta_shared"}},
	}

	src, err := NewBudgetedSource(&BudgetedSourceOptions{
		Source: Set{},
		Config: func() (Config, map[string]ModelRoute) { return modelsCfg, routesCfg },
	})
	if err != nil {
		t.Fatalf("NewBudgetedSource: %v", err)
	}

	if got := src.resolveDefinitionID(""); got != "custom_main" {
		t.Fatalf("resolveDefinitionID(empty) = %q, want custom_main", got)
	}
	if got := src.resolveDefinitionID("   "); got != "custom_main" {
		t.Fatalf("resolveDefinitionID(blank) = %q, want custom_main", got)
	}
	if got := src.resolveDefinitionID("primary"); got != "custom_main" {
		t.Fatalf("resolveDefinitionID(primary) = %q, want custom_main", got)
	}
	if got := src.resolveDefinitionID("summarize"); got != "zeta_shared" {
		t.Fatalf("resolveDefinitionID(summarize) = %q, want zeta_shared", got)
	}
	for range 20 {
		if got := src.resolveDefinitionID("shared-model"); got != "alpha_shared" {
			t.Fatalf("resolveDefinitionID(shared-model) = %q, want alpha_shared", got)
		}
	}

	emptyCfgSrc, err := NewBudgetedSource(&BudgetedSourceOptions{
		Source: Set{},
		Config: func() (Config, map[string]ModelRoute) { return Config{}, nil },
	})
	if err != nil {
		t.Fatalf("NewBudgetedSource(emptyCfg): %v", err)
	}
	if got := emptyCfgSrc.resolveDefinitionID(""); got != "primary" {
		t.Fatalf("resolveDefinitionID(empty with empty cfg) = %q, want primary", got)
	}

	nilCfgSrc, err := NewBudgetedSource(&BudgetedSourceOptions{Source: Set{}})
	if err != nil {
		t.Fatalf("NewBudgetedSource(nilCfg): %v", err)
	}
	if got := nilCfgSrc.resolveDefinitionID(""); got != "primary" {
		t.Fatalf("resolveDefinitionID(empty with nil cfg) = %q, want primary", got)
	}
}
