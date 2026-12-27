package child

import (
	stdcontext "context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
)

type fakeHandlerRuns struct {
	runs    map[string]HandlerRun
	states  []string
	results map[string]Result
}

func (f *fakeHandlerRuns) GetRun(_ stdcontext.Context, id string) (HandlerRun, bool, error) {
	run, ok := f.runs[id]
	return run, ok, nil
}

func (f *fakeHandlerRuns) SetState(_ stdcontext.Context, id, state string, _ time.Time) error {
	f.states = append(f.states, id+":"+state)
	if run, ok := f.runs[id]; ok {
		run.State = state
		f.runs[id] = run
	}
	return nil
}

func (f *fakeHandlerRuns) SetResult(_ stdcontext.Context, id string, result *Result, _ time.Time) error {
	if f.results == nil {
		f.results = map[string]Result{}
	}
	f.results[id] = *result
	return nil
}

type fakeSessionExecutor struct {
	mu     sync.Mutex
	calls  int
	result Result
	err    error
	cancel error
}

func (f *fakeSessionExecutor) RunSession(_ stdcontext.Context, req *RunRequest) (Result, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if req == nil || strings.TrimSpace(req.SessionID) == "" {
		return Result{}, errors.New("empty session")
	}
	return f.result, f.err
}

func (f *fakeSessionExecutor) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeSessionExecutor) CancelSession(_ stdcontext.Context, _ string) error {
	return f.cancel
}

type fakeJournalInvocation struct {
	mu      sync.Mutex
	payload []byte
	journal map[string][]byte
	keys    []string
	sleeps  int
	timers  int
	waits   int
}

func newFakeJournal(payload []byte) *fakeJournalInvocation {
	return &fakeJournalInvocation{payload: payload, journal: map[string][]byte{}}
}

func (f *fakeJournalInvocation) Run() durable.RunRef { return durable.RunRef{Key: "test"} }
func (f *fakeJournalInvocation) Payload() []byte     { return f.payload }
func (f *fakeJournalInvocation) Signal(_ stdcontext.Context, _ string) ([]byte, bool) {
	return nil, false
}
func (f *fakeJournalInvocation) Sleep(_ time.Duration) error {
	f.mu.Lock()
	f.sleeps++
	f.mu.Unlock()
	return nil
}
func (f *fakeJournalInvocation) Timer(d time.Duration) <-chan time.Time {
	f.mu.Lock()
	f.timers++
	f.mu.Unlock()
	_ = d
	ch := make(chan time.Time, 1)
	ch <- time.Now().UTC()
	close(ch)
	return ch
}
func (f *fakeJournalInvocation) Wait(_ stdcontext.Context, _ string, _ time.Duration) (payload []byte, timedOut, ok bool) {
	f.mu.Lock()
	f.waits++
	f.mu.Unlock()
	return nil, false, false
}
func (f *fakeJournalInvocation) WaitUntil(_ stdcontext.Context, _ string, _ time.Time) (payload []byte, timedOut, ok bool) {
	f.mu.Lock()
	f.waits++
	f.mu.Unlock()
	return nil, false, false
}
func (f *fakeJournalInvocation) RunAction(ctx stdcontext.Context, key string, fn func(stdcontext.Context) ([]byte, error)) ([]byte, error) {
	f.mu.Lock()
	if cached, ok := f.journal[key]; ok {
		out := append([]byte(nil), cached...)
		f.mu.Unlock()
		return out, nil
	}
	f.mu.Unlock()
	runCtx := stdcontext.WithoutCancel(ctx)
	out, err := fn(runCtx)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.journal[key] = append([]byte(nil), out...)
	f.keys = append(f.keys, key)
	f.mu.Unlock()
	return out, nil
}

func (f *fakeJournalInvocation) actionKeys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.keys...)
}

