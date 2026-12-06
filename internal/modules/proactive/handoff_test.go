package proactive

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/usage"
)

type handoffTestNotifier struct {
	calls []*NotifyRequest
}

func (n *handoffTestNotifier) Notify(_ context.Context, req *NotifyRequest) (string, error) {
	n.calls = append(n.calls, req)
	return "bc-1", nil
}

type handoffTestSource struct {
	name string
	obs  []Observation
}

func (s *handoffTestSource) Name() string { return s.name }

func (s *handoffTestSource) Observe(context.Context, time.Time) ([]Observation, error) {
	return slices.Clone(s.obs), nil
}

type handoffTestJudgment struct {
	seen  []*JudgmentRequest
	reply string
	err   error
}

func (j *handoffTestJudgment) RunReadOnly(_ context.Context, req *JudgmentRequest) (string, error) {
	j.seen = append(j.seen, req)
	if j.err != nil {
		return "", j.err
	}
	return j.reply, nil
}

func TestStep63MigrationAppendsGoalsSource(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "v59.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	v59 := []sqlite.Migration{{Version: schemaStepVersion, Owner: "proactive", SQL: schemaStep59SQL}}
	if err := sqlite.Migrate(ctx, db, v59); err != nil {
		t.Fatalf("migrate to step 59: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO proactive_state (id, enabled_sources_json, updated_at)
		VALUES (1, '["approvals","email"]', ?)`, now,
	); err != nil {
		t.Fatalf("seed v59 proactive_state: %v", err)
	}
	v63 := []sqlite.Migration{
		{Version: schemaStepVersion, Owner: "proactive", SQL: schemaStep59SQL},
		{Version: goalsHandoffStepVersion, Owner: "proactive", SQL: schemaStep63SQL},
	}
	if err := sqlite.Migrate(ctx, db, v63); err != nil {
		t.Fatalf("migrate to step 63: %v", err)
	}
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.LoadState(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(st.EnabledSources, SourceGoals) {
		t.Fatalf("enabled sources = %v, want %q included", st.EnabledSources, SourceGoals)
	}
}

func TestConsumerHandoffTriggersEdgeDedupeCASAndDisabledProactive(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schema())
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	notifier := &handoffTestNotifier{}
	emailSrc := &handoffTestSource{
		name: SourceEmail,
		obs: []Observation{{
			Source:     SourceEmail,
			ExternalID: "msg-1",
			Category:   "email",
			StateKey:   "v1",
			Priority:   PriorityInfo,
			Title:      "Vendor quote arrived",
			Summary:    "Price is $450",
			OccurredAt: now,
			Untrusted:  true,
		}},
	}
	cfg := Default()
	cfg.Enabled = false
	svc, err := NewService(&ServiceDeps{
		Config:   cfg,
		Store:    store,
		Notifier: notifier,
		Sources:  []Source{emailSrc},
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.AddTrigger(ctx, &AddTriggerInput{
		Name:         "Missing consumer",
		Kind:         TriggerKindConditional,
		Source:       SourceEmail,
		DeliveryMode: TriggerDeliveryHandoff,
		Condition: Condition{
			Predicates: []Predicate{{Field: "title", Op: "contains", Value: "quote"}},
		},
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("handoff trigger without consumer_ref err = %v, want %s", err, ErrorCodeInvalidArgument)
	}

	tr, err := svc.AddTrigger(ctx, &AddTriggerInput{
		Name:         "Watch vendor quote",
		Kind:         TriggerKindConditional,
		Source:       SourceEmail,
		ConsumerRef:  "goal:g1",
		DeliveryMode: TriggerDeliveryHandoff,
		Condition: Condition{
			Predicates: []Predicate{{Field: "title", Op: "contains", Value: "quote"}},
		},
	})
	if err != nil {
		t.Fatalf("AddTrigger: %v", err)
	}

	if _, err := svc.UpdateTrigger(ctx, &UpdateTriggerInput{ID: tr.ID, Action: "pause"}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("UpdateTrigger on consumer-owned trigger err = %v, want %s", err, ErrorCodeInvalidArgument)
	}

	count, err := svc.EvaluateConsumerTriggers(ctx, "goal:", now)
	if err != nil {
		t.Fatalf("EvaluateConsumerTriggers 1: %v", err)
	}
	if count != 1 {
		t.Fatalf("first evaluation handoffs = %d, want 1", count)
	}
	if len(notifier.calls) != 0 {
		t.Fatalf("expected zero broadcast notifications for handoff trigger, got %d", len(notifier.calls))
	}

	pending, err := svc.ListPendingHandoffs(ctx, "goal:", 10)
	if err != nil || len(pending) != 1 {
		t.Fatalf("ListPendingHandoffs = %+v, %v", pending, err)
	}
	if pending[0].TriggerID != tr.ID || pending[0].ConsumerRef != "goal:g1" || !pending[0].Untrusted || pending[0].FireCount != 1 {
		t.Fatalf("unexpected handoff row: %+v", pending[0])
	}

	now = now.Add(time.Minute)
	count, err = svc.EvaluateConsumerTriggers(ctx, "goal:", now)
	if err != nil {
		t.Fatalf("EvaluateConsumerTriggers 2 (same state): %v", err)
	}
	if count != 0 {
		t.Fatalf("unchanged observation state must suppress repeat handoff, got %d", count)
	}
	reloaded, err := store.GetTrigger(ctx, tr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.LastEvaluatedAt.Equal(now) {
		t.Fatalf("last_evaluated_at = %v, want %v", reloaded.LastEvaluatedAt, now)
	}

	if err := svc.AckHandoff(ctx, pending[0].ID, now); err != nil {
		t.Fatalf("AckHandoff: %v", err)
	}
	pending, err = svc.ListPendingHandoffs(ctx, "goal:", 10)
	if err != nil || len(pending) != 0 {
		t.Fatalf("after AckHandoff pending = %d, %v; want 0", len(pending), err)
	}

	emailSrc.obs[0].StateKey = "v2"
	now = now.Add(time.Minute)
	count, err = svc.EvaluateConsumerTriggers(ctx, "goal:", now)
	if err != nil || count != 1 {
		t.Fatalf("changed observation state handoffs = %d, %v; want 1", count, err)
	}

	if err := svc.PauseTriggersByConsumer(ctx, "goal:g1"); err != nil {
		t.Fatalf("PauseTriggersByConsumer: %v", err)
	}
	staleTrigger := *reloaded
	staleTrigger.FireCount = 99
	staleTrigger.LastStateKey = "v3"
	staleTrigger.UpdatedAt = now.Add(time.Minute)
	advanced, err := store.AdvanceTriggerEvaluationCAS(ctx, &staleTrigger, &TriggerHandoff{
		ID:          "hnd_phantom",
		TriggerID:   tr.ID,
		ConsumerRef: "goal:g1",
		FireCount:   99,
		FiredAt:     now.Add(time.Minute),
		Payload:     json.RawMessage(`{"phantom":true}`),
	})
	if err != nil {
		t.Fatalf("AdvanceTriggerEvaluationCAS: %v", err)
	}
	if advanced {
		t.Fatal("expected CAS to reject stale evaluation after PauseTriggersByConsumer")
	}
	pending, err = svc.ListPendingHandoffs(ctx, "goal:", 10)
	if err != nil || len(pending) != 1 {
		t.Fatalf("phantom handoff must not be inserted, pending = %+v", pending)
	}

	if err := svc.ResumeTriggersByConsumer(ctx, "goal:g1"); err != nil {
		t.Fatalf("ResumeTriggersByConsumer: %v", err)
	}
	if err := svc.DeleteTriggersByConsumer(ctx, "goal:g1"); err != nil {
		t.Fatalf("DeleteTriggersByConsumer: %v", err)
	}
	afterDelete, err := store.GetTrigger(ctx, tr.ID)
	if err != nil || afterDelete.State != TriggerStateDeleted {
		t.Fatalf("after DeleteTriggersByConsumer state = %+v, %v", afterDelete, err)
	}
}

func TestConsumerTriggerJudgePropagatesScopeKeyAndIsolatesScopeBudget(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schema())
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC)
	notifier := &handoffTestNotifier{}
	judge := &handoffTestJudgment{err: fault.New(usage.ErrorCodeScopeBudgetExceeded, "goal cap reached")}
	goalsSrc := &handoffTestSource{
		name: SourceGoals,
		obs: []Observation{{
			Source:     SourceGoals,
			ExternalID: "goal:g2",
			Category:   "goal",
			Priority:   PriorityInfo,
			Title:      "Goal update",
			Summary:    "Waiting on check",
			OccurredAt: now,
		}},
	}
	svc, err := NewService(&ServiceDeps{
		Config:   Default(),
		Store:    store,
		Notifier: notifier,
		Judgment: judge,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterSource(goalsSrc)
	snap, err := svc.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(snap.RegisteredSrc, SourceGoals) {
		t.Fatalf("registered sources = %v, want %q", snap.RegisteredSrc, SourceGoals)
	}

	if _, err := svc.AddTrigger(ctx, &AddTriggerInput{
		Name:         "Judge goal condition",
		Kind:         TriggerKindConditional,
		Source:       SourceGoals,
		ConsumerRef:  "goal:g2",
		DeliveryMode: TriggerDeliveryHandoff,
		Condition: Condition{
			JudgePrompt: "Is the condition ready?",
		},
	}); err != nil {
		t.Fatal(err)
	}

	count, err := svc.EvaluateConsumerTriggers(ctx, "goal:", now)
	if err != nil {
		t.Fatalf("EvaluateConsumerTriggers: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected 0 handoffs on scope budget exceeded, got %d", count)
	}
	if len(judge.seen) != 1 || judge.seen[0].BudgetScopeKey != "goal:g2" {
		t.Fatalf("judgment requests = %+v, want BudgetScopeKey=goal:g2", judge.seen)
	}
	if len(notifier.calls) != 0 {
		t.Fatalf("scope budget error must not send global proactive pause notice, got %d calls", len(notifier.calls))
	}
}
