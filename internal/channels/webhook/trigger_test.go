package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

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

func TestTriggerNotifyKeyBoundedAndDefaultAlertDestination(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), platformwebhook.Schema())
	executions, err := platformwebhook.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	sessions := turnstore.NewSessionService(db)
	turns := turnstore.NewTurnStore(db)
	rt := &captureWebhookRuntime{}
	notifier := &captureWebhookNotifier{}
	eval := &stubWebhookTriggerEval{outcome: trigger.Outcome{Status: trigger.StatusTriggered, Summary: "hi"}}
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)

	longKey := strings.Repeat("k", 128)
	longEvent1 := strings.Repeat("e", 200)
	longEvent2 := strings.Repeat("f", 200)

	handler, err := NewTriggerEventHandler(&TriggerHandlerDeps{
		Routes: []platformwebhook.TriggerRoute{
			{
				KeyID:        longKey,
				EventType:    "direct",
				SkillID:      "ops/a",
				Script:       "scripts/a.sh",
				ScriptSHA256: testWebhookDigest,
				Mode:         trigger.ModeDirectBroadcast,
				Destination:  "ops",
			},
			{
				KeyID:          longKey,
				EventType:      "fail",
				SkillID:        "ops/a",
				Script:         "scripts/a.sh",
				ScriptSHA256:   testWebhookDigest,
				Mode:           trigger.ModeLLMTurn,
				AlertOnFailure: true,
			},
		},
		Evaluator:               eval,
		Sessions:                sessions,
		Events:                  turns,
		Executions:              executions,
		Runtime:                 rt,
		Notifier:                notifier,
		DefaultAlertDestination: "owner_dm",
		Retention:               time.Hour,
		Clock:                   func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewTriggerEventHandler: %v", err)
	}

	_, _, err = handler.Handle(t.Context(), &platformwebhook.AcceptedEvent{
		KeyID: longKey, Nonce: "n-max-1", BodyDigest: "d-max-1",
		Envelope: platformwebhook.Envelope{EventID: longEvent1, EventType: "direct"},
	})
	if err != nil {
		t.Fatalf("Handle direct: %v", err)
	}

	eval.set(trigger.Outcome{Status: trigger.StatusScriptFailed, ErrorCode: "timeout"})
	_, _, err = handler.Handle(t.Context(), &platformwebhook.AcceptedEvent{
		KeyID: longKey, Nonce: "n-max-2", BodyDigest: "d-max-2",
		Envelope: platformwebhook.Envelope{EventID: longEvent2, EventType: "fail"},
	})
	if err != nil {
		t.Fatalf("Handle fail: %v", err)
	}

	notifier.mu.Lock()
	reqs := append([]TriggerNotifyRequest(nil), notifier.reqs...)
	notifier.mu.Unlock()
	if len(reqs) != 2 {
		t.Fatalf("notify count = %d, want 2", len(reqs))
	}
	for i, req := range reqs {
		if runes := utf8.RuneCountInString(req.Key); runes > 256 {
			t.Errorf("req[%d].Key rune count = %d > 256 (%q)", i, runes, req.Key)
		}
	}
	if reqs[0].Key != triggerNotifyKey("webhook:trigger:", longKey, longEvent1) {
		t.Errorf("direct key = %q, want deterministic sha256 key", reqs[0].Key)
	}
	if reqs[1].Key != triggerNotifyKey("webhook:trigger_failed:", longKey, longEvent2) {
		t.Errorf("alert key = %q, want deterministic sha256 key", reqs[1].Key)
	}
	if reqs[1].DestinationAlias != "owner_dm" {
		t.Errorf("alert DestinationAlias = %q, want owner_dm", reqs[1].DestinationAlias)
	}
}

type blockingTriggerEval struct {
	blockEvent string
	entered    chan struct{}
	release    chan struct{}
}

func (b *blockingTriggerEval) Evaluate(ctx context.Context, _ *trigger.Spec, input *trigger.Input) trigger.Outcome {
	if input != nil && input.EventID == b.blockEvent {
		close(b.entered)
		select {
		case <-b.release:
		case <-ctx.Done():
			return trigger.Outcome{Status: trigger.StatusScriptFailed, ErrorCode: "timeout"}
		}
	}
	return trigger.Outcome{Status: trigger.StatusNoop}
}