func testHandler() (*Handler, *fakeHandlerRuns, *fakeSessionExecutor) {
	runs := &fakeHandlerRuns{runs: map[string]HandlerRun{
		"ch-1": {ID: "ch-1", SessionID: "sess-child", State: StatusQueued, Generation: 1, Deadline: time.Now().UTC().Add(time.Minute), ContextDigest: "digest-ch-1", DurableKey: DurableChildKey("ch-1"), ParentInvocation: "inv-1"},
	}}
	exec := &fakeSessionExecutor{result: Result{Status: "completed", Output: "done"}}
	handler, err := NewHandler(&HandlerDeps{Runs: runs, Exec: exec})
	if err != nil {
		panic(err)
	}
	return handler, runs, exec
}

func startPayload(t *testing.T) []byte {
	t.Helper()
	raw, err := json.Marshal(StartPayload{ChildID: "ch-1", SessionID: "sess-child", DurableKey: DurableChildKey("ch-1"), Generation: 1})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return raw
}

func TestHandlerSettlesSuccess(t *testing.T) {
	handler, runs, _ := testHandler()
	now := time.Now().UTC()
	if err := handler.HandleInvocation(t.Context(), startPayload(t), func() time.Time { return now }); err != nil {
		t.Fatalf("HandleInvocation: %v", err)
	}
	if len(runs.states) != 2 || runs.states[0] != "ch-1:running" || runs.states[1] != "ch-1:succeeded" {
		t.Fatalf("states = %v", runs.states)
	}
}

func TestHandlerTerminalMapping(t *testing.T) {
	for _, tc := range []struct {
		result Result
		err    error
		want   string
	}{
		{Result{Status: "completed"}, nil, StatusSucceeded},
		{Result{Status: "cancelled"}, nil, StatusCancelled},
		{Result{Status: "deadline"}, nil, StatusDeadline},
		{Result{Status: "completed"}, errors.New("boom"), StatusFailed},
		{Result{Status: "weird"}, nil, StatusFailed},
		{Result{}, stdcontext.Canceled, StatusCancelled},
		{Result{}, stdcontext.DeadlineExceeded, StatusDeadline},
		{Result{}, ErrNonResumable, StatusInterrupted},
		{Result{}, errors.Join(stdcontext.DeadlineExceeded, errors.New("deadline")), StatusDeadline},
	} {
		runs := &fakeHandlerRuns{runs: map[string]HandlerRun{
			"ch-1": {ID: "ch-1", SessionID: "sess-child", State: StatusQueued, Deadline: time.Now().UTC().Add(time.Minute)},
		}}
		exec := &fakeSessionExecutor{result: tc.result, err: tc.err}
		handler, err := NewHandler(&HandlerDeps{Runs: runs, Exec: exec})
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}
		if err := handler.HandleInvocation(t.Context(), startPayload(t), time.Now().UTC); err == nil && tc.err != nil {
			t.Fatalf("expected propagated error for %+v", tc)
		}
		if got := runs.runs["ch-1"].State; got != tc.want {
			t.Errorf("result %+v err %v: state = %s, want %s", tc.result, tc.err, got, tc.want)
		}
	}
}

func TestHandlerRejects(t *testing.T) {
	handler, _, _ := testHandler()
	if err := handler.HandleInvocation(t.Context(), []byte("{nope"), time.Now().UTC); err == nil {
		t.Error("expected malformed payload rejection")
	}
	if err := handler.HandleInvocation(t.Context(), []byte(`{"child_id":"","session_id":""}`), time.Now().UTC); err == nil {
		t.Error("expected incomplete payload rejection")
	}
	missing, err := json.Marshal(StartPayload{ChildID: "ghost", SessionID: "sess-ghost"})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	if err := handler.HandleInvocation(t.Context(), missing, time.Now().UTC); err == nil {
		t.Error("expected missing child rejection")
	}
	var nilCtx stdcontext.Context
	if err := handler.HandleInvocation(nilCtx, startPayload(t), time.Now().UTC); err == nil {
		t.Error("expected nil context rejection")
	}
	if err := handler.HandleInvocation(t.Context(), startPayload(t), nil); err == nil {
		t.Error("expected nil clock rejection")
	}
	if _, err := NewHandler(nil); err == nil {
		t.Error("expected nil deps rejection")
	}
	if _, err := NewHandler(&HandlerDeps{Exec: &fakeSessionExecutor{}}); err == nil {
		t.Error("expected nil runs rejection")
	}
	if _, err := NewHandler(&HandlerDeps{Runs: &fakeHandlerRuns{}}); err == nil {
		t.Error("expected nil executor rejection")
	}
}

