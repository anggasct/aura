package usage

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func mustLoadLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("LoadLocation(%q): %v", name, err)
	}
	return loc
}

func TestWindowForAsiaJakartaAndEuropeBerlinDST(t *testing.T) {
	t.Parallel()

	jakarta := mustLoadLocation(t, "Asia/Jakarta")
	berlin := mustLoadLocation(t, "Europe/Berlin")

	cases := []struct {
		name           string
		now            time.Time
		loc            *time.Location
		wantDay        string
		wantMonth      string
		wantDayStart   time.Time
		wantDayReset   time.Time
		wantMonthStart time.Time
		wantMonthReset time.Time
	}{
		{
			name:           "jakarta just before local midnight",
			now:            time.Date(2026, 6, 15, 16, 59, 59, 0, time.UTC),
			loc:            jakarta,
			wantDay:        "2026-06-15",
			wantMonth:      "2026-06",
			wantDayStart:   time.Date(2026, 6, 14, 17, 0, 0, 0, time.UTC),
			wantDayReset:   time.Date(2026, 6, 15, 17, 0, 0, 0, time.UTC),
			wantMonthStart: time.Date(2026, 5, 31, 17, 0, 0, 0, time.UTC),
			wantMonthReset: time.Date(2026, 6, 30, 17, 0, 0, 0, time.UTC),
		},
		{
			name:           "jakarta at local midnight rollover",
			now:            time.Date(2026, 6, 15, 17, 0, 0, 0, time.UTC),
			loc:            jakarta,
			wantDay:        "2026-06-16",
			wantMonth:      "2026-06",
			wantDayStart:   time.Date(2026, 6, 15, 17, 0, 0, 0, time.UTC),
			wantDayReset:   time.Date(2026, 6, 16, 17, 0, 0, 0, time.UTC),
			wantMonthStart: time.Date(2026, 5, 31, 17, 0, 0, 0, time.UTC),
			wantMonthReset: time.Date(2026, 6, 30, 17, 0, 0, 0, time.UTC),
		},
		{
			name:           "jakarta month rollover",
			now:            time.Date(2026, 6, 30, 17, 0, 0, 0, time.UTC),
			loc:            jakarta,
			wantDay:        "2026-07-01",
			wantMonth:      "2026-07",
			wantDayStart:   time.Date(2026, 6, 30, 17, 0, 0, 0, time.UTC),
			wantDayReset:   time.Date(2026, 7, 1, 17, 0, 0, 0, time.UTC),
			wantMonthStart: time.Date(2026, 6, 30, 17, 0, 0, 0, time.UTC),
			wantMonthReset: time.Date(2026, 7, 31, 17, 0, 0, 0, time.UTC),
		},
		{
			name:           "berlin spring forward 23h day",
			now:            time.Date(2026, 3, 29, 0, 30, 0, 0, time.UTC),
			loc:            berlin,
			wantDay:        "2026-03-29",
			wantMonth:      "2026-03",
			wantDayStart:   time.Date(2026, 3, 28, 23, 0, 0, 0, time.UTC),
			wantDayReset:   time.Date(2026, 3, 29, 22, 0, 0, 0, time.UTC),
			wantMonthStart: time.Date(2026, 2, 28, 23, 0, 0, 0, time.UTC),
			wantMonthReset: time.Date(2026, 3, 31, 22, 0, 0, 0, time.UTC),
		},
		{
			name:           "berlin fall back 25h day",
			now:            time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC),
			loc:            berlin,
			wantDay:        "2026-10-25",
			wantMonth:      "2026-10",
			wantDayStart:   time.Date(2026, 10, 24, 22, 0, 0, 0, time.UTC),
			wantDayReset:   time.Date(2026, 10, 25, 23, 0, 0, 0, time.UTC),
			wantMonthStart: time.Date(2026, 9, 30, 22, 0, 0, 0, time.UTC),
			wantMonthReset: time.Date(2026, 10, 31, 23, 0, 0, 0, time.UTC),
		},
		{
			name:           "nil location defaults to UTC",
			now:            time.Date(2026, 12, 31, 23, 59, 0, 0, time.UTC),
			loc:            nil,
			wantDay:        "2026-12-31",
			wantMonth:      "2026-12",
			wantDayStart:   time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC),
			wantDayReset:   time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
			wantMonthStart: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			wantMonthReset: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := WindowFor(tc.now, tc.loc)
			if got.Day != tc.wantDay || got.Month != tc.wantMonth {
				t.Fatalf("WindowFor() day/month = (%s, %s), want (%s, %s)", got.Day, got.Month, tc.wantDay, tc.wantMonth)
			}
			if !got.DayStart.Equal(tc.wantDayStart) {
				t.Fatalf("DayStart = %s, want %s", got.DayStart, tc.wantDayStart)
			}
			if !got.DayReset.Equal(tc.wantDayReset) {
				t.Fatalf("DayReset = %s, want %s", got.DayReset, tc.wantDayReset)
			}
			if !got.MonthStart.Equal(tc.wantMonthStart) {
				t.Fatalf("MonthStart = %s, want %s", got.MonthStart, tc.wantMonthStart)
			}
			if !got.MonthReset.Equal(tc.wantMonthReset) {
				t.Fatalf("MonthReset = %s, want %s", got.MonthReset, tc.wantMonthReset)
			}
		})
	}

	if loc := ResolveLocation(""); loc != time.UTC {
		t.Fatalf("ResolveLocation empty = %v, want UTC", loc)
	}
	if loc := ResolveLocation("Not/A_Zone"); loc != time.UTC {
		t.Fatalf("ResolveLocation invalid = %v, want UTC", loc)
	}
	if loc := ResolveLocation("Asia/Jakarta"); loc.String() != "Asia/Jakarta" {
		t.Fatalf("ResolveLocation Asia/Jakarta = %v", loc)
	}
}

