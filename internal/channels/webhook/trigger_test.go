package webhook

import (
	"context"
	"encoding/json"
	"iter"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/telemetry"
	"github.com/anggasct/aura/internal/platform/trigger"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	platformwebhook "github.com/anggasct/aura/internal/platform/webhook"
)

const testWebhookDigest = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

type stubWebhookTriggerEval struct {
	calls   atomic.Int32
	mu      sync.Mutex
	outcome trigger.Outcome
}

func (e *stubWebhookTriggerEval) Evaluate(_ context.Context, _ *trigger.Spec, _ *trigger.Input) trigger.Outcome {
	e.calls.Add(1)
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.outcome
}

func (e *stubWebhookTriggerEval) set(o trigger.Outcome) {
	e.mu.Lock()
	e.outcome = o
	e.mu.Unlock()
}

type captureWebhookNotifier struct {
	mu   sync.Mutex
	reqs []TriggerNotifyRequest
	err  error
}

func (n *captureWebhookNotifier) Notify(_ context.Context, req *TriggerNotifyRequest) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.reqs = append(n.reqs, *req)
	return n.err
}

type captureWebhookRuntime struct {
	calls atomic.Int32
	mu    sync.Mutex
	reqs  []*turn.TurnRequest
	store *turnstore.TurnStore
}

func (r *captureWebhookRuntime) Run(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	r.calls.Add(1)
	r.mu.Lock()
	r.reqs = append(r.reqs, req)
	store := r.store
	r.mu.Unlock()
	return func(yield func(turn.Event, error) bool) {
		ev1 := turn.Event{ID: "ev-acc-" + req.TurnID, SessionID: req.SessionID, TurnID: req.TurnID, Kind: turn.EventKindTurnAccepted, Sequence: 1, SchemaVersion: 1, Payload: json.RawMessage(`{}`), CreatedAt: time.Now().UTC()}
		ev2 := turn.Event{ID: "ev-done-" + req.TurnID, SessionID: req.SessionID, TurnID: req.TurnID, Kind: turn.EventKindTurnCompleted, Sequence: 2, SchemaVersion: 1, Payload: json.RawMessage(`{}`), CreatedAt: time.Now().UTC()}
		if store != nil {
			_ = store.AppendEvent(ctx, &ev1)
			_ = store.AppendEvent(ctx, &ev2)
		}
		if !yield(ev1, nil) {
			return
		}
		yield(ev2, nil)
	}
}

func webhookTriggerMetricCount(t *testing.T, reader *sdkmetric.ManualReader, result string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricWebhookTriggersTotal {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for i := range sum.DataPoints {
				dp := &sum.DataPoints[i]
				val, _ := dp.Attributes.Value(attribute.Key(telemetry.AttrWebhookResult))
				if val.AsString() == result {
					total += dp.Value
				}
			}
		}
	}
	return total
}

