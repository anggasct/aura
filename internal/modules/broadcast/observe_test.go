package broadcast

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"
)

type recordingObserver struct {
	mu     sync.Mutex
	events []Observation
	notify chan struct{}
}

func newRecordingObserver() *recordingObserver {
	return &recordingObserver{notify: make(chan struct{}, 1)}
}

func (r *recordingObserver) observe(_ context.Context, observation *Observation) {
	r.mu.Lock()
	r.events = append(r.events, *observation)
	r.mu.Unlock()
	if r.notify != nil {
		select {
		case r.notify <- struct{}{}:
		default:
		}
	}
}

func (r *recordingObserver) snapshot() []Observation {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}

func (r *recordingObserver) results() map[string]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	counts := map[string]int{}
	for _, event := range r.events {
		counts[event.Result]++
	}
	return counts
}

func (r *recordingObserver) find(result string) (Observation, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, event := range r.events {
		if event.Result == result {
			return event, true
		}
	}
	return Observation{}, false
}

func (r *recordingObserver) waitFor(t *testing.T, result string) Observation {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		if obs, ok := r.find(result); ok {
			return obs
		}
		select {
		case <-r.notify:
		case <-timer.C:
			t.Fatalf("timed out waiting for observation %q (have %v)", result, r.results())
		case <-t.Context().Done():
			t.Fatalf("context ended waiting for observation %q (have %v)", result, r.results())
		}
	}
}

func TestObserver_SubmitHeldAndScheduled(t *testing.T) {
	recorder := newRecordingObserver()
	store := newFakeItemStore()
	broadcaster, err := NewBroadcaster(testPolicy(), &fakeRegistry{registered: map[string]bool{"discord": true}}, store, nil, recorder.observe)
	if err != nil {
		t.Fatalf("NewBroadcaster(): %v", err)
	}
	quiet := testPolicy()
	quiet.Quiet = QuietConfig{Enabled: true, Location: time.UTC, StartMin: 1380, EndMin: 420}
	held, err := NewBroadcaster(quiet, &fakeRegistry{registered: map[string]bool{"discord": true}}, newFakeItemStore(), nil, recorder.observe)
	if err != nil {
		t.Fatalf("NewBroadcaster(): %v", err)
	}
	notification := testNotification()
	if _, _, err := broadcaster.Submit(t.Context(), notification); err != nil {
		t.Fatalf("Submit(): %v", err)
	}
	night := testNotification()
	night.IdempotencyKey = "night-key"
	night.CreatedAt = time.Date(2026, 9, 12, 23, 30, 0, 0, time.UTC)
	if _, _, err := held.Submit(t.Context(), night); err != nil {
		t.Fatalf("Submit(): %v", err)
	}
	counts := recorder.results()
	if counts[ResultSubmitted] != 2 {
		t.Errorf("submitted events = %v", counts)
	}
}

func TestObserver_DeliveryLifecycle(t *testing.T) {
	recorder := newRecordingObserver()
	fixture := newRunnerFixture([]sendScript{successOutcome("intent-1")})
	fixture.runner.observer = recorder.observe
	now := freshFixtureTime()
	seedRunItem(fixture, "bcst-1", StateScheduled, now)
	startBroadcastRun(t, fixture, "bcst-1")
	waitBroadcastState(t, fixture, "bcst-1", StateSucceeded)
	delivered := recorder.waitFor(t, ResultDelivered)
	if delivered.Priority != PriorityWarning || delivered.State != StateSucceeded || delivered.Attempts != 1 {
		t.Errorf("delivered observation = %+v", delivered)
	}
	if delivered.Age <= 0 {
		t.Errorf("delivered age = %v, want positive", delivered.Age)
	}
	for _, event := range recorder.snapshot() {
		if event.Result == ResultSubmitted {
			t.Errorf("runner emitted submit observation: %+v", event)
		}
	}
}

func TestObserver_RetryFallbackAndRateDelay(t *testing.T) {
	recorder := newRecordingObserver()
	policy := testRunPolicy()
	policy.DispatchGap = time.Minute
	policy.Fallback = map[string]string{"default": "discord:fallback"}
	policy.MaxAttempts = 1
	fixture := newRunnerFixtureWithPolicy(policy, []sendScript{{outcome: SendOutcome{IntentID: "intent-bad"}}})
	fixture.runner.observer = recorder.observe
	now := time.Now().UTC()
	// One dispatch gap of waiting: waitBroadcastState moves the clock a second
	// per step, so a longer wait does not fit its deadline on a busy machine.
	if _, err := fixture.store.ClaimDispatchSlot(t.Context(), "default", now, time.Minute); err != nil {
		t.Fatalf("pre-claim: %v", err)
	}
	seedRunItem(fixture, "bcst-1", StateScheduled, now)
	fallbackSender := &fakeSender{scripts: []sendScript{successOutcome("intent-fb")}}
	fixture.runner.senders["discord"] = &routeSwitchSender{primary: fixture.sender, fallback: fallbackSender}
	startBroadcastRun(t, fixture, "bcst-1")
	waitBroadcastState(t, fixture, "bcst-1", StateSucceeded)
	recorder.waitFor(t, ResultDelivered)
	counts := recorder.results()
	for _, want := range []string{ResultRateDelayed, ResultFallback, ResultDelivered} {
		if counts[want] != 1 {
			t.Errorf("event %q count = %d, want 1 (%v)", want, counts[want], counts)
		}
	}
	delayed, ok := recorder.find(ResultRateDelayed)
	if !ok || delayed.RateDelay <= 0 {
		t.Errorf("rate delay observation = %+v, %v", delayed, ok)
	}
}