func TestHandlerJournaledExecution(t *testing.T) {
	runs := &fakeHandlerRuns{runs: map[string]HandlerRun{
		"ch-1": {ID: "ch-1", SessionID: "sess-child", State: StatusQueued, Deadline: time.Now().UTC().Add(time.Minute)},
	}}
	exec := &fakeSessionExecutor{result: Result{Status: "completed", Output: "done", TokensUsed: 10, CostMicros: 5, CompletedAt: time.Now().UTC()}}
	handler, err := NewHandler(&HandlerDeps{Runs: runs, Exec: exec})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	inv := newFakeJournal(startPayload(t))
	if err := handler.HandleDurable(t.Context(), inv, time.Now().UTC); err != nil {
		t.Fatalf("HandleDurable: %v", err)
	}
	if exec.Calls() != 1 {
		t.Fatalf("executor calls = %d, want 1", exec.Calls())
	}
	if got := runs.runs["ch-1"].State; got != StatusSucceeded {
		t.Fatalf("state = %s, want succeeded", got)
	}
}

func TestHandlerCrashResumeWithoutDuplicateWork(t *testing.T) {
	runs := &fakeHandlerRuns{runs: map[string]HandlerRun{
		"ch-1": {ID: "ch-1", SessionID: "sess-child", State: StatusQueued, Deadline: time.Now().UTC().Add(time.Minute)},
	}}
	exec := &fakeSessionExecutor{result: Result{Status: "completed", Output: "done", CompletedAt: time.Now().UTC()}}
	handler, err := NewHandler(&HandlerDeps{Runs: runs, Exec: exec})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	payload := startPayload(t)
	inv := newFakeJournal(payload)
	if err := handler.HandleDurable(t.Context(), inv, time.Now().UTC); err != nil {
		t.Fatalf("first HandleDurable: %v", err)
	}
	if exec.Calls() != 1 {
		t.Fatalf("first calls = %d, want 1", exec.Calls())
	}
	runs.runs["ch-1"] = HandlerRun{ID: "ch-1", SessionID: "sess-child", State: StatusQueued, Deadline: time.Now().UTC().Add(time.Minute)}
	runs.states = nil
	if err := handler.HandleDurable(t.Context(), inv, time.Now().UTC); err != nil {
		t.Fatalf("replay HandleDurable: %v", err)
	}
	if exec.Calls() != 1 {
		t.Fatalf("replay must not re-execute, calls = %d, want 1", exec.Calls())
	}
	if got := runs.runs["ch-1"].State; got != StatusSucceeded {
		t.Fatalf("replay state = %s, want succeeded", got)
	}
}

func TestHandlerDeadlineMapping(t *testing.T) {
	runs := &fakeHandlerRuns{runs: map[string]HandlerRun{
		"ch-1": {ID: "ch-1", SessionID: "sess-child", State: StatusQueued, Deadline: time.Now().UTC().Add(-time.Minute)},
	}}
	exec := &fakeSessionExecutor{result: Result{Status: "completed", CompletedAt: time.Now().UTC()}}
	handler, err := NewHandler(&HandlerDeps{Runs: runs, Exec: exec})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	if err := handler.HandleInvocation(t.Context(), startPayload(t), time.Now().UTC); err == nil {
		t.Fatal("past deadline must fail")
	}
	if got := runs.runs["ch-1"].State; got != StatusDeadline {
		t.Fatalf("past deadline state = %s, want deadline_exceeded", got)
	}
	if exec.Calls() != 0 {
		t.Fatalf("past deadline must not execute, calls = %d", exec.Calls())
	}
	runs2 := &fakeHandlerRuns{runs: map[string]HandlerRun{
		"ch-1": {ID: "ch-1", SessionID: "sess-child", State: StatusQueued, Deadline: time.Now().UTC().Add(time.Minute)},
	}}
	exec2 := &fakeSessionExecutor{result: Result{Status: "deadline", CompletedAt: time.Now().UTC()}}
	handler2, _ := NewHandler(&HandlerDeps{Runs: runs2, Exec: exec2})
	if err := handler2.HandleInvocation(t.Context(), startPayload(t), time.Now().UTC); err != nil {
		t.Fatalf("deadline result: %v", err)
	}
	if got := runs2.runs["ch-1"].State; got != StatusDeadline {
		t.Fatalf("deadline result state = %s", got)
	}
}