func TestTriggerEventHandlerNoopConcurrentReplayAndPrune(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), platformwebhook.Schema())
	executions, err := platformwebhook.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	sessions := turnstore.NewSessionService(db)
	turns := turnstore.NewTurnStore(db)
	rt := &captureWebhookRuntime{store: turns}
	eval := &stubWebhookTriggerEval{outcome: trigger.Outcome{Status: trigger.StatusNoop, Summary: "ignored"}}
	reader := sdkmetric.NewManualReader()
	recorder, err := telemetry.NewWebhookRecorder(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	if err != nil {
		t.Fatalf("NewWebhookRecorder: %v", err)
	}

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	handler, err := NewTriggerEventHandler(&TriggerHandlerDeps{
		Routes: []platformwebhook.TriggerRoute{{
			KeyID:        "k1",
			EventType:    "deploy",
			SkillID:      "ops/filter",
			Script:       "scripts/filter.sh",
			ScriptSHA256: testWebhookDigest,
			Mode:         trigger.ModeLLMTurn,
		}},
		Evaluator:  eval,
		Sessions:   sessions,
		Events:     turns,
		Executions: executions,
		Runtime:    rt,
		Retention:  time.Hour,
		Clock:      func() time.Time { return now },
		Recorder:   recorder,
	})
	if err != nil {
		t.Fatalf("NewTriggerEventHandler: %v", err)
	}

	ev1 := &platformwebhook.AcceptedEvent{
		KeyID:      "k1",
		Nonce:      "nonce-1",
		BodyDigest: "digest-1",
		Body:       []byte(`{"event_id":"e1","event_type":"deploy"}`),
		Envelope:   platformwebhook.Envelope{EventID: "e1", EventType: "deploy"},
	}

	var wg sync.WaitGroup
	refs := make([]platformwebhook.ExecutionRef, 4)
	errs := make([]error, 4)
	for i := range 4 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, refs[idx], errs[idx] = handler.Handle(t.Context(), ev1)
		}(i)
	}
	wg.Wait()

	for i := range 4 {
		if errs[i] != nil || refs[i].ExecutionID == "" || refs[i].TurnID != "" {
			t.Fatalf("goroutine %d = (%+v, %v), want non-empty ExecutionID and empty TurnID", i, refs[i], errs[i])
		}
		if refs[i].ExecutionID != refs[0].ExecutionID {
			t.Fatalf("concurrent duplicate produced distinct IDs: %s vs %s", refs[i].ExecutionID, refs[0].ExecutionID)
		}
	}
	if eval.calls.Load() != 1 || rt.calls.Load() != 0 {
		t.Fatalf("calls = (eval=%d, runtime=%d), want (1, 0)", eval.calls.Load(), rt.calls.Load())
	}

	conflictEv := *ev1
	conflictEv.BodyDigest = "digest-different"
	if _, _, err := handler.Handle(t.Context(), &conflictEv); !fault.HasCode(err, platformwebhook.ErrorCodeReplayConflict) {
		t.Fatalf("conflict replay err = %v, want %s", err, platformwebhook.ErrorCodeReplayConflict)
	}

	ev2 := &platformwebhook.AcceptedEvent{
		KeyID:      "k1",
		Nonce:      "nonce-2",
		BodyDigest: "digest-2",
		Body:       []byte(`{"event_id":"e2","event_type":"deploy"}`),
		Envelope:   platformwebhook.Envelope{EventID: "e2", EventType: "deploy"},
	}
	handled, ref2, err := handler.Handle(t.Context(), ev2)
	if err != nil || !handled || ref2.TurnID != "" {
		t.Fatalf("second noop = (handled=%v, ref=%+v, err=%v)", handled, ref2, err)
	}

	rec := httptest.NewRecorder()
	writeAccepted(rec, ref2)
	if strings.Contains(rec.Body.String(), "turn_id") {
		t.Fatalf("writeAccepted must omit empty turn_id: %s", rec.Body.String())
	}

	statusStore, err := NewExecutionStatusStore(executions)
	if err != nil {
		t.Fatalf("NewExecutionStatusStore: %v", err)
	}
	st, err := statusStore.ExecutionStatus(t.Context(), ref2.ExecutionID)
	if err != nil || st.State != platformwebhook.StateNoop || st.TurnID != "" {
		t.Fatalf("ExecutionStatus = (%+v, %v), want noop with empty turn_id", st, err)
	}
	stRec := httptest.NewRecorder()
	writeStatus(stRec, &st)
	if strings.Contains(stRec.Body.String(), "turn_id") {
		t.Fatalf("writeStatus must omit empty turn_id: %s", stRec.Body.String())
	}

	if got := webhookTriggerMetricCount(t, reader, trigger.StatusNoop); got != 2 {
		t.Fatalf("webhook.triggers.total (noop) = %d, want 2", got)
	}

	deleted, err := executions.DeleteExpiredTerminal(t.Context(), now.Add(2*time.Hour), 10)
	if err != nil || deleted != 2 {
		t.Fatalf("DeleteExpiredTerminal = (%d, %v), want (2, nil)", deleted, err)
	}
}

