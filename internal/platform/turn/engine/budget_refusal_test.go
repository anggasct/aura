package runtimeengine

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

func TestTurnFailedCarriesTypedBudgetRefusalAndChannelText(t *testing.T) {
	t.Parallel()

	jakarta, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	bounds := usage.WindowFor(now, jakarta)

	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:            "primary",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  1_000_000,
		MicrosPerMillionOutputTokens: 1_000_000,
		EffectiveFrom:                time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		MaxReservationRate:           100,
	}); err != nil {
		t.Fatalf("prices.Put: %v", err)
	}

	makeRefusalErr := func(t *testing.T, opts usage.LedgerOptions, req usage.ReserveRequest, scopeCap int64) error {
		t.Helper()
		db := sqlitetest.OpenMigrated(t, usage.Schema())
		ctx := t.Context()
		opts.Prices = prices
		opts.Currency = "USD"
		opts.Location = jakarta
		opts.Now = func() time.Time { return now }
		ledger, err := usage.NewLedger(db, &opts)
		if err != nil {
			t.Fatalf("NewLedger: %v", err)
		}
		if scopeCap > 0 && req.ScopeKey != "" {
			if err := ledger.SetScopeCap(ctx, req.ScopeKey, scopeCap); err != nil {
				t.Fatalf("SetScopeCap: %v", err)
			}
		}
		_, rerr := ledger.Reserve(ctx, &req)
		if rerr == nil {
			t.Fatal("expected Reserve to fail with budget refusal")
		}
		return rerr
	}

	cases := []struct {
		name            string
		refusalErr      error
		wantCode        turn.ErrorCode
		wantReason      string
		wantLimitMicros int64
		wantResetsAt    string
		wantChannelText string
	}{
		{
			name: "daily",
			refusalErr: makeRefusalErr(t, usage.LedgerOptions{DailyCapMicros: 10_000_000}, usage.ReserveRequest{
				InvocationID:             "e-daily",
				ModelDefinitionID:        "primary",
				KnownInputTokens:         6_000_000,
				RequestedMaxOutputTokens: 6_000_000,
			}, 0),
			wantCode:        turn.ErrorCodeBudgetExhausted,
			wantReason:      "daily",
			wantLimitMicros: 10_000_000,
			wantResetsAt:    bounds.DayReset.UTC().Format(time.RFC3339),
			wantChannelText: "Today's $10 limit is reached. Nothing more goes to OpenAI until midnight unless you allow it.",
		},
		{
			name: "monthly",
			refusalErr: makeRefusalErr(t, usage.LedgerOptions{DailyCapMicros: 100_000_000, MonthlyCapMicros: 20_000_000}, usage.ReserveRequest{
				InvocationID:             "e-monthly",
				ModelDefinitionID:        "primary",
				KnownInputTokens:         15_000_000,
				RequestedMaxOutputTokens: 10_000_000,
			}, 0),
			wantCode:        turn.ErrorCodeBudgetExhausted,
			wantReason:      "monthly",
			wantLimitMicros: 20_000_000,
			wantResetsAt:    bounds.MonthReset.UTC().Format(time.RFC3339),
			wantChannelText: "This month's $20 limit is reached. Nothing more goes to OpenAI until next month unless you allow it.",
		},
		{
			name: "principal",
			refusalErr: makeRefusalErr(t, usage.LedgerOptions{
				DailyCapMicros: 100_000_000,
				PrincipalCaps:  map[string]int64{string(principal.ClassPublic): 1000},
			}, usage.ReserveRequest{
				InvocationID:             "e-principal",
				ModelDefinitionID:        "primary",
				PrincipalID:              "guest-1",
				PrincipalClass:           string(principal.ClassPublic),
				KnownInputTokens:         1000,
				RequestedMaxOutputTokens: 500,
			}, 0),
			wantCode:        turn.ErrorCodeBudgetExhausted,
			wantReason:      "principal",
			wantLimitMicros: 0,
			wantResetsAt:    bounds.DayReset.UTC().Format(time.RFC3339),
			wantChannelText: "A spending limit stopped this. You can adjust limits in Settings, Budget.",
		},
		{
			name: "pool",
			refusalErr: makeRefusalErr(t, usage.LedgerOptions{
				DailyCapMicros: 100_000_000,
				Pools:          &usage.PoolCaps{ProactiveDailyMicros: 5_000_000},
			}, usage.ReserveRequest{
				InvocationID:             "e-pool",
				ModelDefinitionID:        "primary",
				BudgetPool:               usage.PoolProactive,
				KnownInputTokens:         4_000_000,
				RequestedMaxOutputTokens: 4_000_000,
			}, 0),
			wantCode:        turn.ErrorCodeBudgetExhausted,
			wantReason:      "pool",
			wantLimitMicros: 5_000_000,
			wantResetsAt:    bounds.DayReset.UTC().Format(time.RFC3339),
			wantChannelText: "A spending limit stopped this. You can adjust limits in Settings, Budget.",
		},
		{
			name: "scope",
			refusalErr: makeRefusalErr(t, usage.LedgerOptions{DailyCapMicros: 100_000_000}, usage.ReserveRequest{
				InvocationID:             "e-scope",
				ModelDefinitionID:        "primary",
				ScopeKey:                 "goal:g1",
				KnownInputTokens:         3_000_000,
				RequestedMaxOutputTokens: 3_000_000,
			}, 2_000_000),
			wantCode:        turn.ErrorCodeScopeBudgetExhausted,
			wantReason:      "scope",
			wantLimitMicros: 2_000_000,
			wantResetsAt:    "",
			wantChannelText: "A spending limit stopped this. You can adjust limits in Settings, Budget.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			capture := &capturingAdapter{}
			deps := Deps{
				ProviderDisplayName: func(string) string { return "OpenAI" },
			}
			rig := runFinalTurn(t, deps, capture, errorExecutor{err: tc.refusalErr})
			var kind, rawPayload string
			if err := rig.db.QueryRowContext(t.Context(), `SELECT kind, payload_json FROM runtime_event WHERE turn_id = ? AND kind = ?`, "turn-1", turn.EventKindTurnFailed).Scan(&kind, &rawPayload); err != nil {
				t.Fatalf("query turn.failed: %v", err)
			}
			var payload failedEventPayload
			if err := json.Unmarshal([]byte(rawPayload), &payload); err != nil {
				t.Fatalf("unmarshal turn.failed: %v", err)
			}
			if payload.Code != tc.wantCode {
				t.Fatalf("code = %q, want %q", payload.Code, tc.wantCode)
			}
			if payload.Reason != tc.wantReason {
				t.Fatalf("reason = %q, want %q", payload.Reason, tc.wantReason)
			}
			if payload.LimitMicros != tc.wantLimitMicros {
				t.Fatalf("limit_micros = %d, want %d", payload.LimitMicros, tc.wantLimitMicros)
			}
			if payload.ResetsAt != tc.wantResetsAt {
				t.Fatalf("resets_at = %q, want %q", payload.ResetsAt, tc.wantResetsAt)
			}
			if payload.Provider != "OpenAI" {
				t.Fatalf("provider = %q, want OpenAI", payload.Provider)
			}
			delivered := capture.texts()
			if len(delivered) != 1 || delivered[0] != tc.wantChannelText {
				t.Fatalf("delivered = %q, want [%q]", delivered, tc.wantChannelText)
			}
		})
	}
}