func TestLedgerDayRolloverInOwnerTimezoneAndDST(t *testing.T) {
	t.Parallel()

	jakarta := mustLoadLocation(t, "Asia/Jakarta")
	berlin := mustLoadLocation(t, "Europe/Berlin")

	prices := NewPriceRegistry()
	if err := prices.Put(&Price{
		ModelDefinitionID:            "primary",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  1_000_000,
		MicrosPerMillionOutputTokens: 1_000_000,
		EffectiveFrom:                time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		MaxReservationRate:           100,
	}); err != nil {
		t.Fatalf("prices.Put: %v", err)
	}

	t.Run("jakarta midnight rollover with monthly uncapped", func(t *testing.T) {
		t.Parallel()
		db := sqlitetest.OpenMigrated(t, Schema())
		ctx := t.Context()
		now := time.Date(2026, 6, 15, 16, 59, 0, 0, time.UTC)
		ledger, err := NewLedger(db, &LedgerOptions{
			Prices:           prices,
			Currency:         "USD",
			DailyCapMicros:   10_000,
			MonthlyCapMicros: 0,
			Location:         jakarta,
			Now:              func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("NewLedger: %v", err)
		}
		res, err := ledger.Reserve(ctx, &ReserveRequest{
			InvocationID:             "inv-jkt-1",
			Attempt:                  0,
			ModelDefinitionID:        "primary",
			KnownInputTokens:         5000,
			RequestedMaxOutputTokens: 5000,
		})
		if err != nil {
			t.Fatalf("Reserve before midnight: %v", err)
		}
		if res.WindowDay != "2026-06-15" {
			t.Fatalf("WindowDay = %q, want 2026-06-15", res.WindowDay)
		}
		_, err = ledger.Reserve(ctx, &ReserveRequest{
			InvocationID:             "inv-jkt-2",
			Attempt:                  0,
			ModelDefinitionID:        "primary",
			KnownInputTokens:         1000,
			RequestedMaxOutputTokens: 1000,
		})
		refusal, ok := BudgetRefusalOf(err)
		if !ok || refusal.Reason != RefusalReasonDaily || refusal.LimitMicros != 10_000 {
			t.Fatalf("refusal = (%+v, %v), err = %v", refusal, ok, err)
		}
		wantReset := time.Date(2026, 6, 15, 17, 0, 0, 0, time.UTC)
		if !refusal.ResetsAt.Equal(wantReset) {
			t.Fatalf("ResetsAt = %s, want %s", refusal.ResetsAt, wantReset)
		}

		now = wantReset
		resNext, err := ledger.Reserve(ctx, &ReserveRequest{
			InvocationID:             "inv-jkt-3",
			Attempt:                  0,
			ModelDefinitionID:        "primary",
			KnownInputTokens:         5000,
			RequestedMaxOutputTokens: 5000,
		})
		if err != nil {
			t.Fatalf("Reserve after Jakarta midnight: %v", err)
		}
		if resNext.WindowDay != "2026-06-16" {
			t.Fatalf("WindowDay after rollover = %q, want 2026-06-16", resNext.WindowDay)
		}
	})

	t.Run("berlin spring-forward and fall-back DST rollovers", func(t *testing.T) {
		t.Parallel()
		db := sqlitetest.OpenMigrated(t, Schema())
		ctx := t.Context()
		now := time.Date(2026, 3, 29, 21, 59, 0, 0, time.UTC)
		ledger, err := NewLedger(db, &LedgerOptions{
			Prices:           prices,
			Currency:         "USD",
			DailyCapMicros:   10_000,
			MonthlyCapMicros: 0,
			Location:         berlin,
			Now:              func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("NewLedger: %v", err)
		}
		if _, err := ledger.Reserve(ctx, &ReserveRequest{
			InvocationID:             "inv-dst-spring-1",
			Attempt:                  0,
			ModelDefinitionID:        "primary",
			KnownInputTokens:         5000,
			RequestedMaxOutputTokens: 5000,
		}); err != nil {
			t.Fatalf("Reserve spring-forward day: %v", err)
		}
		_, err = ledger.Reserve(ctx, &ReserveRequest{
			InvocationID:             "inv-dst-spring-2",
			Attempt:                  0,
			ModelDefinitionID:        "primary",
			KnownInputTokens:         1000,
			RequestedMaxOutputTokens: 1000,
		})
		refusal, ok := BudgetRefusalOf(err)
		wantSpringReset := time.Date(2026, 3, 29, 22, 0, 0, 0, time.UTC)
		if !ok || !refusal.ResetsAt.Equal(wantSpringReset) {
			t.Fatalf("spring-forward ResetsAt = %s (ok=%v), want %s", refusal.ResetsAt, ok, wantSpringReset)
		}

		now = wantSpringReset
		if res, err := ledger.Reserve(ctx, &ReserveRequest{
			InvocationID:             "inv-dst-spring-3",
			Attempt:                  0,
			ModelDefinitionID:        "primary",
			KnownInputTokens:         5000,
			RequestedMaxOutputTokens: 5000,
		}); err != nil || res.WindowDay != "2026-03-30" {
			t.Fatalf("spring-forward rollover = (%+v, %v), want 2026-03-30", res, err)
		}

		now = time.Date(2026, 10, 25, 22, 59, 0, 0, time.UTC)
		if _, err := ledger.Reserve(ctx, &ReserveRequest{
			InvocationID:             "inv-dst-fall-1",
			Attempt:                  0,
			ModelDefinitionID:        "primary",
			KnownInputTokens:         5000,
			RequestedMaxOutputTokens: 5000,
		}); err != nil {
			t.Fatalf("Reserve fall-back day: %v", err)
		}
		_, err = ledger.Reserve(ctx, &ReserveRequest{
			InvocationID:             "inv-dst-fall-2",
			Attempt:                  0,
			ModelDefinitionID:        "primary",
			KnownInputTokens:         1000,
			RequestedMaxOutputTokens: 1000,
		})
		refusal, ok = BudgetRefusalOf(err)
		wantFallReset := time.Date(2026, 10, 25, 23, 0, 0, 0, time.UTC)
		if !ok || !refusal.ResetsAt.Equal(wantFallReset) {
			t.Fatalf("fall-back ResetsAt = %s (ok=%v), want %s", refusal.ResetsAt, ok, wantFallReset)
		}

		now = wantFallReset
		if res, err := ledger.Reserve(ctx, &ReserveRequest{
			InvocationID:             "inv-dst-fall-3",
			Attempt:                  0,
			ModelDefinitionID:        "primary",
			KnownInputTokens:         5000,
			RequestedMaxOutputTokens: 5000,
		}); err != nil || res.WindowDay != "2026-10-26" {
			t.Fatalf("fall-back rollover = (%+v, %v), want 2026-10-26", res, err)
		}
	})
}

func TestLedgerTypedBudgetRefusalsAllReasons(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	jakarta := mustLoadLocation(t, "Asia/Jakarta")
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	bounds := WindowFor(now, jakarta)

	prices := NewPriceRegistry()
	if err := prices.Put(&Price{
		ModelDefinitionID:            "primary",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  1_000_000,
		MicrosPerMillionOutputTokens: 1_000_000,
		EffectiveFrom:                time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		MaxReservationRate:           100,
	}); err != nil {
		t.Fatalf("prices.Put: %v", err)
	}

	newLedger := func(t *testing.T, opts LedgerOptions) *Ledger {
		t.Helper()
		db := sqlitetest.OpenMigrated(t, Schema())
		opts.Prices = prices
		opts.Currency = "USD"
		opts.Location = jakarta
		opts.Now = func() time.Time { return now }
		l, err := NewLedger(db, &opts)
		if err != nil {
			t.Fatalf("NewLedger: %v", err)
		}
		return l
	}

	t.Run("daily", func(t *testing.T) {
		t.Parallel()
		l := newLedger(t, LedgerOptions{DailyCapMicros: 5000})
		_, err := l.Reserve(ctx, &ReserveRequest{
			InvocationID:             "r-daily",
			ModelDefinitionID:        "primary",
			KnownInputTokens:         3000,
			RequestedMaxOutputTokens: 3000,
		})
		if !fault.HasCode(err, ErrorCodeBudgetExceeded) || !errors.Is(err, ErrBudgetExceeded) {
			t.Fatalf("err = %v, want ErrorCodeBudgetExceeded", err)
		}
		got, ok := BudgetRefusalOf(err)
		if !ok || got.Reason != RefusalReasonDaily || got.LimitMicros != 5000 || !got.ResetsAt.Equal(bounds.DayReset) {
			t.Fatalf("refusal = (%+v, %v)", got, ok)
		}
	})

	t.Run("monthly", func(t *testing.T) {
		t.Parallel()
		l := newLedger(t, LedgerOptions{DailyCapMicros: 50_000, MonthlyCapMicros: 5000})
		_, err := l.Reserve(ctx, &ReserveRequest{
			InvocationID:             "r-monthly",
			ModelDefinitionID:        "primary",
			KnownInputTokens:         3000,
			RequestedMaxOutputTokens: 3000,
		})
		if !fault.HasCode(err, ErrorCodeBudgetExceeded) {
			t.Fatalf("err = %v, want ErrorCodeBudgetExceeded", err)
		}
		got, ok := BudgetRefusalOf(err)
		if !ok || got.Reason != RefusalReasonMonthly || got.LimitMicros != 5000 || !got.ResetsAt.Equal(bounds.MonthReset) {
			t.Fatalf("refusal = (%+v, %v)", got, ok)
		}
	})

	t.Run("principal", func(t *testing.T) {
		t.Parallel()
		l := newLedger(t, LedgerOptions{
			DailyCapMicros: 100_000,
			PrincipalCaps:  map[string]int64{string(principal.ClassPublic): 1000},
		})
		_, err := l.Reserve(ctx, &ReserveRequest{
			InvocationID:             "r-principal",
			ModelDefinitionID:        "primary",
			PrincipalID:              "guest-1",
			PrincipalClass:           string(principal.ClassPublic),
			KnownInputTokens:         800,
			RequestedMaxOutputTokens: 500,
		})
		if !fault.HasCode(err, ErrorCodeBudgetExceeded) {
			t.Fatalf("err = %v, want ErrorCodeBudgetExceeded", err)
		}
		got, ok := BudgetRefusalOf(err)
		if !ok || got.Reason != RefusalReasonPrincipal || !got.ResetsAt.Equal(bounds.DayReset) {
			t.Fatalf("refusal = (%+v, %v)", got, ok)
		}
	})

	t.Run("pool", func(t *testing.T) {
		t.Parallel()
		l := newLedger(t, LedgerOptions{
			DailyCapMicros: 100_000,
			Pools:          &PoolCaps{ProactiveDailyMicros: 4000},
		})
		_, err := l.Reserve(ctx, &ReserveRequest{
			InvocationID:             "r-pool",
			ModelDefinitionID:        "primary",
			BudgetPool:               PoolProactive,
			KnownInputTokens:         3000,
			RequestedMaxOutputTokens: 3000,
		})
		if !fault.HasCode(err, ErrorCodePoolBudgetExceeded) {
			t.Fatalf("err = %v, want ErrorCodePoolBudgetExceeded", err)
		}
		got, ok := BudgetRefusalOf(err)
		if !ok || got.Reason != RefusalReasonPool || got.LimitMicros != 4000 || !got.ResetsAt.Equal(bounds.DayReset) {
			t.Fatalf("refusal = (%+v, %v)", got, ok)
		}
	})

	t.Run("scope", func(t *testing.T) {
		t.Parallel()
		l := newLedger(t, LedgerOptions{DailyCapMicros: 100_000})
		if err := l.SetScopeCap(ctx, "goal:g1", 3000); err != nil {
			t.Fatalf("SetScopeCap: %v", err)
		}
		_, err := l.Reserve(ctx, &ReserveRequest{
			InvocationID:             "r-scope",
			ModelDefinitionID:        "primary",
			ScopeKey:                 "goal:g1",
			KnownInputTokens:         2000,
			RequestedMaxOutputTokens: 2000,
		})
		if !fault.HasCode(err, ErrorCodeScopeBudgetExceeded) {
			t.Fatalf("err = %v, want ErrorCodeScopeBudgetExceeded", err)
		}
		got, ok := BudgetRefusalOf(err)
		if !ok || got.Reason != RefusalReasonScope || got.LimitMicros != 3000 || !got.ResetsAt.IsZero() {
			t.Fatalf("refusal = (%+v, %v)", got, ok)
		}
	})
}

func TestFormatBudgetRefusalText(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		reason      RefusalReason
		limitMicros int64
		provider    string
		want        string
	}{
		{
			name:        "daily whole dollars",
			reason:      RefusalReasonDaily,
			limitMicros: 10_000_000,
			provider:    "OpenAI",
			want:        "Today's $10 limit is reached. Nothing more goes to OpenAI until midnight unless you allow it.",
		},
		{
			name:        "daily fractional cents fallback provider",
			reason:      RefusalReasonDaily,
			limitMicros: 10_500_000,
			provider:    "",
			want:        "Today's $10.50 limit is reached. Nothing more goes to your AI provider until midnight unless you allow it.",
		},
		{
			name:        "daily sub-cent micros",
			reason:      RefusalReasonDaily,
			limitMicros: 1_500,
			provider:    "OpenAI",
			want:        "Today's $0.0015 limit is reached. Nothing more goes to OpenAI until midnight unless you allow it.",
		},
		{
			name:        "monthly",
			reason:      RefusalReasonMonthly,
			limitMicros: 50_000_000,
			provider:    "Anthropic",
			want:        "This month's $50 limit is reached. Nothing more goes to Anthropic until next month unless you allow it.",
		},
		{
			name:        "principal",
			reason:      RefusalReasonPrincipal,
			limitMicros: 0,
			provider:    "OpenAI",
			want:        "A spending limit stopped this. You can adjust limits in Settings, Budget.",
		},
		{
			name:        "pool",
			reason:      RefusalReasonPool,
			limitMicros: 1_000_000,
			provider:    "OpenAI",
			want:        "A spending limit stopped this. You can adjust limits in Settings, Budget.",
		},
		{
			name:        "scope",
			reason:      RefusalReasonScope,
			limitMicros: 2_000_000,
			provider:    "OpenAI",
			want:        "A spending limit stopped this. You can adjust limits in Settings, Budget.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := FormatBudgetRefusalText(tc.reason, tc.limitMicros, tc.provider)
			if got != tc.want {
				t.Fatalf("FormatBudgetRefusalText() = %q, want %q", got, tc.want)
			}
			if strings.TrimSpace(got) == "" {
				t.Fatal("expected non-empty refusal text")
			}
		})
	}
}