func TestHandlerEnforcesRowBudgetAndGenerationFence(t *testing.T) {
	t.Run("exceeded row budget fails terminally", func(t *testing.T) {
		runs := &fakeHandlerRuns{runs: map[string]HandlerRun{
			"ch-1": {
				ID: "ch-1", SessionID: "sess-child", State: StatusQueued, Generation: 1,
				BudgetJSON: `{"max_tokens":50,"max_cost":100}`, TokensUsed: 20, CostMicros: 10,
				Deadline: time.Now().UTC().Add(time.Minute),
			},
		}}
		exec := &fakeSessionExecutor{result: Result{Status: "completed", Output: "done", TokensUsed: 35, CostMicros: 5, CompletedAt: time.Now().UTC()}}
		handler, err := NewHandler(&HandlerDeps{Runs: runs, Exec: exec})
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}
		if err := handler.HandleInvocation(t.Context(), startPayload(t), time.Now().UTC); err == nil {
			t.Fatal("cumulative usage over max_tokens must fail")
		}
		if got := runs.runs["ch-1"].State; got != StatusFailed {
			t.Fatalf("state = %s, want %s", got, StatusFailed)
		}
	})
	t.Run("superseded generation returns nil without executing", func(t *testing.T) {
		runs := &fakeHandlerRuns{runs: map[string]HandlerRun{
			"ch-1": {ID: "ch-1", SessionID: "sess-child", State: StatusQueued, Generation: 2, Deadline: time.Now().UTC().Add(time.Minute)},
		}}
		exec := &fakeSessionExecutor{result: Result{Status: "completed", Output: "stale", CompletedAt: time.Now().UTC()}}
		handler, err := NewHandler(&HandlerDeps{Runs: runs, Exec: exec})
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}
		if err := handler.HandleInvocation(t.Context(), startPayload(t), time.Now().UTC); err != nil {
			t.Fatalf("HandleInvocation superseded gen = %v, want nil", err)
		}
		if exec.Calls() != 0 {
			t.Fatalf("superseded generation must not run, calls = %d", exec.Calls())
		}
		if got := runs.runs["ch-1"].State; got != StatusQueued {
			t.Fatalf("state = %s, want unchanged queued", got)
		}
	})
}

func TestHandlerPersistsTypedResult(t *testing.T) {
	runs := &fakeHandlerRuns{runs: map[string]HandlerRun{
		"ch-1": {ID: "ch-1", SessionID: "sess-child", State: StatusQueued, Deadline: time.Now().UTC().Add(time.Minute), ContextDigest: "digest-ch-1", DurableKey: "child/ch-1", ParentInvocation: "inv-1"},
	}}
	exec := &fakeSessionExecutor{result: Result{Status: "completed", Output: "summary", TokensUsed: 3, CostMicros: 1, CompletedAt: time.Now().UTC()}}
	handler, err := NewHandler(&HandlerDeps{Runs: runs, Exec: exec})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	if err := handler.HandleInvocation(t.Context(), startPayload(t), time.Now().UTC); err != nil {
		t.Fatalf("HandleInvocation: %v", err)
	}
	got, ok := runs.results["ch-1"]
	if !ok {
		t.Fatal("typed result was not persisted")
	}
	if got.Output != "summary" || got.TokensUsed != 3 {
		t.Fatalf("persisted result = %+v", got)
	}
	if got.ChildID != "ch-1" || got.SessionID != "sess-child" {
		t.Fatalf("typed identity must persist, got %+v", got)
	}
	if got.ContextDigest != "digest-ch-1" || got.DurableKey != "child/ch-1" {
		t.Fatalf("typed provenance must persist, got %+v", got)
	}
	if got.Model == "" || got.Trust != "derived_untrusted" {
		t.Fatalf("typed model and trust must persist, got %+v", got)
	}
	badRuns := &fakeHandlerRuns{runs: map[string]HandlerRun{
		"ch-1": {ID: "ch-1", SessionID: "sess-child", State: StatusQueued, Deadline: time.Now().UTC().Add(time.Minute)},
	}}
	badExec := &fakeSessionExecutor{result: Result{Status: "completed", TokensUsed: -1, CompletedAt: time.Now().UTC()}}
	badHandler, _ := NewHandler(&HandlerDeps{Runs: badRuns, Exec: badExec})
	if err := badHandler.HandleInvocation(t.Context(), startPayload(t), time.Now().UTC); err == nil {
		t.Fatal("negative usage must fail")
	}
	if got := badRuns.runs["ch-1"].State; got != StatusFailed {
		t.Fatalf("invalid result state = %s, want failed", got)
	}
}

