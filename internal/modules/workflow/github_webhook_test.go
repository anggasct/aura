package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	gatewaywebhook "github.com/anggasct/aura/internal/platform/webhook"
)

func gitHubSuiteBody(t *testing.T, action string, pull int, sha string) []byte {
	t.Helper()
	pulls := "[]"
	if pull > 0 {
		pulls = `[{"number":42}]`
	}
	body := `{"action":"` + action + `","repository":{"full_name":"org/repo"},` +
		`"check_suite":{"status":"completed","conclusion":"success","head_sha":"` + sha + `",` +
		`"html_url":"https://github.com/org/repo/suites/1","pull_requests":` + pulls + `}}`
	if !json.Valid([]byte(body)) {
		t.Fatalf("fixture body is not valid JSON: %s", body)
	}
	return []byte(body)
}

type countingGitHubRuntime struct {
	durable.Runtime
	mu      sync.Mutex
	signals int
	fail    error
}

func (c *countingGitHubRuntime) Signal(ctx context.Context, run durable.RunRef, name string, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail != nil {
		return c.fail
	}
	c.signals++
	return c.Runtime.Signal(ctx, run, name, payload)
}

func (c *countingGitHubRuntime) setFail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fail = err
}

func (c *countingGitHubRuntime) signalCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.signals
}

func testGitHubAdapter(t *testing.T, store *Store, runtime *countingGitHubRuntime) *GitHubWebhookAdapter {
	t.Helper()
	adapter, err := NewGitHubWebhookAdapter(store, runtime, nil)
	if err != nil {
		t.Fatalf("NewGitHubWebhookAdapter: %v", err)
	}
	return adapter
}

func seedGitHubBinding(t *testing.T, store *Store, durableKey string) string {
	t.Helper()
	ctx := t.Context()
	spec := &Spec{
		ID: "gh-wait-" + durableKey, Goal: "Wait for CI", Version: 1, Source: SourceDefined,
		Steps: []StepSpec{
			{ID: "hold", Executor: ExecutorSpec{Kind: KindWait, Event: strPtr("check_suite.completed")}, Timeout: time.Minute},
		},
	}
	if err := store.SaveDefinition(ctx, spec); err != nil {
		t.Fatalf("SaveDefinition: %v", err)
	}
	summary, err := store.createRun(ctx, &runCreate{Spec: spec, Origin: ownerOrigin(), DurableKey: durableKey})
	if err != nil {
		t.Fatalf("createRun: %v", err)
	}
	if err := store.BindCorrelation(ctx, &Correlation{
		Source: GitHubWebhookSource, EventType: "check_suite.completed", ExternalID: "org/repo#42",
		RunID: summary.ID, SignalName: "wait.hold", DedupeKey: "",
	}); err != nil {
		t.Fatalf("BindCorrelation: %v", err)
	}
	return summary.ID
}

func gitHubDeliveryCount(t *testing.T, store *Store, runID string) int {
	t.Helper()
	rows, err := store.ListCorrelationsByRun(t.Context(), runID)
	if err != nil {
		t.Fatalf("ListCorrelationsByRun: %v", err)
	}
	count := 0
	for i := range rows {
		if rows[i].DedupeKey != "" {
			count++
		}
	}
	return count
}

func gitHubAcceptedEvent(body []byte, digest string) *gatewaywebhook.AcceptedEvent {
	return &gatewaywebhook.AcceptedEvent{KeyID: "github", Nonce: "nonce-abcdefghijklmnop", BodyDigest: digest, Body: body}
}

func gitHubEnvelopeAcceptedEvent(t *testing.T, eventID, nonce string, githubPayload []byte) *gatewaywebhook.AcceptedEvent {
	t.Helper()
	document, err := json.Marshal(gatewaywebhook.Envelope{
		EventID: eventID, Subject: "github delivery", Payload: json.RawMessage(githubPayload),
	})
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	parsed, err := gatewaywebhook.ParseEnvelope(document)
	if err != nil {
		t.Fatalf("ParseEnvelope: %v", err)
	}
	sum := sha256.Sum256(document)
	return &gatewaywebhook.AcceptedEvent{
		KeyID: "github", Nonce: nonce,
		BodyDigest: hex.EncodeToString(sum[:]), Body: document, Envelope: parsed,
	}
}