func TestTriggerEventHandlerScriptFailedDirectBroadcastAndLLMTurn(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), platformwebhook.Schema())
	executions, err := platformwebhook.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	sessions := turnstore.NewSessionService(db)
	turns := turnstore.NewTurnStore(db)
	rt := &captureWebhookRuntime{store: turns}
	notifier := &captureWebhookNotifier{}
	eval := &stubWebhookTriggerEval{}
	reader := sdkmetric.NewManualReader()
	recorder, err := telemetry.NewWebhookRecorder(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	if err != nil {
		t.Fatalf("NewWebhookRecorder: %v", err)
	}

	now := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	handler, err := NewTriggerEventHandler(&TriggerHandlerDeps{
		Routes: []platformwebhook.TriggerRoute{
			{
				KeyID:          "k1",
				EventType:      "direct",
				SkillID:        "ops/filter",
				Script:         "scripts/filter.sh",
				ScriptSHA256:   testWebhookDigest,
				Mode:           trigger.ModeDirectBroadcast,
				Destination:    "ops",
				AlertOnFailure: true,
			},
			{
				KeyID:        "k1",
				SkillID:      "ops/filter",
				Script:       "scripts/filter.sh",
				ScriptSHA256: testWebhookDigest,
				Mode:         trigger.ModeLLMTurn,
			},
		},
		Evaluator:  eval,
		Sessions:   sessions,
		Events:     turns,
		Executions: executions,
		Runtime:    rt,
		Notifier:   notifier,
		Retention:  time.Hour,
		Clock:      func() time.Time { return now },
		Recorder:   recorder,
	})
	if err != nil {
		t.Fatalf("NewTriggerEventHandler: %v", err)
	}

	unmatched := &platformwebhook.AcceptedEvent{KeyID: "other", Nonce: "n0", BodyDigest: "d0", Envelope: platformwebhook.Envelope{EventID: "e0"}}
	if handled, _, err := handler.Handle(t.Context(), unmatched); err != nil || handled {
		t.Fatalf("unmatched = (handled=%v, err=%v), want (false, nil)", handled, err)
	}

	eval.set(trigger.Outcome{Status: trigger.StatusScriptFailed, ErrorCode: "input_too_large"})
	handled, failRef, err := handler.Handle(t.Context(), &platformwebhook.AcceptedEvent{
		KeyID: "k1", Nonce: "n1", BodyDigest: "d1", Envelope: platformwebhook.Envelope{EventID: "e1", EventType: "direct"},
	})
	if err != nil || !handled || failRef.TurnID != "" {
		t.Fatalf("script_failed = (handled=%v, ref=%+v, err=%v)", handled, failRef, err)
	}
	failRow, err := executions.Execution(t.Context(), failRef.ExecutionID)
	if err != nil || failRow.State != platformwebhook.StateScriptFailed || failRow.ErrorCode != "trigger_failed:input_too_large" {
		t.Fatalf("failRow = (%+v, %v)", failRow, err)
	}
	if len(notifier.reqs) != 1 || notifier.reqs[0].Priority != triggerPriorityWarning || !notifier.reqs[0].Tainted {
		t.Fatalf("script_failed alert = %+v", notifier.reqs)
	}

	eval.set(trigger.Outcome{Status: trigger.StatusTriggered, Summary: "deploy complete"})
	handled, directRef, err := handler.Handle(t.Context(), &platformwebhook.AcceptedEvent{
		KeyID: "k1", Nonce: "n2", BodyDigest: "d2", Envelope: platformwebhook.Envelope{EventID: "e2", EventType: "direct"},
	})
	if err != nil || !handled || directRef.TurnID != "" || rt.calls.Load() != 0 {
		t.Fatalf("direct_broadcast = (handled=%v, ref=%+v, rtCalls=%d, err=%v)", handled, directRef, rt.calls.Load(), err)
	}
	directRow, err := executions.Execution(t.Context(), directRef.ExecutionID)
	if err != nil || directRow.State != platformwebhook.StateCompleted || directRow.TurnID != "" {
		t.Fatalf("directRow = (%+v, %v)", directRow, err)
	}
	if len(notifier.reqs) != 2 || notifier.reqs[1].DestinationAlias != "ops" || !notifier.reqs[1].Tainted {
		t.Fatalf("direct broadcast req = %+v", notifier.reqs)
	}

	eval.set(trigger.Outcome{Status: trigger.StatusTriggered, Summary: "incident", Payload: json.RawMessage(`{"sev":1}`)})
	handled, turnRef, err := handler.Handle(t.Context(), &platformwebhook.AcceptedEvent{
		KeyID: "k1", Nonce: "n3", BodyDigest: "d3", Envelope: platformwebhook.Envelope{EventID: "e3", EventType: "other", Subject: "sub"},
	})
	if err != nil || !handled || turnRef.TurnID == "" || rt.calls.Load() != 1 {
		t.Fatalf("llm_turn = (handled=%v, ref=%+v, rtCalls=%d, err=%v)", handled, turnRef, rt.calls.Load(), err)
	}
	if err := handler.Wait(t.Context()); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if !rt.reqs[0].InputTainted || rt.reqs[0].InputTaintSource != turn.TaintSourceTriggerPayload {
		t.Fatalf("llm_turn taint = (%v, %q)", rt.reqs[0].InputTainted, rt.reqs[0].InputTaintSource)
	}
	if got := webhookTriggerMetricCount(t, reader, trigger.StatusScriptFailed); got != 1 {
		t.Fatalf("script_failed metric = %d, want 1", got)
	}
	if got := webhookTriggerMetricCount(t, reader, trigger.StatusTriggered); got != 2 {
		t.Fatalf("triggered metric = %d, want 2", got)
	}
}