func TestHandlerNonResumableBecomesInterrupted(t *testing.T) {
	runs := &fakeHandlerRuns{runs: map[string]HandlerRun{
		"ch-1": {ID: "ch-1", SessionID: "sess-child", State: StatusQueued, Deadline: time.Now().UTC().Add(time.Minute)},
	}}
	exec := &fakeSessionExecutor{err: ErrNonResumable}
	handler, err := NewHandler(&HandlerDeps{Runs: runs, Exec: exec})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	if err := handler.HandleInvocation(t.Context(), startPayload(t), time.Now().UTC); err == nil {
		t.Fatal("non-resumable must propagate")
	}
	if got := runs.runs["ch-1"].State; got != StatusInterrupted {
		t.Fatalf("non-resumable state = %s, want interrupted", got)
	}
}

func TestHandlerDurableUsesJournaledBoundaries(t *testing.T) {
	runs := &fakeHandlerRuns{runs: map[string]HandlerRun{
		"ch-1": {ID: "ch-1", SessionID: "sess-child", State: StatusQueued, Deadline: time.Now().UTC().Add(time.Minute), ContextDigest: "digest-ch-1", DurableKey: "child/ch-1", ParentInvocation: "inv-1"},
	}}
	exec := &fakeSessionExecutor{result: Result{Status: "completed", Output: "done", CompletedAt: time.Now().UTC()}}
	handler, err := NewHandler(&HandlerDeps{Runs: runs, Exec: exec})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	inv := newFakeJournal(startPayload(t))
	if err := handler.HandleDurable(t.Context(), inv, time.Now().UTC); err != nil {
		t.Fatalf("HandleDurable: %v", err)
	}
	keys := inv.actionKeys()
	if len(keys) < 3 {
		t.Fatalf("journaled actions = %v, want deadline, clock, exec, and settle boundaries", keys)
	}
	seen := map[string]bool{}
	for _, key := range keys {
		seen[key] = true
	}
	for _, want := range []string{"child-deadline/sess-child", "child-clock/sess-child", "child-exec/sess-child", "child-settle/sess-child"} {
		if !seen[want] {
			t.Fatalf("journaled actions = %v, want %s", keys, want)
		}
	}
	inv.mu.Lock()
	timers, waits := inv.timers, inv.waits
	inv.mu.Unlock()
	if timers != 0 {
		t.Fatalf("durable path must not use Timer, timers = %d", timers)
	}
	if waits == 0 {
		t.Fatal("durable path must observe cancel settlement via Wait")
	}
	got, ok := runs.results["ch-1"]
	if !ok {
		t.Fatal("durable path must persist typed result")
	}
	if got.ChildID != "ch-1" || got.Trust != "derived_untrusted" {
		t.Fatalf("durable typed result = %+v", got)
	}
}

