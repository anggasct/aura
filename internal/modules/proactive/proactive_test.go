package proactive_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/usage"
)

type recordingNotifier struct {
	mu       sync.Mutex
	requests []*proactive.NotifyRequest
}

func (n *recordingNotifier) Notify(_ context.Context, req *proactive.NotifyRequest) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	cp := *req
	n.requests = append(n.requests, &cp)
	return fmt.Sprintf("bc_%d", len(n.requests)), nil
}

func (n *recordingNotifier) count() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.requests)
}

func (n *recordingNotifier) all() []*proactive.NotifyRequest {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]*proactive.NotifyRequest, len(n.requests))
	copy(out, n.requests)
	return out
}

type staticSource struct {
	name string
	mu   sync.Mutex
	obs  []proactive.Observation
	err  error
}

func (s *staticSource) Name() string { return s.name }

func (s *staticSource) Observe(_ context.Context, _ time.Time) ([]proactive.Observation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	out := make([]proactive.Observation, len(s.obs))
	copy(out, s.obs)
	return out, nil
}

func (s *staticSource) set(obs []proactive.Observation, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.obs = obs
	s.err = err
}

type recordingJudgment struct {
	mu       sync.Mutex
	requests []*proactive.JudgmentRequest
	reply    string
	err      error
}

func (j *recordingJudgment) RunReadOnly(_ context.Context, req *proactive.JudgmentRequest) (string, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	cp := *req
	j.requests = append(j.requests, &cp)
	if j.err != nil {
		return "", j.err
	}
	return j.reply, nil
}

func (j *recordingJudgment) calls() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.requests)
}

type staticWebWatcher struct {
	text string
	err  error
}

func (w *staticWebWatcher) FetchText(_ context.Context, _ string) (string, error) {
	return w.text, w.err
}

type staticDest struct{ alias string }

func (d staticDest) DefaultDestination(_ context.Context) (string, error) { return d.alias, nil }

func newProactiveHarness(t *testing.T, now *time.Time, sources []proactive.Source, judge proactive.JudgmentRunner, web proactive.WebWatcher, ledgerOpts *usage.LedgerOptions) (*proactive.Module, *recordingNotifier, *usage.Ledger) {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, usage.Schema(), proactive.Schema())
	var ledger *usage.Ledger
	if ledgerOpts != nil {
		prices := usage.NewPriceRegistry()
		if err := prices.Put(&usage.Price{
			ModelDefinitionID:            "primary",
			Currency:                     "USD",
			MicrosPerMillionInputTokens:  1000000000,
			MicrosPerMillionOutputTokens: 1000000000,
			MaxReservationRate:           100,
			EffectiveFrom:                time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		}); err != nil {
			t.Fatalf("put price: %v", err)
		}
		opts := *ledgerOpts
		opts.Prices = prices
		opts.Currency = "USD"
		opts.Now = func() time.Time { return *now }
		var err error
		ledger, err = usage.NewLedger(db, &opts)
		if err != nil {
			t.Fatalf("new ledger: %v", err)
		}
	}
	notifier := &recordingNotifier{}
	cfg := proactive.Default()
	cfg.Enabled = true
	cfg.DestinationAlias = "owner_tg"
	cfg.CheckInterval = configkit.Duration(30 * time.Minute)
	var budget proactive.BudgetLedger
	if ledger != nil {
		budget = ledger
	}
	mod, err := proactive.New(&proactive.ModuleDeps{
		Config:           cfg,
		DB:               db,
		Notifier:         notifier,
		OwnerDestination: staticDest{alias: "owner_tg"},
		Budget:           budget,
		Judgment:         judge,
		Web:              web,
		Sources:          sources,
		Now:              func() time.Time { return *now },
	})
	if err != nil {
		t.Fatalf("new proactive module: %v", err)
	}
	return mod, notifier, ledger
}