func TestTriggerHandlerPerKeyLockParallelAndCancelable(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), platformwebhook.Schema())
	executions, err := platformwebhook.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	sessions := turnstore.NewSessionService(db)
	turns := turnstore.NewTurnStore(db)
	rt := &captureWebhookRuntime{}
	eval := &blockingTriggerEval{
		blockEvent: "ev-slow",
		entered:    make(chan struct{}),
		release:    make(chan struct{}),
	}
	now := time.Date(2026, 12, 1, 16, 0, 0, 0, time.UTC)

	handler, err := NewTriggerEventHandler(&TriggerHandlerDeps{
		Routes: []platformwebhook.TriggerRoute{
			{KeyID: "k1", SkillID: "ops/a", Script: "scripts/a.sh", ScriptSHA256: testWebhookDigest, Mode: trigger.ModeLLMTurn},
			{KeyID: "k2", SkillID: "ops/b", Script: "scripts/b.sh", ScriptSHA256: testWebhookDigest, Mode: trigger.ModeLLMTurn},
		},
		Evaluator:     eval,
		Sessions:      sessions,
		Events:        turns,
		Executions:    executions,
		Runtime:       rt,
		MaxConcurrent: 4,
		Retention:     time.Hour,
		Clock:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewTriggerEventHandler: %v", err)
	}

	slowEvent := &platformwebhook.AcceptedEvent{
		KeyID: "k1", Nonce: "n-slow", BodyDigest: "d-slow",
		Envelope: platformwebhook.Envelope{EventID: "ev-slow", EventType: "ping"},
	}
	slowDone := make(chan error, 1)
	go func() {
		_, _, handleErr := handler.Handle(t.Context(), slowEvent)
		slowDone <- handleErr
	}()

	<-eval.entered

	fastDone := make(chan error, 1)
	go func() {
		_, _, handleErr := handler.Handle(t.Context(), &platformwebhook.AcceptedEvent{
			KeyID: "k2", Nonce: "n-fast", BodyDigest: "d-fast",
			Envelope: platformwebhook.Envelope{EventID: "ev-fast", EventType: "ping"},
		})
		fastDone <- handleErr
	}()

	select {
	case fastErr := <-fastDone:
		if fastErr != nil {
			t.Fatalf("unrelated route failed: %v", fastErr)
		}
	case <-time.After(2 * time.Second):
		close(eval.release)
		t.Fatal("unrelated webhook route was blocked by slow route")
	}

	cancelCtx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, _, dupErr := handler.Handle(cancelCtx, slowEvent)
	if !errors.Is(dupErr, context.DeadlineExceeded) {
		close(eval.release)
		t.Fatalf("waiting duplicate err = %v, want context.DeadlineExceeded", dupErr)
	}

	close(eval.release)
	if slowErr := <-slowDone; slowErr != nil {
		t.Fatalf("slow route err = %v", slowErr)
	}
}

