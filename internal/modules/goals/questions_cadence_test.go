package goals_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/goals"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/wallclock"
)

func TestDefaultEnabledIdleZeroCallsAndMandatoryDeadline(t *testing.T) {
	if !goals.Default().Enabled {
		t.Fatal("goals.Default().Enabled = false, want true")
	}

	var plannerCalls atomic.Int32
	planner := &fakePlanner{fn: func(context.Context, *goals.PlanNextRequest) (*goals.PlanDecision, error) {
		plannerCalls.Add(1)
		return &goals.PlanDecision{Action: goals.PlanActionNoop}, nil
	}}
	h := newTestReconcilerHarness(t, planner)
	ctx := t.Context()

	out, err := h.mod.Reconciler().Tick(ctx)
	if err != nil {
		t.Fatalf("idle Tick: %v", err)
	}
	if plannerCalls.Load() != 0 || out.ProcessedHandoffs != 0 {
		t.Fatalf("idle server must make zero model calls: calls=%d out=%+v", plannerCalls.Load(), out)
	}

	tooFar := h.now.Add(400 * 24 * time.Hour).Format(time.RFC3339)
	if _, err := h.mod.Service().CreateGoal(ctx, ownerCaller(), &goals.CreateGoalInput{
		Title:    "Far goal",
		Intent:   "Deadline past 1 year",
		Deadline: tooFar,
	}); !fault.HasCode(err, goals.ErrorCodeGoalInvalid) {
		t.Fatalf("CreateGoal deadline > 1y err = %v, want %s", err, goals.ErrorCodeGoalInvalid)
	}

	g, err := h.mod.Service().CreateGoal(ctx, ownerCaller(), &goals.CreateGoalInput{
		Title:  "No deadline yet",
		Intent: "Check deadline validation on plan",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.mod.Service().PlanGoal(ctx, ownerCaller(), &goals.PlanGoalInput{
		GoalID:         g.ID,
		Summary:        "Missing deadline",
		Workflows:      []goals.WorkflowSpecRef{{SlotName: "s1", SpecJSON: json.RawMessage(`{"goal":"check"}`)}},
		AllowedTools:   []string{"web_fetch"},
		AllowedDomains: []string{"example.com"},
		MaxRuns:        3,
		MaxStepsPerRun: 4,
	}); !fault.HasCode(err, goals.ErrorCodeGoalInvalid) {
		t.Fatalf("PlanGoal without deadline err = %v, want %s", err, goals.ErrorCodeGoalInvalid)
	}
	if _, err := h.mod.Service().PlanGoal(ctx, ownerCaller(), &goals.PlanGoalInput{
		GoalID:         g.ID,
		Summary:        "Too far deadline",
		Deadline:       tooFar,
		Workflows:      []goals.WorkflowSpecRef{{SlotName: "s1", SpecJSON: json.RawMessage(`{"goal":"check"}`)}},
		AllowedTools:   []string{"web_fetch"},
		AllowedDomains: []string{"example.com"},
		MaxRuns:        3,
		MaxStepsPerRun: 4,
	}); !fault.HasCode(err, goals.ErrorCodeGoalInvalid) {
		t.Fatalf("PlanGoal deadline > 1y err = %v, want %s", err, goals.ErrorCodeGoalInvalid)
	}

	catalog := goals.Catalog()
	var foundCreate bool
	for _, d := range catalog.Descriptors {
		if d.ID == "goals.create" {
			foundCreate = true
			desc := strings.ToLower(d.Description)
			if !strings.Contains(desc, "wait") || (!strings.Contains(desc, "code") && !strings.Contains(desc, "project")) {
				t.Fatalf("goals.create description must encode wait/no-code-work hierarchy: %q", desc)
			}
		}
	}
	if !foundCreate {
		t.Fatal("goals.create descriptor not found")
	}
}

func TestGoalQuestionsClampingCheckOutcomesAndTerminalClosure(t *testing.T) {
	ctx := t.Context()
	var nextDecision atomic.Pointer[goals.PlanDecision]
	planner := &fakePlanner{fn: func(_ context.Context, _ *goals.PlanNextRequest) (*goals.PlanDecision, error) {
		if d := nextDecision.Load(); d != nil {
			return d, nil
		}
		return &goals.PlanDecision{Action: goals.PlanActionNoop}, nil
	}}
	h := newTestReconcilerHarness(t, planner)
	svc, rec, tr, ntf := h.mod.Service(), h.mod.Reconciler(), h.tr, h.ntf

	otherGoal, err := svc.CreateGoal(ctx, ownerCaller(), &goals.CreateGoalInput{
		Title:    "Other goal",
		Intent:   "Owns a run that must not be referenced cross-goal",
		Deadline: h.now.Add(30 * 24 * time.Hour).Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	otherPlan, err := svc.PlanGoal(ctx, ownerCaller(), &goals.PlanGoalInput{
		GoalID:         otherGoal.ID,
		Summary:        "Other plan",
		Workflows:      []goals.WorkflowSpecRef{{SlotName: "other_slot", SpecJSON: json.RawMessage(`{"goal":"x"}`)}},
		AllowedTools:   []string{"web_fetch"},
		AllowedDomains: []string{"example.com"},
		MaxRuns:        2,
		MaxStepsPerRun: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ApproveGoal(ctx, ownerCaller(), otherGoal.ID, 1, otherPlan.Plan.PlanDigest); err != nil {
		t.Fatal(err)
	}
	otherRuns, err := svc.Store().ListGoalRuns(ctx, otherGoal.ID)
	if err != nil || len(otherRuns) != 1 {
		t.Fatalf("otherRuns = %+v, %v", otherRuns, err)
	}

	g, err := svc.CreateGoal(ctx, ownerCaller(), &goals.CreateGoalInput{
		Title:    "Find cheap flight",
		Intent:   "Watch flight prices under Rp5.000.000",
		Deadline: h.now.Add(60 * 24 * time.Hour).Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := svc.PlanGoal(ctx, ownerCaller(), &goals.PlanGoalInput{
		GoalID:  g.ID,
		Summary: "Watch daily flight price",
		Steps: []goals.PlanStep{
			{ID: "watch_step", Title: "Wait for price drop", Slot: "price_watch"},
			{ID: "decide_step", Title: "Confirm airline choice"},
		},
		Watchers: []goals.WatcherSpec{{
			Key:           "price_watch",
			Name:          "Price Watch",
			Kind:          "conditional",
			Source:        "web",
			When:          json.RawMessage(`{"kind":"daily","times":["09:00"]}`),
			ConditionJSON: json.RawMessage(`{"url":"https://flights.example.com"}`),
		}},
		AllowedTools:   []string{"web_fetch"},
		AllowedDomains: []string{"flights.example.com"},
		MaxRuns:        5,
		MaxStepsPerRun: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ApproveGoal(ctx, ownerCaller(), g.ID, 1, plan.Plan.PlanDigest); err != nil {
		t.Fatal(err)
	}

	nextDecision.Store(&goals.PlanDecision{
		Action:  goals.PlanActionNoop,
		Summary: "Still Rp6.500.000",
		StepUpdates: []goals.PlanStep{
			{ID: "decide_step", State: goals.StepStateDone, Result: "hallucinated done"},
		},
	})
	tr.handoffs = append(tr.handoffs, goals.TriggerHandoffEvent{
		ID:          "hof_noop",
		TriggerID:   "trg_1",
		ConsumerRef: goals.ScopeKeyForGoal(g.ID),
		FireCount:   1,
		FiredAt:     *h.now,
		Untrusted:   false,
		Payload:     json.RawMessage(`{"price":6500000}`),
	})
	if _, err := rec.Tick(ctx); err != nil {
		t.Fatalf("Tick noop: %v", err)
	}
	if len(ntf.snapshot()) != 0 {
		t.Fatalf("noop check must send no message, got %+v", ntf.snapshot())
	}
	detail, err := svc.GetGoal(ctx, ownerCaller(), g.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range detail.LatestPlan.Steps {
		if st.ID == "decide_step" && st.State == goals.StepStateDone {
			t.Fatalf("unbacked step must be clamped away from done: %+v", st)
		}
	}
	events, err := svc.Store().ListEvents(ctx, g.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	hasNoopEvent := false
	for _, ev := range events {
		if ev.Kind == goals.EventCheckNoop {
			hasNoopEvent = true
		}
	}
	if !hasNoopEvent {
		t.Fatalf("expected check_noop event, got %+v", events)
	}

	nextDecision.Store(&goals.PlanDecision{
		Action: goals.PlanActionAsk,
		Ask: &goals.PlannerAsk{
			Question: "Cross-goal probe",
			Options:  []string{"A", "B"},
			Blocked:  true,
			About: &goals.QuestionAbout{
				Kind:  "goal_run",
				RunID: otherRuns[0].ID,
				Title: "Cross-goal run attempt",
			},
		},
	})
	tr.handoffs = append(tr.handoffs, goals.TriggerHandoffEvent{
		ID:          "hof_ask_idor",
		TriggerID:   "trg_1",
		ConsumerRef: goals.ScopeKeyForGoal(g.ID),
		FireCount:   2,
		FiredAt:     h.now.Add(30 * time.Minute),
		Untrusted:   true,
		Payload:     json.RawMessage(`{"price":4900000}`),
	})
	if _, err := rec.Tick(ctx); err != nil {
		t.Fatalf("Tick cross-goal ask: %v", err)
	}
	if _, hasOpen, err := svc.Store().GetOpenQuestion(ctx, g.ID); err != nil || hasOpen {
		t.Fatalf("cross-goal about.run_id must be rejected without creating a question: hasOpen=%v err=%v", hasOpen, err)
	}

	nextDecision.Store(&goals.PlanDecision{
		Action: goals.PlanActionAsk,
		Ask: &goals.PlannerAsk{
			Question: "Found \u202eRp4.800.000 — book airline A or B?",
			Options:  []string{"Airline A", "Airline B"},
			StepID:   "decide_step",
			Blocked:  true,
		},
	})
	tr.handoffs = append(tr.handoffs, goals.TriggerHandoffEvent{
		ID:          "hof_ask_1",
		TriggerID:   "trg_1",
		ConsumerRef: goals.ScopeKeyForGoal(g.ID),
		FireCount:   3,
		FiredAt:     h.now.Add(time.Hour),
		Untrusted:   true,
		Payload:     json.RawMessage(`{"price":4800000}`),
	})
	if _, err := rec.Tick(ctx); err != nil {
		t.Fatalf("Tick ask: %v", err)
	}
	detail, err = svc.GetGoal(ctx, ownerCaller(), g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Goal.Status != goals.StatusWaitingAnswer {
		t.Fatalf("goal status = %q, want %q", detail.Goal.Status, goals.StatusWaitingAnswer)
	}
	if detail.OpenQuestion == nil {
		t.Fatal("expected open question after ask")
	}
	if !detail.OpenQuestion.Payload.Outside {
		t.Fatal("tainted goal question must set outside=true")
	}
	if strings.ContainsRune(detail.OpenQuestion.Payload.Text, '\u202e') {
		t.Fatalf("bidi override was not sanitized from question text: %q", detail.OpenQuestion.Payload.Text)
	}
	openID := detail.OpenQuestion.ID

	inboxQs, err := svc.Store().ListAllOpenQuestions(ctx, principal.OwnerID)
	if err != nil || len(inboxQs) != 1 || inboxQs[0].ID != openID {
		t.Fatalf("ListAllOpenQuestions = %+v, %v", inboxQs, err)
	}

	tr.handoffs = append(tr.handoffs, goals.TriggerHandoffEvent{
		ID:          "hof_ask_dup",
		TriggerID:   "trg_1",
		ConsumerRef: goals.ScopeKeyForGoal(g.ID),
		FireCount:   3,
		FiredAt:     h.now.Add(2 * time.Hour),
		Untrusted:   true,
		Payload:     json.RawMessage(`{"price":4700000}`),
	})
	if _, err := rec.Tick(ctx); err != nil {
		t.Fatalf("Tick duplicate ask: %v", err)
	}
	detailDup, err := svc.GetGoal(ctx, ownerCaller(), g.ID)
	if err != nil || detailDup.OpenQuestion == nil || detailDup.OpenQuestion.ID != openID {
		t.Fatalf("duplicate ask must preserve existing open question %q, got %+v", openID, detailDup)
	}

	if _, err := svc.AnswerGoalQuestion(ctx, ownerCaller(), g.ID, openID, "Airline A", true); !fault.HasCode(err, goals.ErrorCodeGoalForbidden) {
		t.Fatalf("tainted caller AnswerGoalQuestion err = %v, want %s", err, goals.ErrorCodeGoalForbidden)
	}
	if _, err := svc.AnswerGoalQuestion(ctx, ownerCaller(), g.ID, openID, "Airline A", false); err != nil {
		t.Fatalf("owner AnswerGoalQuestion: %v", err)
	}
	if _, err := svc.AnswerGoalQuestion(ctx, ownerCaller(), g.ID, openID, "Airline B", false); !fault.HasCode(err, goals.ErrorCodeQuestionAnswered) {
		t.Fatalf("duplicate AnswerGoalQuestion err = %v, want %s", err, goals.ErrorCodeQuestionAnswered)
	}

	nextDecision.Store(&goals.PlanDecision{
		Action:  goals.PlanActionNoop,
		Summary: "Step recorded after answer",
		StepUpdates: []goals.PlanStep{
			{ID: "decide_step", State: goals.StepStateDone, Result: "Owner picked Airline A"},
		},
	})
	if _, err := rec.Tick(ctx); err != nil {
		t.Fatalf("Tick after answer: %v", err)
	}
	detailAfter, err := svc.GetGoal(ctx, ownerCaller(), g.ID)
	if err != nil {
		t.Fatal(err)
	}
	var decideDone bool
	for _, st := range detailAfter.LatestPlan.Steps {
		if st.ID == "decide_step" && st.State == goals.StepStateDone {
			decideDone = true
		}
	}
	if !decideDone {
		t.Fatalf("answered question must back step_id done transition: %+v", detailAfter.LatestPlan.Steps)
	}

	nextDecision.Store(&goals.PlanDecision{
		Action: goals.PlanActionAsk,
		Ask: &goals.PlannerAsk{
			Question: "Need final confirmation?",
			Options:  []string{"Yes", "No"},
			Blocked:  true,
		},
	})
	tr.handoffs = append(tr.handoffs, goals.TriggerHandoffEvent{
		ID:          "hof_ask_2",
		TriggerID:   "trg_1",
		ConsumerRef: goals.ScopeKeyForGoal(g.ID),
		FireCount:   4,
		FiredAt:     h.now.Add(3 * time.Hour),
		Untrusted:   false,
		Payload:     json.RawMessage(`{"final":true}`),
	})
	if _, err := rec.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CancelGoal(ctx, ownerCaller(), g.ID, "bought it"); err != nil {
		t.Fatal(err)
	}
	if openAfterCancel, hasOpen, err := svc.Store().GetOpenQuestion(ctx, g.ID); err != nil || hasOpen {
		t.Fatalf("terminal transition must close open question, got (%+v, %v, %v)", openAfterCancel, hasOpen, err)
	}
}

func TestGoalEditCadenceFloorEnvelopeExpansionAndCheckCoalescing(t *testing.T) {
	ctx := t.Context()
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	planner := &fakePlanner{fn: func(_ context.Context, _ *goals.PlanNextRequest) (*goals.PlanDecision, error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		return &goals.PlanDecision{Action: goals.PlanActionNoop}, nil
	}}
	h := newTestReconcilerHarness(t, planner)
	svc, rec, tr := h.mod.Service(), h.mod.Reconciler(), h.tr

	g, err := svc.CreateGoal(ctx, ownerCaller(), &goals.CreateGoalInput{
		Title:    "Cadence goal",
		Intent:   "Check daily and coalesce check presses",
		Deadline: h.now.Add(60 * 24 * time.Hour).Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := svc.PlanGoal(ctx, ownerCaller(), &goals.PlanGoalInput{
		GoalID:  g.ID,
		Summary: "Daily check",
		Watchers: []goals.WatcherSpec{{
			Key:           "daily_watch",
			Name:          "Daily Watch",
			Kind:          "conditional",
			Source:        "web",
			When:          json.RawMessage(`{"kind":"daily","times":["09:00"]}`),
			ConditionJSON: json.RawMessage(`{"url":"https://example.com"}`),
		}},
		AllowedTools:   []string{"web_fetch"},
		AllowedDomains: []string{"example.com"},
		MaxRuns:        5,
		MaxStepsPerRun: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ApproveGoal(ctx, ownerCaller(), g.ID, 1, plan.Plan.PlanDigest); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.EditGoal(ctx, ownerCaller(), &goals.EditGoalInput{
		GoalID:  g.ID,
		HasWhen: true,
		When:    json.RawMessage(`{"kind":"interval","every_minutes":5}`),
	}); !fault.HasCode(err, goals.ErrorCodeGoalInvalid) {
		t.Fatalf("EditGoal < 15m cadence err = %v, want %s", err, goals.ErrorCodeGoalInvalid)
	}
	if _, err := svc.EditGoal(ctx, ownerCaller(), &goals.EditGoalInput{
		GoalID:  g.ID,
		HasWhen: true,
		When:    json.RawMessage(`{"kind":"interval","every_minutes":30}`),
	}); err != nil {
		t.Fatalf("EditGoal >= 15m cadence: %v", err)
	}

	reasons := goals.EvaluateWatcherCadenceExpansion(
		[]goals.WatcherSpec{{Key: "w", When: json.RawMessage(`{"kind":"daily","times":["09:00"]}`)}},
		[]goals.WatcherSpec{{Key: "w", When: json.RawMessage(`{"kind":"interval","every_minutes":30}`)}},
	)
	if len(reasons) == 0 {
		t.Fatal("more frequent replan cadence must be flagged as envelope expansion")
	}
	slower := goals.EvaluateWatcherCadenceExpansion(
		[]goals.WatcherSpec{{Key: "w", When: json.RawMessage(`{"kind":"interval","every_minutes":30}`)}},
		[]goals.WatcherSpec{{Key: "w", When: json.RawMessage(`{"kind":"daily","times":["09:00"]}`)}},
	)
	if len(slower) != 0 {
		t.Fatalf("less frequent replan cadence must stay inside envelope, got %+v", slower)
	}

	tr.handoffs = append(tr.handoffs, goals.TriggerHandoffEvent{
		ID:          "hof_coalesce",
		TriggerID:   "trg_1",
		ConsumerRef: goals.ScopeKeyForGoal(g.ID),
		FireCount:   1,
		FiredAt:     *h.now,
		Payload:     json.RawMessage(`{"ok":true}`),
	})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = rec.RunCheck(ctx, g.ID, false)
	}()
	<-entered
	coalescedOut, err := rec.RunCheck(ctx, g.ID, false)
	if err != nil {
		t.Fatalf("concurrent RunCheck: %v", err)
	}
	if coalescedOut.ProcessedHandoffs != 0 || coalescedOut.EvaluatedTriggers != 0 {
		t.Fatalf("concurrent RunCheck must coalesce as no-op, got %+v", coalescedOut)
	}
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("planner calls = %d, want 1", calls.Load())
	}
}

func TestGoalSleepWakeOverThirtyDaysExactPlannedCheckCount(t *testing.T) {
	whenJSON := `{"kind":"daily","times":["09:00"]}`
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(30 * 24 * time.Hour)
	cursor := start
	fires := 0
	for {
		next, err := wallclock.NextCheckFire(whenJSON, time.UTC, cursor)
		if err != nil {
			t.Fatalf("NextCheckFire: %v", err)
		}
		if !next.Before(end) {
			break
		}
		fires++
		cursor = next
	}
	if fires != 30 {
		t.Fatalf("planned daily checks over 30 days = %d, want 30", fires)
	}
}