func TestPeriodicCheckSilentWhenNothingChanged(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	src := &staticSource{name: proactive.SourceApprovals}
	mod, notifier, _ := newProactiveHarness(t, &now, []proactive.Source{src}, nil, nil, nil)

	if err := mod.Service().Tick(t.Context()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if notifier.count() != 0 {
		t.Fatalf("notifications = %d, want 0", notifier.count())
	}
	logs, err := mod.Service().ListCheckLogs(t.Context(), 10)
	if err != nil {
		t.Fatalf("list logs: %v", err)
	}
	if len(logs) != 1 {
		t.Fatalf("logs = %d, want 1", len(logs))
	}
	if logs[0].Outcome != proactive.OutcomeSilent {
		t.Fatalf("outcome = %q, want %q", logs[0].Outcome, proactive.OutcomeSilent)
	}
}

func TestPeriodicCheckBundlesDedupsSuppressesAndAppliesUrgentRules(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	approvals := &staticSource{
		name: proactive.SourceApprovals,
		obs: []proactive.Observation{
			{
				Source:     proactive.SourceApprovals,
				ExternalID: "ap-1",
				Category:   "approval",
				StateKey:   "pending",
				Priority:   proactive.PriorityWarning,
				Title:      "Pending shell approval",
				Summary:    "Waiting for decision",
				OccurredAt: now,
			},
			{
				Source:     proactive.SourceApprovals,
				ExternalID: "ap-noise",
				Category:   "approval",
				StateKey:   "pending",
				Priority:   proactive.PriorityInfo,
				Title:      "Noisy digest item",
				Summary:    "Ignore this forever",
				OccurredAt: now,
			},
		},
	}
	email := &staticSource{
		name: proactive.SourceEmail,
		obs: []proactive.Observation{
			{
				Source:     proactive.SourceEmail,
				ExternalID: "mail-1",
				Category:   "email",
				StateKey:   "received",
				Priority:   proactive.PriorityInfo,
				Title:      "From Mom: Flight landed",
				Summary:    "Call me when free",
				OccurredAt: now,
				Untrusted:  true,
			},
		},
	}
	mod, notifier, _ := newProactiveHarness(t, &now, []proactive.Source{approvals, email}, nil, nil, nil)

	urgentRules := []proactive.UrgentRule{{Source: proactive.SourceEmail, Contains: "Mom"}}
	if _, err := mod.Service().Configure(t.Context(), &proactive.ConfigureInput{UrgentRules: &urgentRules}); err != nil {
		t.Fatalf("configure urgent rules: %v", err)
	}
	if _, err := mod.Service().AddSuppression(t.Context(), "", "", "Noisy digest", proactive.MatchTypeContains, "owner muted"); err != nil {
		t.Fatalf("add suppression: %v", err)
	}

	if err := mod.Service().Tick(t.Context()); err != nil {
		t.Fatalf("first tick: %v", err)
	}
	sent := notifier.all()
	if len(sent) != 2 {
		t.Fatalf("notifications = %d, want 2 (1 urgent + 1 regular bundle)", len(sent))
	}
	if sent[0].Priority != proactive.PriorityUrgent || !sent[0].Tainted || !strings.Contains(sent[0].Body, "From Mom") {
		t.Fatalf("urgent notification mismatch: %+v", sent[0])
	}
	if sent[1].Priority != proactive.PriorityWarning || sent[1].Tainted || strings.Contains(sent[1].Body, "Noisy digest") {
		t.Fatalf("regular notification mismatch: %+v", sent[1])
	}

	now = now.Add(31 * time.Minute)
	if err := mod.Service().Tick(t.Context()); err != nil {
		t.Fatalf("second tick: %v", err)
	}
	if notifier.count() != 2 {
		t.Fatalf("second tick with unchanged findings sent duplicate notifications: %d", notifier.count())
	}
}

func TestMorningBriefFiresOncePerLocalDayWithoutReplayStorm(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 0, 30, 0, 0, time.UTC)
	approvals := &staticSource{
		name: proactive.SourceApprovals,
		obs: []proactive.Observation{
			{Source: proactive.SourceApprovals, ExternalID: "a1", Category: "approval", Priority: proactive.PriorityInfo, Title: "Review PR", OccurredAt: now},
		},
	}
	judge := &recordingJudgment{reply: "Good morning! 1 pending approval to review."}
	mod, notifier, _ := newProactiveHarness(t, &now, []proactive.Source{approvals}, judge, nil, nil)

	tz := "Asia/Jakarta"
	morning := "07:30"
	topics := []string{"engineering", "approvals"}
	if _, err := mod.Service().Configure(t.Context(), &proactive.ConfigureInput{
		Timezone:         &tz,
		MorningBriefTime: &morning,
		BriefTopics:      &topics,
	}); err != nil {
		t.Fatalf("configure brief: %v", err)
	}

	if err := mod.Service().Tick(t.Context()); err != nil {
		t.Fatalf("first tick: %v", err)
	}
	if judge.calls() != 1 {
		t.Fatalf("brief judge calls = %d, want 1", judge.calls())
	}
	foundBrief := false
	for _, n := range notifier.all() {
		if n.Title == "Morning Brief" && strings.Contains(n.Body, "Good morning") {
			foundBrief = true
		}
	}
	if !foundBrief {
		t.Fatalf("morning brief was not delivered")
	}

	now = now.Add(2 * time.Hour)
	if err := mod.Service().Tick(t.Context()); err != nil {
		t.Fatalf("second tick same day: %v", err)
	}
	if judge.calls() != 1 {
		t.Fatalf("brief re-fired on same day: judge calls = %d", judge.calls())
	}
}