func startGitHubWaiter(t *testing.T, backend *durabletest.Fake, key string) {
	t.Helper()
	backend.RegisterHandler("waiter", func(ctx context.Context, inv durable.Invocation) error {
		_, ok := inv.Signal(ctx, "wait.hold")
		if !ok {
			return context.Canceled
		}
		return nil
	})
	if _, err := backend.Start(t.Context(), durable.StartRequest{Handler: "waiter", Key: key}); err != nil {
		t.Fatalf("Start: %v", err)
	}
}

func TestNormalizeGitHubCheckSuiteWithPullRequest(t *testing.T) {
	event, isGitHub, err := NormalizeGitHubWebhook(gitHubSuiteBody(t, "completed", 42, "abc123"))
	if err != nil || !isGitHub {
		t.Fatalf("NormalizeGitHubWebhook = %+v, %v, %v; want github event", event, isGitHub, err)
	}
	if event.EventType != "check_suite.completed" || event.ExternalID != "org/repo#42" {
		t.Errorf("normalized = %+v, want suite completion for org/repo#42", event)
	}
	if !strings.Contains(string(event.Payload), `"conclusion":"success"`) {
		t.Errorf("payload = %s, want the conclusion", event.Payload)
	}
}

func TestNormalizeGitHubFallsBackToCommitSHA(t *testing.T) {
	event, isGitHub, err := NormalizeGitHubWebhook(gitHubSuiteBody(t, "completed", 0, "abc123def456"))
	if err != nil || !isGitHub {
		t.Fatalf("NormalizeGitHubWebhook = %+v, %v, %v; want github event", event, isGitHub, err)
	}
	if event.ExternalID != "org/repo@abc123def456" {
		t.Errorf("external id = %q, want commit form", event.ExternalID)
	}
}

func TestNormalizeGitHubRejectsNonGitHubBodies(t *testing.T) {
	for name, body := range map[string][]byte{
		"invalid json": []byte(`{oops`),
		"turn payload": []byte(`{"k":1}`),
		"no suite":     []byte(`{"action":"completed","repository":{"full_name":"org/repo"}}`),
	} {
		t.Run(name, func(t *testing.T) {
			_, isGitHub, err := NormalizeGitHubWebhook(body)
			if err != nil || isGitHub {
				t.Errorf("NormalizeGitHubWebhook = %v, %v; want non-github", isGitHub, err)
			}
		})
	}
}

func TestNormalizeGitHubRejectsMalformedGitHubBodies(t *testing.T) {
	_, isGitHub, err := NormalizeGitHubWebhook([]byte(`{"action":"","repository":{"full_name":"org/repo"},"check_suite":{}}`))
	if err == nil || !isGitHub {
		t.Errorf("expected invalid empty action to fail, got %v, %v", isGitHub, err)
	}
}