type conflictOnceStore struct {
	ExecutionStore
	skipFirstLookup atomic.Bool
}

func (s *conflictOnceStore) ExecutionByNonce(ctx context.Context, keyID, nonce string) (platformwebhook.Execution, bool, error) {
	if s.skipFirstLookup.CompareAndSwap(true, false) {
		return platformwebhook.Execution{}, false, nil
	}
	return s.ExecutionStore.ExecutionByNonce(ctx, keyID, nonce)
}

func (s *conflictOnceStore) ExecutionByEvent(ctx context.Context, keyID, eventID string) (platformwebhook.Execution, bool, error) {
	if s.skipFirstLookup.Load() {
		return platformwebhook.Execution{}, false, nil
	}
	return s.ExecutionStore.ExecutionByEvent(ctx, keyID, eventID)
}

func TestTriggerDirectBroadcastFailuresConflictReplayAndDispatcherWait(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), platformwebhook.Schema())
	baseExecutions, err := platformwebhook.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	executions := &conflictOnceStore{ExecutionStore: baseExecutions}
	sessions := turnstore.NewSessionService(db)
	turns := turnstore.NewTurnStore(db)
	rt := &captureWebhookRuntime{store: turns}
	notifier := &captureWebhookNotifier{err: fault.New("channel_unavailable", "down")}
	eval := &stubWebhookTriggerEval{outcome: trigger.Outcome{Status: trigger.StatusTriggered, Summary: "deploy"}}
	reader := sdkmetric.NewManualReader()
	recorder, err := telemetry.NewWebhookRecorder(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	if err != nil {
		t.Fatalf("NewWebhookRecorder: %v", err)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	handler, err := NewTriggerEventHandler(&TriggerHandlerDeps{
		Routes: []platformwebhook.TriggerRoute{
			{
				KeyID:        "k1",
				EventType:    "direct",
				SkillID:      "ops/a",
				Script:       "scripts/a.sh",
				ScriptSHA256: testWebhookDigest,
				Mode:         trigger.ModeDirectBroadcast,
				Destination:  "ops",
			},
			{
				KeyID:        "k1",
				EventType:    "llm",
				SkillID:      "ops/a",
				Script:       "scripts/a.sh",
				ScriptSHA256: testWebhookDigest,
				Mode:         trigger.ModeLLMTurn,
			},
		},
		Evaluator:  eval,
		Sessions:   sessions,
		Events:     turns,
		Executions: executions,
		Runtime:    rt,
		Notifier:   notifier,
		Retention:  time.Hour,
		Clock:      func() time.Time { return now },
		Recorder:   recorder,
	})
	if err != nil {
		t.Fatalf("NewTriggerEventHandler: %v", err)
	}

	_, failRef, err := handler.Handle(t.Context(), &platformwebhook.AcceptedEvent{
		KeyID: "k1", Nonce: "nf1", BodyDigest: "df1", Envelope: platformwebhook.Envelope{EventID: "ef1", EventType: "direct"},
	})
	if err != nil {
		t.Fatalf("direct_broadcast notify failure err = %v", err)
	}
	failRow, err := baseExecutions.Execution(t.Context(), failRef.ExecutionID)
	if err != nil || failRow.State != platformwebhook.StateFailed || failRow.ErrorCode != "notify_failed:channel_unavailable" {
		t.Fatalf("failRow = (%+v, %v), want failed / notify_failed:channel_unavailable", failRow, err)
	}

	unconfiguredHandler, err := NewTriggerEventHandler(&TriggerHandlerDeps{
		Routes: []platformwebhook.TriggerRoute{{
			KeyID: "k1", EventType: "direct", SkillID: "ops/a", Script: "scripts/a.sh",
			ScriptSHA256: testWebhookDigest, Mode: trigger.ModeDirectBroadcast, Destination: "ops",
		}},
		Evaluator:  eval,
		Sessions:   sessions,
		Events:     turns,
		Executions: baseExecutions,
		Runtime:    rt,
		Retention:  time.Hour,
		Clock:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewTriggerEventHandler(nil notifier): %v", err)
	}
	_, unconfRef, err := unconfiguredHandler.Handle(t.Context(), &platformwebhook.AcceptedEvent{
		KeyID: "k1", Nonce: "nf2", BodyDigest: "df2", Envelope: platformwebhook.Envelope{EventID: "ef2", EventType: "direct"},
	})
	if err != nil {
		t.Fatalf("nil notifier err = %v", err)
	}
	unconfRow, err := baseExecutions.Execution(t.Context(), unconfRef.ExecutionID)
	if err != nil || unconfRow.State != platformwebhook.StateFailed || unconfRow.ErrorCode != "notify_failed:unconfigured" {
		t.Fatalf("unconfRow = (%+v, %v), want failed / notify_failed:unconfigured", unconfRow, err)
	}

	eval.set(trigger.Outcome{Status: trigger.StatusNoop})
	noopEv := &platformwebhook.AcceptedEvent{
		KeyID: "k1", Nonce: "nc1", BodyDigest: "dc1", Envelope: platformwebhook.Envelope{EventID: "ec1", EventType: "direct"},
	}
	_, firstNoop, err := handler.Handle(t.Context(), noopEv)
	if err != nil {
		t.Fatalf("first noop err = %v", err)
	}
	executions.skipFirstLookup.Store(true)
	_, conflictNoop, err := handler.Handle(t.Context(), noopEv)
	if err != nil || conflictNoop.ExecutionID != firstNoop.ExecutionID {
		t.Fatalf("conflict replay noop = (%+v, %v), want %s", conflictNoop, err, firstNoop.ExecutionID)
	}
	if got := webhookTriggerMetricCount(t, reader, trigger.StatusNoop); got != 1 {
		t.Fatalf("noop metric after conflict replay = %d, want 1", got)
	}

	eval.set(trigger.Outcome{Status: trigger.StatusTriggered, Summary: "go"})
	dispatcher, err := NewDispatcher(&DispatcherDeps{
		Sessions:   sessions,
		Events:     turns,
		Executions: executions,
		Runtime:    rt,
		Retention:  time.Hour,
		Clock:      func() time.Time { return now },
		Handlers:   []EventHandler{handler},
	})
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	llmEv := &platformwebhook.AcceptedEvent{
		KeyID: "k1", Nonce: "nl1", BodyDigest: "dl1", Envelope: platformwebhook.Envelope{EventID: "el1", EventType: "llm", Subject: "s"},
	}
	llmRef, err := dispatcher.Dispatch(t.Context(), llmEv)
	if err != nil || llmRef.TurnID == "" {
		t.Fatalf("Dispatch llm_turn = (%+v, %v)", llmRef, err)
	}
	if err := dispatcher.Wait(t.Context()); err != nil {
		t.Fatalf("Dispatcher.Wait: %v", err)
	}
	llmRow, err := baseExecutions.Execution(t.Context(), llmRef.ExecutionID)
	if err != nil || llmRow.State != platformwebhook.StateCompleted {
		t.Fatalf("after Dispatcher.Wait llmRow = (%+v, %v), want completed", llmRow, err)
	}

	executions.skipFirstLookup.Store(true)
	conflictLLM, err := dispatcher.Dispatch(t.Context(), llmEv)
	if err != nil || conflictLLM.ExecutionID != llmRef.ExecutionID || conflictLLM.TurnID != llmRef.TurnID {
		t.Fatalf("conflict replay llm = (%+v, %v), want %+v", conflictLLM, err, llmRef)
	}
}
