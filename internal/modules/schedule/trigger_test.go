package schedule

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/trigger"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type stubTriggerEvaluator struct {
	calls   atomic.Int32
	outcome trigger.Outcome
}

func (e *stubTriggerEvaluator) Evaluate(_ context.Context, _ *trigger.Spec, _ *trigger.Input) trigger.Outcome {
	e.calls.Add(1)
	return e.outcome
}

type stubTriggerPinResolver struct {
	digest string
	err    error
}

func (r *stubTriggerPinResolver) ResolveTriggerPin(_ context.Context, _, _ string) (string, error) {
	if r.err != nil {
		return "", r.err
	}
	return r.digest, nil
}

type replayInvocation struct {
	payloadInvocation
	mu      sync.Mutex
	actions map[string][]byte
}

func (i *replayInvocation) RunAction(ctx context.Context, name string, fn func(context.Context) ([]byte, error)) ([]byte, error) {
	i.mu.Lock()
	if i.actions == nil {
		i.actions = map[string][]byte{}
	}
	if cached, ok := i.actions[name]; ok {
		i.mu.Unlock()
		return cached, nil
	}
	i.mu.Unlock()
	out, err := fn(ctx)
	if err != nil {
		return nil, err
	}
	i.mu.Lock()
	i.actions[name] = append([]byte(nil), out...)
	i.mu.Unlock()
	return out, nil
}

type captureTurns struct {
	calls atomic.Int32
	mu    sync.Mutex
	reqs  []TurnRequest
	res   TurnResult
	err   error
}

func (c *captureTurns) RunTurn(_ context.Context, req *TurnRequest) (TurnResult, error) {
	c.calls.Add(1)
	c.mu.Lock()
	c.reqs = append(c.reqs, *req)
	c.mu.Unlock()
	return c.res, c.err
}

type captureNotify struct {
	calls atomic.Int32
	mu    sync.Mutex
	reqs  []NotifyRequest
	err   error
}

func (c *captureNotify) Notify(_ context.Context, req *NotifyRequest) error {
	c.calls.Add(1)
	c.mu.Lock()
	c.reqs = append(c.reqs, *req)
	c.mu.Unlock()
	return c.err
}

type captureStarter struct {
	calls atomic.Int32
}

func (c *captureStarter) Start(_ context.Context, _ durable.StartRequest) (durable.RunRef, error) {
	c.calls.Add(1)
	return durable.RunRef{}, nil
}

func openScheduleTriggerTestDB(t *testing.T) *SQLiteStore {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), operation.Schema(), Schema())
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	return store
}