func TestConditionalTriggerRuleFirstAndLLMSecondAndOneOff(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	web := &staticWebWatcher{text: "GPU price is now $420 USD"}
	judge := &recordingJudgment{reply: `{"match": true, "reason": "price is a great deal"}`}
	mod, notifier, _ := newProactiveHarness(t, &now, nil, judge, web, nil)

	tr1, err := mod.Service().AddTrigger(t.Context(), &proactive.AddTriggerInput{
		Name:     "Price Drop",
		Kind:     proactive.TriggerKindOneOff,
		Source:   proactive.SourceWeb,
		Priority: proactive.PriorityWarning,
		Condition: proactive.Condition{
			URL: "https://example.com/gpu",
			Predicates: []proactive.Predicate{
				{Field: "body", Op: "lt", Value: "500"},
			},
			Message: "GPU dropped under $500",
		},
	})
	if err != nil {
		t.Fatalf("add deterministic trigger: %v", err)
	}

	if _, err := mod.Service().RunNow(t.Context(), proactive.CheckKindPeriodic); err != nil {
		t.Fatalf("run now deterministic: %v", err)
	}
	if judge.calls() != 0 {
		t.Fatalf("deterministic trigger called LLM %d times, want 0", judge.calls())
	}
	if notifier.count() != 1 || !notifier.all()[0].Tainted {
		t.Fatalf("expected 1 tainted notification, got %+v", notifier.all())
	}
	reloaded, err := mod.Store().GetTrigger(t.Context(), tr1.ID)
	if err != nil {
		t.Fatalf("reload trigger: %v", err)
	}
	if reloaded.State != proactive.TriggerStateFired || reloaded.FireCount != 1 {
		t.Fatalf("one_off trigger state=%q fire_count=%d, want fired/1", reloaded.State, reloaded.FireCount)
	}

	if _, err := mod.Service().AddTrigger(t.Context(), &proactive.AddTriggerInput{
		Name:     "Semantic Deal Check",
		Kind:     proactive.TriggerKindConditional,
		Source:   proactive.SourceWeb,
		Priority: proactive.PriorityInfo,
		Condition: proactive.Condition{
			URL:         "https://example.com/gpu",
			JudgePrompt: "Notify if this is an unusually good GPU deal.",
		},
	}); err != nil {
		t.Fatalf("add semantic trigger: %v", err)
	}
	if _, err := mod.Service().RunNow(t.Context(), proactive.CheckKindPeriodic); err != nil {
		t.Fatalf("run now semantic: %v", err)
	}
	if judge.calls() != 1 {
		t.Fatalf("semantic trigger judge calls = %d, want 1", judge.calls())
	}
}