func TestTriggerHandlerReplayReconcilesAcceptedExecution(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), platformwebhook.Schema())
	executions, err := platformwebhook.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	sessions := turnstore.NewSessionService(db)
	turns := turnstore.NewTurnStore(db)
	rt := &captureWebhookRuntime{}
	eval := &stubWebhookTriggerEval{outcome: trigger.Outcome{Status: trigger.StatusNoop}}
	now := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)

	if err := sessions.Create(t.Context(), &turn.Session{
		ID: "sess-reconcile", OwnerID: "webhook:k1", Metadata: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("sessions.Create: %v", err)
	}
	if err := turns.AppendEvent(t.Context(), &turn.Event{
		ID: "evt-1", SessionID: "sess-reconcile", TurnID: "turn-reconcile", Sequence: 1, SchemaVersion: 1,
		Kind: turn.EventKindTurnAccepted, CreatedAt: now, Payload: json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("turns.AppendEvent start: %v", err)
	}
	if err := turns.AppendEvent(t.Context(), &turn.Event{
		ID: "evt-2", SessionID: "sess-reconcile", TurnID: "turn-reconcile", Sequence: 2, SchemaVersion: 1,
		Kind: turn.EventKindTurnCompleted, CreatedAt: now, Payload: json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("turns.AppendEvent complete: %v", err)
	}
	if err := executions.InsertExecution(t.Context(), &platformwebhook.Execution{
		ID: "whex-reconcile", KeyID: "k1", EventID: "ev-rec", Nonce: "n-rec", BodyDigest: "d-rec",
		TurnID: "turn-reconcile", SessionID: "sess-reconcile", State: platformwebhook.StateAccepted,
		CreatedAt: now, UpdatedAt: now, ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("InsertExecution: %v", err)
	}

	handler, err := NewTriggerEventHandler(&TriggerHandlerDeps{
		Routes: []platformwebhook.TriggerRoute{{
			KeyID: "k1", SkillID: "ops/a", Script: "scripts/a.sh", ScriptSHA256: testWebhookDigest, Mode: trigger.ModeLLMTurn,
		}},
		Evaluator:  eval,
		Sessions:   sessions,
		Events:     turns,
		Executions: executions,
		Runtime:    rt,
		Retention:  time.Hour,
		Clock:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewTriggerEventHandler: %v", err)
	}

	handled, ref, err := handler.Handle(t.Context(), &platformwebhook.AcceptedEvent{
		KeyID: "k1", Nonce: "n-rec", BodyDigest: "d-rec",
		Envelope: platformwebhook.Envelope{EventID: "ev-rec", EventType: "ping"},
	})
	if err != nil || !handled || ref.ExecutionID != "whex-reconcile" || ref.TurnID != "turn-reconcile" {
		t.Fatalf("replay Handle = (%v, %+v, %v), want whex-reconcile/turn-reconcile", handled, ref, err)
	}
	row, err := executions.Execution(t.Context(), "whex-reconcile")
	if err != nil || row.State != platformwebhook.StateCompleted || row.ResultEventID != "evt-2" {
		t.Fatalf("reconciled row = (%+v, %v), want completed with result_event_id=evt-2", row, err)
	}
	if eval.calls.Load() != 0 {
		t.Fatalf("evaluator calls on replay = %d, want 0", eval.calls.Load())
	}
}

type stubTriggerScriptSource struct{}

func (stubTriggerScriptSource) ResolveAndVerify(_ context.Context, _, _, _ string) (content []byte, actualSHA256 string, err error) {
	return []byte("#!/bin/sh\nprintf '{\"triggered\":false}\\n'\n"), testWebhookDigest, nil
}

func TestWebhookTriggerHTTPOversizedFailsClosed(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), platformwebhook.Schema())
	executions, err := platformwebhook.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	sessions := turnstore.NewSessionService(db)
	turns := turnstore.NewTurnStore(db)
	rt := &captureWebhookRuntime{store: turns}
	sandboxRunner := trigger.NewSandboxRunner(&trigger.SandboxRunnerConfig{
		Scripts:     stubTriggerScriptSource{},
		StagingRoot: t.TempDir(),
	})
	now := time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	secretVal := "e2e-webhook-secret-0123456789abcdef"

	ring, err := NewKeyRing([]KeyEntry{{ID: "primary", SecretEnv: "WH_SECRET"}}, func(name string) (string, error) {
		if name == "WH_SECRET" {
			return secretVal, nil
		}
		return "", errors.New("secret unavailable")
	})
	if err != nil {
		t.Fatalf("NewKeyRing: %v", err)
	}
	limiter, err := NewRateLimiter(60, clock)
	if err != nil {
		t.Fatalf("NewRateLimiter: %v", err)
	}
	trigHandler, err := NewTriggerEventHandler(&TriggerHandlerDeps{
		Routes: []platformwebhook.TriggerRoute{{
			KeyID:        "primary",
			EventType:    "big_ev",
			SkillID:      "ops/check",
			Script:       "scripts/check.sh",
			ScriptSHA256: testWebhookDigest,
			Mode:         trigger.ModeLLMTurn,
		}},
		Evaluator:  sandboxRunner,
		Sessions:   sessions,
		Events:     turns,
		Executions: executions,
		Runtime:    rt,
		Retention:  time.Hour,
		Clock:      clock,
	})
	if err != nil {
		t.Fatalf("NewTriggerEventHandler: %v", err)
	}
	dispatcher, err := NewDispatcher(&DispatcherDeps{
		Sessions:   sessions,
		Events:     turns,
		Executions: executions,
		Runtime:    rt,
		Retention:  time.Hour,
		Clock:      clock,
		Handlers:   []EventHandler{trigHandler},
	})
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	postHandler, err := NewHandler(Settings{MaxBodySize: 1 << 20, TimestampTolerance: 5 * time.Minute}, ring, limiter, clock, nil, dispatcher)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	statusStore, err := NewExecutionStatusStore(executions)
	if err != nil {
		t.Fatalf("NewExecutionStatusStore: %v", err)
	}
	statusHandler, err := NewStatusHandler(ring, limiter, clock, 5*time.Minute, nil, statusStore)
	if err != nil {
		t.Fatalf("NewStatusHandler: %v", err)
	}

	ts := "1796148000"
	bigBody := []byte(`{"event_id":"ev-big","event_type":"big_ev","subject":"huge","payload":{"blob":"` + strings.Repeat("a", trigger.MaxStdinBytes+32) + `"}}`)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/webhook/event", strings.NewReader(string(bigBody)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(headerKeyID, "primary")
	req.Header.Set(headerTimestamp, ts)
	req.Header.Set(headerNonce, "nonce-big-0123456789")
	req.Header.Set(headerSignature, Sign(secretVal, EventSigningBytes(ts, "nonce-big-0123456789", bigBody)))
	rec := httptest.NewRecorder()
	postHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST big status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var accepted map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &accepted)
	execID, _ := accepted["execution_id"].(string)

	path := platformwebhook.StatusPathPrefix + execID
	stReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, http.NoBody)
	stReq.Header.Set(headerKeyID, "primary")
	stReq.Header.Set(headerTimestamp, ts)
	stReq.Header.Set(headerNonce, "nonce-st-0123456789")
	stReq.Header.Set(headerSignature, Sign(secretVal, StatusSigningBytes(ts, "nonce-st-0123456789", path)))
	stRec := httptest.NewRecorder()
	statusHandler.ServeHTTP(stRec, stReq)
	var stBody map[string]any
	_ = json.Unmarshal(stRec.Body.Bytes(), &stBody)
	if stRec.Code != http.StatusOK || stBody["status"] != platformwebhook.StateScriptFailed || stBody["error_code"] != "trigger_failed:input_too_large" {
		t.Fatalf("GET big status = (%d, %v), want 200/script_failed/trigger_failed:input_too_large", stRec.Code, stBody)
	}
	if rt.calls.Load() != 0 {
		t.Fatalf("runtime calls = %d, want 0", rt.calls.Load())
	}
}