func TestGitHubWebhookAdapterRelocatedToWorkflow(t *testing.T) {
	t.Run("ignores non-github events", func(t *testing.T) {
		store := newTestStore(t)
		runtime := &countingGitHubRuntime{Runtime: durabletest.NewFake()}
		adapter := testGitHubAdapter(t, store, runtime)
		handled, _, err := adapter.Handle(t.Context(), gitHubAcceptedEvent([]byte(`{"k":1}`), "digest-1"))
		if err != nil || handled {
			t.Errorf("Handle = %v, %v; want passthrough", handled, err)
		}
	})

	t.Run("unmatched event acknowledges without signal", func(t *testing.T) {
		store := newTestStore(t)
		runtime := &countingGitHubRuntime{Runtime: durabletest.NewFake()}
		adapter := testGitHubAdapter(t, store, runtime)
		handled, ref, err := adapter.Handle(t.Context(), gitHubAcceptedEvent(gitHubSuiteBody(t, "completed", 42, "abc123"), "digest-1"))
		if err != nil || !handled || ref.ExecutionID != "unmatched" {
			t.Fatalf("Handle = %v, %+v, %v; want acknowledged unmatched", handled, ref, err)
		}
		if runtime.signalCount() != 0 {
			t.Errorf("signals = %d, want none for unmatched events", runtime.signalCount())
		}
	})

	t.Run("advances run exactly once across duplicates", func(t *testing.T) {
		ctx := t.Context()
		store := newTestStore(t)
		backend := durabletest.NewFake()
		startGitHubWaiter(t, backend, "durable-1")
		runtime := &countingGitHubRuntime{Runtime: backend}
		adapter := testGitHubAdapter(t, store, runtime)
		runID := seedGitHubBinding(t, store, "durable-1")
		event := gitHubAcceptedEvent(gitHubSuiteBody(t, "completed", 42, "abc123"), "digest-1")
		handled, ref, err := adapter.Handle(ctx, event)
		if err != nil || !handled || ref.ExecutionID != runID {
			t.Fatalf("Handle = %v, %+v, %v; want %s", handled, ref, err, runID)
		}
		again, _, err := adapter.Handle(ctx, event)
		if err != nil || !again {
			t.Fatalf("duplicate Handle = %v, %v; want acknowledged", again, err)
		}
		if runtime.signalCount() != 1 {
			t.Errorf("signals = %d, want 1", runtime.signalCount())
		}
	})

	t.Run("envelope payload resolves binding and dedupes by event_id", func(t *testing.T) {
		ctx := t.Context()
		store := newTestStore(t)
		backend := durabletest.NewFake()
		backend.RegisterHandler("waiter", func(ctx context.Context, inv durable.Invocation) error {
			for range 2 {
				if _, ok := inv.Signal(ctx, "wait.hold"); !ok {
					return context.Canceled
				}
			}
			return nil
		})
		if _, err := backend.Start(ctx, durable.StartRequest{Handler: "waiter", Key: "durable-env"}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		runtime := &countingGitHubRuntime{Runtime: backend}
		adapter := testGitHubAdapter(t, store, runtime)
		runID := seedGitHubBinding(t, store, "durable-env")
		payload := gitHubSuiteBody(t, "completed", 42, "abc123")
		first := gitHubEnvelopeAcceptedEvent(t, "evt-1", "nonce-aaaaaaaaaaaaaaaa", payload)
		handled, ref, err := adapter.Handle(ctx, first)
		if err != nil || !handled || ref.ExecutionID != runID {
			t.Fatalf("first Handle = %v, %+v, %v; want %s", handled, ref, err, runID)
		}
		reserialized := &gatewaywebhook.AcceptedEvent{
			KeyID: "github", Nonce: "nonce-aaaaaaaaaaaaaaaa",
			BodyDigest: "different-digest-for-reserialized-envelope",
			Body:       []byte(`{"event_id":"evt-1","subject":"github delivery","payload":{}}`),
			Envelope:   first.Envelope,
		}
		if _, _, err := adapter.Handle(ctx, reserialized); err != nil {
			t.Fatalf("redelivery Handle: %v", err)
		}
		if runtime.signalCount() != 1 {
			t.Fatalf("signals after redelivery = %d, want 1", runtime.signalCount())
		}
		second := gitHubEnvelopeAcceptedEvent(t, "evt-2", "nonce-bbbbbbbbbbbbbbbb", payload)
		if _, _, err := adapter.Handle(ctx, second); err != nil {
			t.Fatalf("second Handle: %v", err)
		}
		if runtime.signalCount() != 2 {
			t.Errorf("signals = %d, want 2 for distinct event_ids", runtime.signalCount())
		}
	})

	t.Run("signal failure rolls back delivery row for retry", func(t *testing.T) {
		ctx := t.Context()
		store := newTestStore(t)
		backend := durabletest.NewFake()
		startGitHubWaiter(t, backend, "durable-rb")
		runtime := &countingGitHubRuntime{Runtime: backend, fail: errors.New("runtime down")}
		adapter := testGitHubAdapter(t, store, runtime)
		runID := seedGitHubBinding(t, store, "durable-rb")
		event := gitHubAcceptedEvent(gitHubSuiteBody(t, "completed", 42, "abc123"), "digest-rb")
		if _, _, err := adapter.Handle(ctx, event); err == nil {
			t.Fatal("expected signal failure to surface, got nil")
		}
		if gitHubDeliveryCount(t, store, runID) != 0 {
			t.Fatal("failed signal left a delivery row behind")
		}
		runtime.setFail(nil)
		if _, _, err := adapter.Handle(ctx, event); err != nil {
			t.Fatalf("retry Handle: %v", err)
		}
		if runtime.signalCount() != 1 || gitHubDeliveryCount(t, store, runID) != 1 {
			t.Errorf("signals = %d, deliveries = %d; want 1 each", runtime.signalCount(), gitHubDeliveryCount(t, store, runID))
		}
	})
}