func TestBudgetExhaustionPausesWithSingleNoticeAndLeavesChatUnaffected(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	judge := &recordingJudgment{reply: "Brief"}
	mod, notifier, ledger := newProactiveHarness(t, &now, nil, judge, nil, &usage.LedgerOptions{
		DailyCapMicros:   10000,
		MonthlyCapMicros: 100000,
		Pools: &usage.PoolCaps{
			ProactiveDailyMicros:   2000,
			ProactiveMonthlyMicros: 20000,
		},
	})

	if _, err := ledger.Reserve(t.Context(), &usage.ReserveRequest{
		InvocationID:             "pre-spend",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		BudgetPool:               usage.PoolProactive,
		KnownInputTokens:         2,
		RequestedMaxOutputTokens: 0,
	}); err != nil {
		t.Fatalf("exhaust proactive pool: %v", err)
	}

	log1, err := mod.Service().RunNow(t.Context(), proactive.CheckKindMorningBrief)
	if err != nil {
		t.Fatalf("first brief at cap: %v", err)
	}
	if log1.Outcome != proactive.OutcomeBudgetPaused {
		t.Fatalf("outcome = %q, want %q", log1.Outcome, proactive.OutcomeBudgetPaused)
	}
	if judge.calls() != 0 {
		t.Fatalf("LLM should not be called when proactive budget exhausted")
	}
	if notifier.count() != 1 || !strings.Contains(notifier.all()[0].Title, "Budget") {
		t.Fatalf("expected exactly 1 budget notice, got %+v", notifier.all())
	}

	if _, err := mod.Service().RunNow(t.Context(), proactive.CheckKindMorningBrief); err != nil {
		t.Fatalf("second brief at cap: %v", err)
	}
	if notifier.count() != 1 {
		t.Fatalf("budget notice sent more than once in same window: %d", notifier.count())
	}

	if _, err := ledger.Reserve(t.Context(), &usage.ReserveRequest{
		InvocationID:             "chat-still-works",
		Attempt:                  1,
		ModelDefinitionID:        "primary",
		BudgetPool:               usage.PoolChat,
		KnownInputTokens:         3,
		RequestedMaxOutputTokens: 0,
	}); err != nil {
		t.Fatalf("chat must remain unaffected: %v", err)
	}

	if _, err := mod.Service().SetBudget(t.Context(), 5000, 20000); err != nil {
		t.Fatalf("raise proactive budget: %v", err)
	}
	log3, err := mod.Service().RunNow(t.Context(), proactive.CheckKindMorningBrief)
	if err != nil {
		t.Fatalf("brief after raising budget: %v", err)
	}
	if log3.Outcome != proactive.OutcomeNotified || judge.calls() != 1 {
		t.Fatalf("expected brief to resume after cap raised, got outcome=%q judge_calls=%d", log3.Outcome, judge.calls())
	}
}

func TestSourceFailureAlertsOnlyWhenPersistent(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	src := &staticSource{name: proactive.SourceEmail, err: errors.New("imap timeout")}
	mod, notifier, _ := newProactiveHarness(t, &now, []proactive.Source{src}, nil, nil, nil)

	for i := range 2 {
		now = now.Add(time.Minute)
		if _, err := mod.Service().RunNow(t.Context(), proactive.CheckKindPeriodic); err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
		if notifier.count() != 0 {
			t.Fatalf("transient failure %d should stay quiet, got %d notices", i+1, notifier.count())
		}
	}

	now = now.Add(time.Minute)
	if _, err := mod.Service().RunNow(t.Context(), proactive.CheckKindPeriodic); err != nil {
		t.Fatalf("run 3: %v", err)
	}
	if notifier.count() != 1 || !strings.Contains(notifier.all()[0].Body, "unreachable") {
		t.Fatalf("persistent failure should alert once, got %+v", notifier.all())
	}

	now = now.Add(time.Minute)
	if _, err := mod.Service().RunNow(t.Context(), proactive.CheckKindPeriodic); err != nil {
		t.Fatalf("run 4: %v", err)
	}
	if notifier.count() != 1 {
		t.Fatalf("persistent failure alerted twice without recovery: %d", notifier.count())
	}

	src.set(nil, nil)
	now = now.Add(time.Minute)
	if _, err := mod.Service().RunNow(t.Context(), proactive.CheckKindPeriodic); err != nil {
		t.Fatalf("recovery run: %v", err)
	}
}

func TestConfigValidationAndCatalogContract(t *testing.T) {
	t.Parallel()
	cfg := proactive.Default()
	if cfg.Enabled {
		t.Fatal("proactive must be disabled by default")
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected un-decoded default config with empty timezone to fail validation")
	}
	cfg.Timezone = "UTC"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("resolved default config invalid: %v", err)
	}
	bad := cfg
	bad.MorningBriefTime = "25:99"
	if err := bad.Validate(); err == nil {
		t.Fatal("expected invalid morning_brief_time to fail")
	}
	badTZ := cfg
	badTZ.Timezone = "Not/A_Zone"
	if err := badTZ.Validate(); err == nil {
		t.Fatal("expected invalid timezone to fail")
	}

	cat := proactive.Catalog()
	if cat.Group.Name != proactive.GroupName || len(cat.Descriptors) != 9 {
		t.Fatalf("unexpected catalog group=%q count=%d", cat.Group.Name, len(cat.Descriptors))
	}
	rawCond, err := json.Marshal(proactive.Condition{Predicates: []proactive.Predicate{{Field: "title", Op: "contains", Value: "urgent"}}})
	if err != nil || len(rawCond) == 0 {
		t.Fatalf("marshal condition: %v", err)
	}
	if !fault.HasCode(fault.New(proactive.ErrorCodeInvalidArgument, "x"), proactive.ErrorCodeInvalidArgument) {
		t.Fatal("fault code check failed")
	}
}