func TestKeyedLocksConcurrentWaitersAndCancel(t *testing.T) {
	t.Parallel()
	var locks keyedLocks
	if err := locks.acquire(t.Context(), "shared"); err != nil {
		t.Fatalf("initial acquire: %v", err)
	}

	const (
		normalWaiters = 4
		cancelWaiters = 2
	)
	var inFlight atomic.Int32
	var completed atomic.Int32
	var cancelDone sync.WaitGroup
	var normalDone sync.WaitGroup

	cancelCtx, cancel := context.WithCancel(t.Context())
	cancelErrs := make(chan error, cancelWaiters)
	for range cancelWaiters {
		cancelDone.Add(1)
		go func() {
			defer cancelDone.Done()
			cancelErrs <- locks.acquire(cancelCtx, "shared")
		}()
	}

	normalErrs := make(chan error, normalWaiters)
	for range normalWaiters {
		normalDone.Add(1)
		go func() {
			defer normalDone.Done()
			if err := locks.acquire(t.Context(), "shared"); err != nil {
				normalErrs <- err
				return
			}
			if cur := inFlight.Add(1); cur != 1 {
				normalErrs <- errors.New("mutual exclusion violated")
			}
			time.Sleep(5 * time.Millisecond)
			inFlight.Add(-1)
			completed.Add(1)
			locks.release("shared")
		}()
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		locks.mu.Lock()
		refs := 0
		if entry := locks.entries["shared"]; entry != nil {
			refs = entry.refs
		}
		locks.mu.Unlock()
		if refs == 1+normalWaiters+cancelWaiters {
			break
		}
		if time.Now().After(deadline) {
			locks.release("shared")
			t.Fatalf("timed out waiting for waiters to enqueue, refs=%d", refs)
		}
		time.Sleep(2 * time.Millisecond)
	}

	cancel()
	cancelDone.Wait()
	close(cancelErrs)
	for err := range cancelErrs {
		if !errors.Is(err, context.Canceled) {
			locks.release("shared")
			t.Fatalf("cancelled waiter err = %v, want context.Canceled", err)
		}
	}

	locks.release("shared")
	normalDone.Wait()
	close(normalErrs)
	for err := range normalErrs {
		t.Fatalf("normal waiter err = %v", err)
	}
	if completed.Load() != normalWaiters {
		t.Fatalf("completed = %d, want %d", completed.Load(), normalWaiters)
	}

	locks.mu.Lock()
	remaining := len(locks.entries)
	locks.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("remaining lock entries = %d, want 0", remaining)
	}
}