func TestInMemoryTurnBudgetRefusalEmitsPayload(t *testing.T) {
	t.Parallel()

	db := sqlitetest.OpenMigrated(t, usage.Schema())
	dbTurn := sqlitetest.OpenMigrated(t, turnstore.Schema())
	ctx := t.Context()
	prices := usage.NewPriceRegistry()
	_ = prices.Put(&usage.Price{
		ModelDefinitionID:            "primary",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  1_000_000,
		MicrosPerMillionOutputTokens: 1_000_000,
		EffectiveFrom:                time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		MaxReservationRate:           100,
	})
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices:         prices,
		Currency:       "USD",
		DailyCapMicros: 1_000_000,
		Now:            func() time.Time { return time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}
	_, refusalErr := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "im-daily",
		ModelDefinitionID:        "primary",
		KnownInputTokens:         2_000_000,
		RequestedMaxOutputTokens: 1_000_000,
	})
	mustCreateSession(t, dbTurn, "cli:main:budget")
	eng, err := New(&Deps{
		Events:              turnstore.NewEventStore(dbTurn),
		Dedupe:              turnstore.NewDedupeStore(dbTurn),
		Executor:            errorExecutor{err: refusalErr},
		Config:              testLimits(4, 16),
		ProviderDisplayName: func(string) string { return "Anthropic" },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var last turn.Event
	for ev, err := range eng.Run(ctx, &turn.TurnRequest{
		TurnID:         "turn-im-1",
		SessionID:      "cli:main:budget",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
	}) {
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		last = ev
	}
	if last.Kind != turn.EventKindTurnFailed {
		t.Fatalf("last.Kind = %q, want %q", last.Kind, turn.EventKindTurnFailed)
	}
	if !strings.Contains(string(last.Payload), `"reason":"daily"`) || !strings.Contains(string(last.Payload), `"provider":"Anthropic"`) {
		t.Fatalf("payload = %s", last.Payload)
	}
}