func TestHandlerLateDeadlineWithSQLiteSettlerClearsResult(t *testing.T) {
	store, db := newTestStore(t)
	ctx := t.Context()
	t0 := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	run := testChildRun("ch-late-dl")
	run.BudgetJSON = `{"max_tokens":5}`
	run.Deadline = t0.Add(10 * time.Second)
	run.CreatedAt = t0
	run.UpdatedAt = t0
	seedChildSessions(t, db, run.ParentSessionID, run.ChildSessionID)
	if err := store.InsertRun(ctx, run); err != nil {
		t.Fatalf("InsertRun: %v", err)
	}
	runs, err := NewStoreHandlerRuns(store)
	if err != nil {
		t.Fatalf("NewStoreHandlerRuns: %v", err)
	}
	var ticks int
	clock := func() time.Time {
		ticks++
		if ticks <= 1 {
			return t0.Add(time.Second)
		}
		return t0.Add(20 * time.Second)
	}
	exec := &fakeSessionExecutor{
		result: Result{Status: "completed", Output: "late-answer", TokensUsed: 99, CostMicros: 500},
	}
	handler, err := NewHandler(&HandlerDeps{Runs: runs, Exec: exec})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	payload, err := json.Marshal(StartPayload{
		ChildID: run.ID, SessionID: run.ChildSessionID, DurableKey: run.DurableKey, Generation: 1,
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	if err := handler.HandleInvocation(ctx, payload, clock); err != nil {
		t.Fatalf("HandleInvocation late deadline = %v, want nil", err)
	}
	got, found, err := store.GetRun(ctx, run.ID)
	if err != nil || !found {
		t.Fatalf("GetRun: %+v, %v, %v", got, found, err)
	}
	if got.State != StatusDeadline {
		t.Fatalf("state = %q, want %q", got.State, StatusDeadline)
	}
	if got.ResultStatus != "" || got.ResultOutput != "late-answer" {
		t.Fatalf("late deadline result = (%q, %q), want empty status and preserved partial output", got.ResultStatus, got.ResultOutput)
	}
	if got.TokensUsed != 99 || got.CostMicros != 500 {
		t.Fatalf("late deadline usage = (%d, %d), want (99, 500)", got.TokensUsed, got.CostMicros)
	}
}

func TestHandlerFailureRecordsConsumedUsageOnSQLiteSettler(t *testing.T) {
	store, db := newTestStore(t)
	ctx := t.Context()
	t0 := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	run := testChildRun("ch-fail-usage")
	run.BudgetJSON = `{"max_tokens":100,"max_cost":500}`
	run.Deadline = t0.Add(time.Minute)
	run.CreatedAt = t0
	run.UpdatedAt = t0
	seedChildSessions(t, db, run.ParentSessionID, run.ChildSessionID)
	if err := store.InsertRun(ctx, run); err != nil {
		t.Fatalf("InsertRun: %v", err)
	}
	runs, err := NewStoreHandlerRuns(store)
	if err != nil {
		t.Fatalf("NewStoreHandlerRuns: %v", err)
	}
	exec := &fakeSessionExecutor{
		result: Result{Output: "partial-output", TokensUsed: 12, CostMicros: 60},
		err:    errors.New("model failed mid-turn"),
	}
	handler, err := NewHandler(&HandlerDeps{Runs: runs, Exec: exec})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	payload, err := json.Marshal(StartPayload{
		ChildID: run.ID, SessionID: run.ChildSessionID, DurableKey: run.DurableKey, Generation: 1,
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	if err := handler.HandleInvocation(ctx, payload, func() time.Time { return t0.Add(time.Second) }); err == nil {
		t.Fatal("HandleInvocation must return executor error")
	}
	got, found, err := store.GetRun(ctx, run.ID)
	if err != nil || !found {
		t.Fatalf("GetRun: %+v, %v, %v", got, found, err)
	}
	if got.State != StatusFailed {
		t.Fatalf("state = %q, want %q", got.State, StatusFailed)
	}
	if got.ResultStatus != "" || got.ResultOutput != "" {
		t.Fatalf("failed run persisted result: %+v", got)
	}
	if got.TokensUsed != 12 || got.CostMicros != 60 {
		t.Fatalf("failed run usage = (%d, %d), want (12, 60)", got.TokensUsed, got.CostMicros)
	}
}

type failOnceSettler struct {
	*StoreHandlerRuns
	failSettle bool
	err        error
}

func (f *failOnceSettler) Settle(ctx stdcontext.Context, id string, generation int, state string, result *Result, now time.Time) error {
	if f.failSettle {
		f.failSettle = false
		return f.err
	}
	return f.StoreHandlerRuns.Settle(ctx, id, generation, state, result, now)
}

func (f *failOnceSettler) SettleWithOutcome(ctx stdcontext.Context, id string, generation int, state string, result *Result, tainted bool, now time.Time) (SettleOutcome, error) {
	if f.failSettle {
		f.failSettle = false
		return SettleOutcome{}, f.err
	}
	return f.StoreHandlerRuns.SettleWithOutcome(ctx, id, generation, state, result, tainted, now)
}

func TestHandlerDurableReplayPreservesFailedTurnUsage(t *testing.T) {
	store, db := newTestStore(t)
	ctx := t.Context()
	t0 := time.Now().UTC().Truncate(time.Second)
	run := testChildRun("ch-replay-fail")
	run.BudgetJSON = `{"max_tokens":10,"max_cost":500}`
	run.Deadline = t0.Add(time.Minute)
	run.CreatedAt = t0
	run.UpdatedAt = t0
	seedChildSessions(t, db, run.ParentSessionID, run.ChildSessionID)
	if err := store.InsertRun(ctx, run); err != nil {
		t.Fatalf("InsertRun: %v", err)
	}
	baseRuns, err := NewStoreHandlerRuns(store)
	if err != nil {
		t.Fatalf("NewStoreHandlerRuns: %v", err)
	}
	crashBeforeSettle := &failOnceSettler{
		StoreHandlerRuns: baseRuns,
		failSettle:       true,
		err:              errors.New("simulated crash before settle"),
	}
	exec := &fakeSessionExecutor{
		result: Result{TokensUsed: 18, CostMicros: 90},
		err:    Errorf(ErrorCodeBudgetExceeded, "child budget is exceeded"),
	}
	handler, err := NewHandler(&HandlerDeps{Runs: crashBeforeSettle, Exec: exec})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	payload, err := json.Marshal(StartPayload{
		ChildID: run.ID, SessionID: run.ChildSessionID, DurableKey: run.DurableKey, Generation: 1,
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	inv := newFakeJournal(payload)
	if err := handler.HandleDurable(ctx, inv, func() time.Time { return t0.Add(time.Second) }); err == nil {
		t.Fatal("first attempt must fail before settle")
	}
	if exec.Calls() != 1 {
		t.Fatalf("first attempt exec calls = %d, want 1", exec.Calls())
	}
	beforeReplay, _, _ := store.GetRun(ctx, run.ID)
	if beforeReplay.State != StatusRunning || beforeReplay.TokensUsed != 0 || beforeReplay.CostMicros != 0 {
		t.Fatalf("before replay run = %+v, want running with zero settled usage", beforeReplay)
	}

	replayErr := handler.HandleDurable(ctx, inv, func() time.Time { return t0.Add(2 * time.Second) })
	if !fault.HasCode(replayErr, ErrorCodeBudgetExceeded) {
		t.Fatalf("replay HandleDurable = %v, want %s", replayErr, ErrorCodeBudgetExceeded)
	}
	if exec.Calls() != 1 {
		t.Fatalf("replay must reuse journaled child-exec without re-executing, calls = %d", exec.Calls())
	}
	got, found, err := store.GetRun(ctx, run.ID)
	if err != nil || !found {
		t.Fatalf("GetRun: %+v, %v, %v", got, found, err)
	}
	if got.State != StatusFailed || got.ResultOutput != "" {
		t.Fatalf("replayed run = %+v, want failed with empty output", got)
	}
	if got.TokensUsed != 18 || got.CostMicros != 90 {
		t.Fatalf("replayed failed usage = (%d, %d), want (18, 90)", got.TokensUsed, got.CostMicros)
	}
}