const testTriggerDigest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestScheduleTriggerNoopZeroLLMAndPrune(t *testing.T) {
	t.Parallel()
	store := openScheduleTriggerTestDB(t)
	svc, err := NewService(store)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	job, err := svc.Create(t.Context(), &JobSpec{
		Name:                "disk-noop",
		CronExpression:      "0 * * * *",
		Timezone:            "UTC",
		Prompt:              "Report disk usage",
		Context:             ContextFull,
		OriginChannel:       "telegram",
		OriginDestination:   "default",
		OverlapPolicy:       OverlapSkip,
		CatchUpGraceSeconds: 300,
		TriggerSkillID:      "ops/disk",
		TriggerScript:       "scripts/check.sh",
		TriggerScriptSHA256: testTriggerDigest,
		TriggerMode:         trigger.ModeLLMTurn,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	turns := &captureTurns{}
	notify := &captureNotify{}
	starter := &captureStarter{}
	eval := &stubTriggerEvaluator{outcome: trigger.Outcome{Status: trigger.StatusNoop, Summary: "ok"}}
	var observed []Observation
	runner, err := NewRunner(&RunnerDeps{
		Jobs:    store,
		Turns:   turns,
		Notify:  notify,
		Starter: starter,
		Trigger: eval,
		Observer: func(_ context.Context, obs *Observation) {
			observed = append(observed, *obs)
		},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	fireAt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	runner.now = func() time.Time { return fireAt }

	payload, err := json.Marshal(firePayload{JobID: job.ID, Instant: fireAt, Expression: job.CronExpression, Timezone: job.Timezone, Chain: true})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	if err := runner.Handle(t.Context(), &replayInvocation{payloadInvocation: payloadInvocation{payload: payload}}); err != nil {
		t.Fatalf("Handle: %v", err)
	}

	if turns.calls.Load() != 0 || notify.calls.Load() != 0 || eval.calls.Load() != 1 || starter.calls.Load() != 1 {
		t.Fatalf("calls = (turns=%d, notify=%d, eval=%d, starter=%d), want (0, 0, 1, 1)", turns.calls.Load(), notify.calls.Load(), eval.calls.Load(), starter.calls.Load())
	}
	occ, found, err := store.OccurrenceByFire(t.Context(), job.ID, fireAt)
	if err != nil || !found || occ.State != OccurrenceNoop || occ.TurnID != "" || occ.SafeErrorCode != "" {
		t.Fatalf("occ = (%+v, found=%v, err=%v), want noop with empty turn_id", occ, found, err)
	}

	foundMetric := false
	for i := range observed {
		if observed[i].Result == ResultTrigger && observed[i].State == trigger.StatusNoop {
			foundMetric = true
		}
	}
	if !foundMetric {
		t.Fatalf("expected trigger noop observation, got %+v", observed)
	}

	pruned, err := store.PruneOccurrences(t.Context(), job.ID, fireAt.Add(time.Hour), 10)
	if err != nil || pruned != 1 {
		t.Fatalf("PruneOccurrences = (%d, %v), want (1, nil)", pruned, err)
	}
}

func TestScheduleTriggerLLMTurnTaintPropagation(t *testing.T) {
	t.Parallel()
	store := openScheduleTriggerTestDB(t)
	svc, err := NewService(store)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	job, err := svc.Create(t.Context(), &JobSpec{
		Name:                "disk-alert",
		CronExpression:      "0 * * * *",
		Timezone:            "UTC",
		Prompt:              "Summarize the issue",
		Context:             ContextFull,
		OriginChannel:       "telegram",
		OriginDestination:   "default",
		OverlapPolicy:       OverlapSkip,
		CatchUpGraceSeconds: 300,
		TriggerSkillID:      "ops/disk",
		TriggerScript:       "scripts/check.sh",
		TriggerScriptSHA256: testTriggerDigest,
		TriggerMode:         trigger.ModeLLMTurn,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	turns := &captureTurns{res: TurnResult{TurnID: "turn-1", Text: "Disk is at 95%", Succeeded: true, Tainted: true}}
	notify := &captureNotify{}
	starter := &captureStarter{}
	eval := &stubTriggerEvaluator{outcome: trigger.Outcome{
		Status:  trigger.StatusTriggered,
		Summary: "disk above 90%",
		Payload: json.RawMessage(`{"pct":95}`),
	}}
	runner, err := NewRunner(&RunnerDeps{Jobs: store, Turns: turns, Notify: notify, Starter: starter, Trigger: eval})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	fireAt := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	runner.now = func() time.Time { return fireAt }

	payload, err := json.Marshal(firePayload{JobID: job.ID, Instant: fireAt, Expression: job.CronExpression, Timezone: job.Timezone, Chain: true})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	if err := runner.Handle(t.Context(), &replayInvocation{payloadInvocation: payloadInvocation{payload: payload}}); err != nil {
		t.Fatalf("Handle: %v", err)
	}

	if turns.calls.Load() != 1 || notify.calls.Load() != 1 {
		t.Fatalf("calls = (turns=%d, notify=%d), want (1, 1)", turns.calls.Load(), notify.calls.Load())
	}
	req := turns.reqs[0]
	if !req.InputTainted || req.InputTaintSource != string(turn.TaintSourceTriggerPayload) {
		t.Fatalf("TurnRequest taint = (InputTainted=%v, InputTaintSource=%q), want (true, trigger_payload)", req.InputTainted, req.InputTaintSource)
	}
	if !strings.Contains(req.Prompt, turn.TriggerPayloadStart) || !strings.Contains(req.Prompt, `{"pct":95}`) {
		t.Fatalf("TurnRequest prompt missing trigger block: %q", req.Prompt)
	}
	occ, found, err := store.OccurrenceByFire(t.Context(), job.ID, fireAt)
	if err != nil || !found || occ.State != OccurrenceCompleted || occ.TurnID != "turn-1" {
		t.Fatalf("occ = (%+v, found=%v, err=%v)", occ, found, err)
	}
}

func TestScheduleTriggerDirectBroadcastAndFailureParity(t *testing.T) {
	t.Parallel()
	store := openScheduleTriggerTestDB(t)
	svc, err := NewService(store)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	job, err := svc.Create(t.Context(), &JobSpec{
		Name:                "direct-ping",
		CronExpression:      "0 * * * *",
		Timezone:            "UTC",
		OriginChannel:       "telegram",
		OriginDestination:   "default",
		OverlapPolicy:       OverlapSkip,
		CatchUpGraceSeconds: 300,
		TriggerSkillID:      "ops/ping",
		TriggerScript:       "scripts/check.sh",
		TriggerScriptSHA256: testTriggerDigest,
		TriggerMode:         trigger.ModeDirectBroadcast,
	})
	if err != nil {
		t.Fatalf("Create direct_broadcast: %v", err)
	}

	turns := &captureTurns{}
	notify := &captureNotify{}
	starter := &captureStarter{}
	eval := &stubTriggerEvaluator{outcome: trigger.Outcome{Status: trigger.StatusTriggered, Summary: "service down"}}
	runner, err := NewRunner(&RunnerDeps{Jobs: store, Turns: turns, Notify: notify, Starter: starter, Trigger: eval})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	fire1 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	runner.now = func() time.Time { return fire1 }
	payload1, err := json.Marshal(firePayload{JobID: job.ID, Instant: fire1, Expression: job.CronExpression, Timezone: job.Timezone, Chain: true})
	if err != nil {
		t.Fatalf("marshal payload1: %v", err)
	}
	if err := runner.Handle(t.Context(), &replayInvocation{payloadInvocation: payloadInvocation{payload: payload1}}); err != nil {
		t.Fatalf("Handle direct_broadcast ok: %v", err)
	}
	if turns.calls.Load() != 0 || notify.calls.Load() != 1 || !notify.reqs[0].Tainted || notify.reqs[0].Priority != PriorityInfo {
		t.Fatalf("direct_broadcast = (turns=%d, notify=%+v)", turns.calls.Load(), notify.reqs)
	}
	occ1, _, _ := store.OccurrenceByFire(t.Context(), job.ID, fire1)
	if occ1.State != OccurrenceCompleted || occ1.TurnID != "" {
		t.Fatalf("occ1 = %+v, want completed with empty turn_id", occ1)
	}

	notify.err = fault.New("channel_unavailable", "telegram down")
	fire2 := time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC)
	runner.now = func() time.Time { return fire2 }
	payload2, err := json.Marshal(firePayload{JobID: job.ID, Instant: fire2, Expression: job.CronExpression, Timezone: job.Timezone, Chain: true})
	if err != nil {
		t.Fatalf("marshal payload2: %v", err)
	}
	if err := runner.Handle(t.Context(), &replayInvocation{payloadInvocation: payloadInvocation{payload: payload2}}); err != nil {
		t.Fatalf("Handle direct_broadcast notify fail: %v", err)
	}
	occ2, _, _ := store.OccurrenceByFire(t.Context(), job.ID, fire2)
	if occ2.State != OccurrenceFailed || occ2.SafeErrorCode != "notify_failed:channel_unavailable" {
		t.Fatalf("occ2 = %+v, want failed with notify_failed:channel_unavailable", occ2)
	}
}

func TestScheduleTriggerScriptFailedAlertAndDurableReplay(t *testing.T) {
	t.Parallel()
	store := openScheduleTriggerTestDB(t)
	svc, err := NewService(store)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	alertTrue := true
	job, err := svc.Create(t.Context(), &JobSpec{
		Name:                  "broken-script",
		CronExpression:        "0 * * * *",
		Timezone:              "UTC",
		Prompt:                "Check",
		Context:               ContextFull,
		OriginChannel:         "telegram",
		OriginDestination:     "default",
		OverlapPolicy:         OverlapSkip,
		CatchUpGraceSeconds:   300,
		TriggerSkillID:        "ops/broken",
		TriggerScript:         "scripts/check.sh",
		TriggerScriptSHA256:   testTriggerDigest,
		TriggerMode:           trigger.ModeLLMTurn,
		TriggerAlertOnFailure: &alertTrue,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	turns := &captureTurns{}
	notify := &captureNotify{}
	starter := &captureStarter{}
	eval := &stubTriggerEvaluator{outcome: trigger.Outcome{Status: trigger.StatusScriptFailed, ErrorCode: "digest_mismatch"}}
	runner, err := NewRunner(&RunnerDeps{Jobs: store, Turns: turns, Notify: notify, Starter: starter, Trigger: eval})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	fireAt := time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)
	runner.now = func() time.Time { return fireAt }
	payload, err := json.Marshal(firePayload{JobID: job.ID, Instant: fireAt, Expression: job.CronExpression, Timezone: job.Timezone, Chain: true})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	inv := &replayInvocation{payloadInvocation: payloadInvocation{payload: payload}}

	if err := runner.Handle(t.Context(), inv); err != nil {
		t.Fatalf("Handle first: %v", err)
	}
	if err := runner.Handle(t.Context(), inv); err != nil {
		t.Fatalf("Handle replay: %v", err)
	}
	if eval.calls.Load() != 1 || notify.calls.Load() != 1 || turns.calls.Load() != 0 {
		t.Fatalf("after replay calls = (eval=%d, notify=%d, turns=%d), want (1, 1, 0)", eval.calls.Load(), notify.calls.Load(), turns.calls.Load())
	}
	if notify.reqs[0].Priority != PriorityWarning || !notify.reqs[0].Tainted {
		t.Fatalf("alert req = %+v, want PriorityWarning + Tainted=true", notify.reqs[0])
	}
	occ, _, _ := store.OccurrenceByFire(t.Context(), job.ID, fireAt)
	if occ.State != OccurrenceScriptFailed || occ.SafeErrorCode != "trigger_failed:digest_mismatch" {
		t.Fatalf("occ = %+v, want script_failed / trigger_failed:digest_mismatch", occ)
	}
}

func TestScheduleCronAddTriggerValidationAndConfirmRejection(t *testing.T) {
	t.Parallel()
	store := openScheduleTriggerTestDB(t)
	svc, err := NewService(store)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	schedCfg := Default()
	schedCfg.DefaultTimezone = "UTC"
	ops, err := NewOperations(&OperationDeps{
		Config:     schedCfg,
		Store:      store,
		Service:    svc,
		Starter:    &captureStarter{},
		TriggerPin: &stubTriggerPinResolver{digest: testTriggerDigest},
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}

	makeCall := func(input string) *operation.Call {
		return &operation.Call{
			Input:  json.RawMessage(input),
			Caller: operation.Caller{Surface: operation.SurfaceCLI},
		}
	}

	if _, err := ops.previewAdd(t.Context(), makeCall(`{"name":"bad","schedule":"0 * * * *","channel":"telegram","destination":"default","workflow":"wf1","overlap":"skip","trigger":{"skill_id":"ops/a","script":"scripts/a.sh"}}`)); err == nil {
		t.Fatal("expected trigger + workflow to be rejected")
	}
	if _, err := ops.previewAdd(t.Context(), makeCall(`{"name":"bad","schedule":"0 * * * *","channel":"telegram","destination":"default","prompt":"hi","context":"full","overlap":"skip","trigger":{"skill_id":"ops/a","script":"scripts/a.sh","mode":"direct_broadcast"}}`)); err == nil {
		t.Fatal("expected direct_broadcast + prompt/context to be rejected")
	}
	if _, err := ops.previewAdd(t.Context(), makeCall(`{"name":"bad","schedule":"0 * * * *","channel":"telegram","destination":"default","prompt":"hi","context":"full","overlap":"skip","trigger":{"skill_id":"ops/a","script":"scripts/a.sh","unknown":true}}`)); err == nil {
		t.Fatal("expected unknown field in trigger JSON to be rejected")
	}

	directInput := `{"name":"direct-job","schedule":"0 * * * *","channel":"telegram","destination":"default","overlap":"skip","trigger":{"skill_id":"ops/a","script":"scripts/a.sh","mode":"direct_broadcast","timeout":"15s"}}`
	prev, err := ops.previewAdd(t.Context(), makeCall(directInput))
	if err != nil {
		t.Fatalf("previewAdd direct_broadcast: %v", err)
	}
	if !strings.Contains(strings.Join(prev.Lines, "\n"), "sha256:"+testTriggerDigest[:12]) {
		t.Fatalf("preview lines missing pinned digest: %v", prev.Lines)
	}

	spec, err := ops.spec(t.Context(), makeCall(directInput))
	if err != nil {
		t.Fatalf("ops.spec direct_broadcast: %v", err)
	}
	job, err := svc.Create(t.Context(), spec)
	if err != nil {
		t.Fatalf("svc.Create direct_broadcast: %v", err)
	}

	if _, err := ops.previewConfirm(t.Context(), makeCall(`{"id":"`+job.ID+`","context":"web_only"}`)); err == nil {
		t.Fatal("expected cron.confirm --context on direct_broadcast job to be rejected")
	}
}

func TestScheduleTriggerExpiredOccurrenceSkipsScriptAndReplayStaysDeterministic(t *testing.T) {
	t.Parallel()
	store := openScheduleTriggerTestDB(t)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	fireAt := now
	job := &Job{
		ID:                    "job-trigger-expired",
		Name:                  "expired-direct",
		CronExpression:        "0 * * * *",
		Timezone:              "UTC",
		OriginChannel:         "telegram",
		OriginDestination:     "default",
		OverlapPolicy:         OverlapSkip,
		CatchUpGraceSeconds:   60,
		State:                 JobActive,
		Version:               1,
		CreatedAt:             now,
		UpdatedAt:             now,
		Context:               ContextFull,
		TriggerSkillID:        "ops/alert",
		TriggerScript:         "scripts/check.sh",
		TriggerScriptSHA256:   testTriggerDigest,
		TriggerMode:           trigger.ModeDirectBroadcast,
		TriggerTimeoutSeconds: 10,
		TriggerAlertOnFailure: true,
	}
	if err := store.InsertJob(t.Context(), job); err != nil {
		t.Fatalf("InsertJob: %v", err)
	}
	occ := &Occurrence{
		ID:              occurrenceID(job.ID, fireAt),
		JobID:           job.ID,
		JobVersion:      job.Version,
		ScheduledForUTC: fireAt,
		State:           OccurrenceFired,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := store.RecordFire(t.Context(), occ); err != nil {
		t.Fatalf("RecordFire: %v", err)
	}

	eval := &stubTriggerEvaluator{outcome: trigger.Outcome{Status: trigger.StatusTriggered, Summary: "stale alert"}}
	notify := &captureNotify{}
	currentTime := fireAt.Add(5 * time.Minute)
	runner, err := NewRunner(&RunnerDeps{
		Jobs:    store,
		Turns:   &captureTurns{},
		Notify:  notify,
		Starter: &captureStarter{},
		Trigger: eval,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	runner.now = func() time.Time { return currentTime }
	payload, err := json.Marshal(firePayload{JobID: job.ID, Instant: fireAt, Expression: job.CronExpression, Timezone: job.Timezone, Chain: false})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	inv := &replayInvocation{payloadInvocation: payloadInvocation{payload: payload}}
	if err := runner.Handle(t.Context(), inv); err != nil {
		t.Fatalf("Handle expired recovery: %v", err)
	}
	if eval.calls.Load() != 0 || notify.calls.Load() != 0 {
		t.Fatalf("expired occurrence ran eval=%d notify=%d, want 0 and 0", eval.calls.Load(), notify.calls.Load())
	}
	gotOcc, found, err := store.OccurrenceByFire(t.Context(), job.ID, fireAt)
	if err != nil || !found || gotOcc.State != OccurrenceExpired {
		t.Fatalf("occ = (%+v, %v, %v), want state=expired", gotOcc, found, err)
	}

	fireAt2 := now.Add(time.Hour)
	occ2 := &Occurrence{
		ID:              occurrenceID(job.ID, fireAt2),
		JobID:           job.ID,
		JobVersion:      job.Version,
		ScheduledForUTC: fireAt2,
		State:           OccurrenceFired,
		CreatedAt:       fireAt2,
		UpdatedAt:       fireAt2,
	}
	if err := store.RecordFire(t.Context(), occ2); err != nil {
		t.Fatalf("RecordFire 2: %v", err)
	}
	payload2, err := json.Marshal(firePayload{JobID: job.ID, Instant: fireAt2, Expression: job.CronExpression, Timezone: job.Timezone, Chain: false})
	if err != nil {
		t.Fatalf("marshal payload 2: %v", err)
	}
	journaledTrigger, err := json.Marshal(triggerActionResult{
		Outcome: trigger.Outcome{Status: trigger.StatusTriggered, Summary: "already journaled"},
	})
	if err != nil {
		t.Fatalf("marshal triggerActionResult: %v", err)
	}
	inv2 := &replayInvocation{
		payloadInvocation: payloadInvocation{payload: payload2},
		actions:           map[string][]byte{actionTrigger: journaledTrigger},
	}
	currentTime = fireAt2.Add(5 * time.Minute)
	if err := runner.Handle(t.Context(), inv2); err != nil {
		t.Fatalf("Handle replay after grace: %v", err)
	}
	if eval.calls.Load() != 0 || notify.calls.Load() != 1 {
		t.Fatalf("journaled replay eval=%d notify=%d, want 0 and 1", eval.calls.Load(), notify.calls.Load())
	}
	gotOcc2, found, err := store.OccurrenceByFire(t.Context(), job.ID, fireAt2)
	if err != nil || !found || gotOcc2.State != OccurrenceCompleted {
		t.Fatalf("occ2 = (%+v, %v, %v), want state=completed", gotOcc2, found, err)
	}
}
