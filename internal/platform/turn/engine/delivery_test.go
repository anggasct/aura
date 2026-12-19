package runtimeengine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/channelhost"
	"github.com/anggasct/aura/internal/platform/turn/ingress"
	"github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/turn/turntest"
)

var errDeliveryBoom = errors.New("boom delivery")

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type capturingAdapter struct {
	mu         sync.Mutex
	requests   []*runtimechannelhost.DeliveryRequest
	deliverErr error
}

func (a *capturingAdapter) Start(_ context.Context, _ runtimeingress.IngressSink) error {
	return nil
}

func (a *capturingAdapter) Deliver(_ context.Context, req *runtimechannelhost.DeliveryRequest) (runtimechannelhost.ProviderReceipt, error) {
	if req != nil {
		copied := *req
		if req.Parts != nil {
			parts := make([]runtimechannelhost.OutputPart, len(req.Parts))
			copy(parts, req.Parts)
			copied.Parts = parts
		}
		if req.ReplyContext != nil {
			raw := make(json.RawMessage, len(req.ReplyContext))
			copy(raw, req.ReplyContext)
			copied.ReplyContext = raw
		}
		a.mu.Lock()
		a.requests = append(a.requests, &copied)
		a.mu.Unlock()
	}
	if a.deliverErr != nil {
		return runtimechannelhost.ProviderReceipt{}, a.deliverErr
	}
	return runtimechannelhost.ProviderReceipt{ProviderID: "fake", ExternalID: "ext-1", At: time.Now().UTC()}, nil
}

func (a *capturingAdapter) Health(_ context.Context) runtimechannelhost.ChannelHealth {
	return runtimechannelhost.ChannelHealth{Status: runtimechannelhost.ChannelHealthy}
}

func (a *capturingAdapter) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.requests)
}

func (a *capturingAdapter) first() *runtimechannelhost.DeliveryRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.requests) == 0 {
		return nil
	}
	return a.requests[0]
}

func channelTurnRequest(sessionID, turnID string) *turn.TurnRequest {
	return &turn.TurnRequest{
		TurnID:       turnID,
		SessionID:    sessionID,
		PrincipalID:  "user-1",
		Origin:       turn.Origin("discord:test"),
		Parts:        []runtimeingress.InputPart{{Text: "hello"}},
		ReplyContext: json.RawMessage(`{"channel_id":"333","message_id":"999"}`),
	}
}

func textStep(text string) turntest.FakeStep {
	raw := json.RawMessage(`{"text":` + strconv.Quote(text) + `}`)
	return turntest.FakeStep{Kind: turn.EventKindMessageCompleted, Payload: raw}
}

func TestDeliveryExcludesToolEventText(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		executor := turntest.NewFakeExecutor([]turntest.FakeStep{
			messageTextStep("Looking through notes"),
			textStep("final answer"),
		})
		capture := &capturingAdapter{}
		engine, db, _ := newTestRuntime(t, Deps{Config: testLimits(2, 4), Channels: []runtimechannelhost.ChannelPort{capture}}, executor)
		mustCreateSession(t, db, "channel:333")

		req := channelTurnRequest("channel:333", "turn-deliver-tool-text")
		if _, err := collect(t, engine, req); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if capture.count() != 1 {
			t.Fatalf("deliveries = %d, want 1", capture.count())
		}
		parts := capture.first().Parts
		if len(parts) != 1 || parts[0].Text != "final answer" {
			t.Fatalf("parts = %+v, want only the final answer", parts)
		}
	})
}

func TestDeliverCompletedTextTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		executor := turntest.NewFakeExecutor([]turntest.FakeStep{textStep("hello from model")})
		capture := &capturingAdapter{}
		engine, db, _ := newTestRuntime(t, Deps{Config: testLimits(2, 4), Channels: []runtimechannelhost.ChannelPort{capture}}, executor)
		mustCreateSession(t, db, "channel:333")

		req := channelTurnRequest("channel:333", "turn-deliver-1")
		events, err := collect(t, engine, req)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if last := events[len(events)-1]; last.Kind != turn.EventKindTurnCompleted {
			t.Fatalf("terminal kind = %q, want turn.completed", last.Kind)
		}
		if got := capture.count(); got != 1 {
			t.Fatalf("Deliver calls = %d, want 1", got)
		}
		delivered := capture.first()
		if delivered.Channel != "discord:test" {
			t.Errorf("Channel = %q, want discord:test", delivered.Channel)
		}
		if delivered.ConversationID != "channel:333" {
			t.Errorf("ConversationID = %q, want channel:333", delivered.ConversationID)
		}
		if string(delivered.ReplyContext) != `{"channel_id":"333","message_id":"999"}` {
			t.Errorf("ReplyContext = %s, want origin reference", delivered.ReplyContext)
		}
		if len(delivered.Parts) != 1 || delivered.Parts[0].Text != "hello from model" {
			t.Errorf("Parts = %+v, want single hello part", delivered.Parts)
		}
		if delivered.IdempotencyKey != "turn-deliver-1" || delivered.EffectID != "turn-deliver-1" {
			t.Errorf("idempotency = %q/%q, want turn-deliver-1", delivered.IdempotencyKey, delivered.EffectID)
		}
	})
}

func TestReprocessDoesNotRedeliver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		executor := turntest.NewFakeExecutor([]turntest.FakeStep{textStep("once")})
		capture := &capturingAdapter{}
		engine, db, _ := newTestRuntime(t, Deps{Config: testLimits(2, 4), Channels: []runtimechannelhost.ChannelPort{capture}}, executor)
		mustCreateSession(t, db, "channel:333")

		req := channelTurnRequest("channel:333", "turn-once")
		req.IdempotencyKey = "ext-once"
		if _, err := collect(t, engine, req); err != nil {
			t.Fatalf("first Run: %v", err)
		}
		if got := capture.count(); got != 1 {
			t.Fatalf("first Deliver calls = %d, want 1", got)
		}
		second := channelTurnRequest("channel:333", "turn-once-retry")
		second.IdempotencyKey = "ext-once"
		if _, err := collect(t, engine, second); err != nil {
			t.Fatalf("second Run: %v", err)
		}
		if got := capture.count(); got != 1 {
			t.Fatalf("Deliver calls after reprocess = %d, want 1", got)
		}
		if err := engine.deliverFinalMessage(context.Background(), req, completedMessage(engine, req, nil)); err != nil {
			code, ok := fault.CodeOf[turn.ErrorCode](err)
			if !ok {
				t.Fatalf("re-deliver returned untyped %v", err)
			}
			_ = code
		}
		if got := capture.count(); got != 1 {
			t.Fatalf("Deliver calls after direct reprocess = %d, want 1", got)
		}
		if executor.StartCount() != 1 {
			t.Errorf("executor starts = %d, want 1", executor.StartCount())
		}
	})
}

func TestDeliveryFailureMarksTurnFailed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		executor := turntest.NewFakeExecutor([]turntest.FakeStep{textStep("needs reply")})
		capture := &capturingAdapter{deliverErr: errDeliveryBoom}
		engine, db, _ := newTestRuntime(t, Deps{Config: testLimits(2, 4), Channels: []runtimechannelhost.ChannelPort{capture}}, executor)
		mustCreateSession(t, db, "channel:333")
		var logs lockedBuffer
		engine.logger = slog.New(slog.NewTextHandler(&logs, nil))

		req := channelTurnRequest("channel:333", "turn-fail-delivery")
		events, err := collect(t, engine, req)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		last := events[len(events)-1]
		if last.Kind != turn.EventKindTurnFailed {
			t.Fatalf("terminal kind = %q, want turn.failed", last.Kind)
		}
		var payload struct {
			Code turn.ErrorCode `json:"code"`
		}
		if err := json.Unmarshal(last.Payload, &payload); err != nil {
			t.Fatalf("decode terminal payload: %v", err)
		}
		if payload.Code != turn.ErrorCodeDeliveryFailed {
			t.Fatalf("terminal code = %q, want delivery_failed", payload.Code)
		}
		if got := capture.count(); got != 1 {
			t.Fatalf("Deliver calls = %d, want 1 without blind retry", got)
		}
		logged := logs.String()
		if !strings.Contains(logged, "turn delivery failed") || !strings.Contains(logged, "turn-fail-delivery") || !strings.Contains(logged, "boom delivery") {
			t.Errorf("missing error log carrying the delivery failure: %q", logged)
		}
		stored, err := engine.dedupe.ListTurnEvents(context.Background(), "channel:333", "turn-fail-delivery")
		if err != nil {
			t.Fatalf("ListTurnEvents: %v", err)
		}
		var completed, failed int
		var messagePayload json.RawMessage
		for _, ev := range stored {
			switch ev.Kind {
			case turn.EventKindTurnCompleted:
				completed++
			case turn.EventKindTurnFailed:
				failed++
			case turn.EventKindMessageCompleted:
				messagePayload = ev.Payload
			}
		}
		if completed != 0 || failed != 1 {
			t.Errorf("stored completed=%d failed=%d, want 0 and 1", completed, failed)
		}
		if string(messagePayload) == "" {
			t.Error("model text event missing after failed delivery")
		}
		var decoded map[string]string
		if err := json.Unmarshal(messagePayload, &decoded); err != nil || decoded["text"] != "needs reply" {
			t.Errorf("history payload = %s, want original text intact", messagePayload)
		}
	})
}

func TestFinalMessageWithoutPartsSkipsDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture := &capturingAdapter{}
		engine, db, _ := newTestRuntime(t, Deps{Config: testLimits(2, 4), Channels: []runtimechannelhost.ChannelPort{capture}}, turntest.NewFakeExecutor(nil))
		mustCreateSession(t, db, "channel:333")

		direct := &turn.TurnRequest{
			TurnID:       "turn-empty-direct",
			SessionID:    "channel:333",
			Origin:       turn.Origin("discord:test"),
			ReplyContext: json.RawMessage(`{"channel_id":"333","message_id":"999"}`),
		}
		skipErr := engine.deliverFinalMessage(context.Background(), direct, &finalMessage{Kind: finalNone, Parts: []string{}})
		code, ok := fault.CodeOf[turn.ErrorCode](skipErr)
		if !ok || code != turn.ErrorCodeDeliverySkipped {
			t.Fatalf("skip code = %q (ok=%v), want delivery_skipped", code, ok)
		}
		if got := capture.count(); got != 0 {
			t.Fatalf("Deliver calls = %d, want 0", got)
		}
	})
}

func TestMissingAdapterFailsChannelTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		executor := turntest.NewFakeExecutor([]turntest.FakeStep{textStep("hello")})
		engine, db, _ := newTestRuntime(t, Deps{Config: testLimits(2, 4)}, executor)
		mustCreateSession(t, db, "channel:333")

		req := channelTurnRequest("channel:333", "turn-no-adapter")
		events, err := collect(t, engine, req)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if last := events[len(events)-1]; last.Kind != turn.EventKindTurnFailed {
			t.Fatalf("terminal kind = %q, want turn.failed", last.Kind)
		}
		var payload struct {
			Code turn.ErrorCode `json:"code"`
		}
		if err := json.Unmarshal(events[len(events)-1].Payload, &payload); err != nil {
			t.Fatalf("decode terminal payload: %v", err)
		}
		if payload.Code != turn.ErrorCodeDeliveryFailed {
			t.Fatalf("terminal code = %q, want delivery_failed", payload.Code)
		}
	})
}

func TestTerminalTurnSkipsWithoutAdapter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		executor := turntest.NewFakeExecutor([]turntest.FakeStep{textStep("terminal text")})
		engine, db, _ := newTestRuntime(t, Deps{Config: testLimits(2, 4)}, executor)
		mustCreateSession(t, db, "session-a")

		req := sampleRequest("session-a", "turn-terminal-skip")
		events, err := collect(t, engine, req)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if last := events[len(events)-1]; last.Kind != turn.EventKindTurnCompleted {
			t.Fatalf("terminal kind = %q, want turn.completed", last.Kind)
		}
	})
}

func TestDeliveryExtractsMessageModelText(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		messagePayload := json.RawMessage(`{"content":{"role":"model","parts":[{"text":"model hello"}]},"partial":false}`)
		executor := turntest.NewFakeExecutor([]turntest.FakeStep{{Kind: turnstore.EventKindMessage, Payload: messagePayload}})
		capture := &capturingAdapter{}
		engine, db, _ := newTestRuntime(t, Deps{Config: testLimits(2, 4), Channels: []runtimechannelhost.ChannelPort{capture}}, executor)
		mustCreateSession(t, db, "channel:333")

		req := channelTurnRequest("channel:333", "turn-message-text")
		events, err := collect(t, engine, req)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if last := events[len(events)-1]; last.Kind != turn.EventKindTurnCompleted {
			t.Fatalf("terminal kind = %q, want turn.completed", last.Kind)
		}
		if got := capture.count(); got != 1 {
			t.Fatalf("Deliver calls = %d, want 1", got)
		}
		if parts := capture.first().Parts; len(parts) != 1 || parts[0].Text != "model hello" {
			t.Errorf("Parts = %+v, want model hello", parts)
		}
	})
}

func TestDeliveryRetryAfterFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		executor := turntest.NewFakeExecutor(nil)
		capture := &capturingAdapter{deliverErr: errDeliveryBoom}
		engine, db, _ := newTestRuntime(t, Deps{Config: testLimits(2, 4), Channels: []runtimechannelhost.ChannelPort{capture}}, executor)
		mustCreateSession(t, db, "channel:333")

		req := channelTurnRequest("channel:333", "turn-retry-failure")
		events := []turn.Event{{Kind: turn.EventKindMessageCompleted, Payload: json.RawMessage(`{"text":"needs reply"}`)}}

		firstErr := engine.deliverFinalMessage(context.Background(), req, completedMessage(engine, req, events))
		if code, ok := fault.CodeOf[turn.ErrorCode](firstErr); !ok || code != turn.ErrorCodeDeliveryFailed {
			t.Fatalf("first code = %q (ok=%v), want delivery_failed", code, ok)
		}
		if got := capture.count(); got != 1 {
			t.Fatalf("first Deliver calls = %d, want 1", got)
		}
		secondErr := engine.deliverFinalMessage(context.Background(), req, completedMessage(engine, req, events))
		if code, ok := fault.CodeOf[turn.ErrorCode](secondErr); !ok || code != turn.ErrorCodeDeliveryFailed {
			t.Fatalf("second code = %q (ok=%v), want delivery_failed retry, never nil-success without delivery", code, ok)
		}
		if got := capture.count(); got != 2 {
			t.Fatalf("second Deliver calls = %d, want 2 (retry must re-attempt)", got)
		}
		capture.deliverErr = nil
		if err := engine.deliverFinalMessage(context.Background(), req, completedMessage(engine, req, events)); err != nil {
			t.Fatalf("third deliver: %v", err)
		}
		if got := capture.count(); got != 3 {
			t.Fatalf("third Deliver calls = %d, want 3", got)
		}
	})
}

func TestMissingAdapterFailureIsRetryable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		executor := turntest.NewFakeExecutor(nil)
		engine, db, _ := newTestRuntime(t, Deps{Config: testLimits(2, 4)}, executor)
		mustCreateSession(t, db, "channel:333")

		req := channelTurnRequest("channel:333", "turn-no-adapter-retry")
		events := []turn.Event{{Kind: turn.EventKindMessageCompleted, Payload: json.RawMessage(`{"text":"hello"}`)}}
		if err := engine.deliverFinalMessage(context.Background(), req, completedMessage(engine, req, events)); err == nil {
			t.Fatal("missing adapter must return delivery_failed, got nil")
		} else if code, ok := fault.CodeOf[turn.ErrorCode](err); !ok || code != turn.ErrorCodeDeliveryFailed {
			t.Fatalf("code = %q (ok=%v), want delivery_failed", code, ok)
		}
		capture := &capturingAdapter{}
		configured, _, _ := newTestRuntime(t, Deps{Config: testLimits(2, 4), Channels: []runtimechannelhost.ChannelPort{capture}}, executor)
		if err := configured.deliverFinalMessage(context.Background(), req, completedMessage(configured, req, events)); err != nil {
			t.Fatalf("retry after adapter configured: %v", err)
		}
		if got := capture.count(); got != 1 {
			t.Fatalf("Deliver calls = %d, want 1 after retry", got)
		}
	})
}

func TestDeliveredEntriesExpireAfterDedupeWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		executor := turntest.NewFakeExecutor(nil)
		capture := &capturingAdapter{}
		engine, db, _ := newTestRuntime(t, Deps{Config: testLimits(2, 4), Channels: []runtimechannelhost.ChannelPort{capture}}, executor)
		mustCreateSession(t, db, "channel:333")

		req := channelTurnRequest("channel:333", "turn-expire")
		events := []turn.Event{{Kind: turn.EventKindMessageCompleted, Payload: json.RawMessage(`{"text":"hello"}`)}}
		if err := engine.deliverFinalMessage(context.Background(), req, completedMessage(engine, req, events)); err != nil {
			t.Fatalf("first deliver: %v", err)
		}
		if got := capture.count(); got != 1 {
			t.Fatalf("first Deliver calls = %d, want 1", got)
		}
		if err := engine.deliverFinalMessage(context.Background(), req, completedMessage(engine, req, events)); err != nil {
			t.Fatalf("deduped redeliver: %v", err)
		}
		if got := capture.count(); got != 1 {
			t.Fatalf("Deliver calls after dedupe = %d, want 1", got)
		}
		engine.mu.Lock()
		engine.delivered[req.TurnID] = time.Now().UTC().Add(-dedupeWindow - time.Minute)
		engine.mu.Unlock()
		if engine.hasDelivered(req.TurnID) {
			t.Fatal("hasDelivered = true for expired entry, want false")
		}
		if err := engine.deliverFinalMessage(context.Background(), req, completedMessage(engine, req, events)); err != nil {
			t.Fatalf("deliver after expiry: %v", err)
		}
		if got := capture.count(); got != 2 {
			t.Fatalf("Deliver calls after expiry = %d, want 2", got)
		}
	})
}

type namedCapturingAdapter struct {
	*capturingAdapter
	name string
}

func (a *namedCapturingAdapter) ChannelName() string {
	return a.name
}

func TestDeliveryLeavesThroughTheOriginAccountAdapter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		executor := turntest.NewFakeExecutor(nil)
		home := &namedCapturingAdapter{capturingAdapter: &capturingAdapter{}, name: "discord:home"}
		kuma := &namedCapturingAdapter{capturingAdapter: &capturingAdapter{}, name: "discord:kuma"}
		engine, db, _ := newTestRuntime(t, Deps{Config: testLimits(2, 4), Channels: []runtimechannelhost.ChannelPort{home, kuma}}, executor)
		mustCreateSession(t, db, "channel:333")
		events := []turn.Event{{Kind: turn.EventKindMessageCompleted, Payload: json.RawMessage(`{"text":"hi from kuma"}`)}}

		req := channelTurnRequest("channel:333", "turn-account-kuma")
		req.Origin = turn.Origin("discord:kuma")
		if err := engine.deliverFinalMessage(context.Background(), req, completedMessage(engine, req, events)); err != nil {
			t.Fatalf("deliver: %v", err)
		}
		if home.count() != 0 || kuma.count() != 1 {
			t.Fatalf("deliveries home=%d kuma=%d, want only kuma", home.count(), kuma.count())
		}

		gone := channelTurnRequest("channel:333", "turn-account-gone")
		gone.Origin = turn.Origin("discord:gone")
		err := engine.deliverFinalMessage(context.Background(), gone, completedMessage(engine, gone, events))
		if code, ok := fault.CodeOf[turn.ErrorCode](err); !ok || code != turn.ErrorCodeDeliveryFailed {
			t.Fatalf("unconfigured account code = %q (ok=%v), want delivery_failed", code, ok)
		}
		if home.count() != 0 || kuma.count() != 1 {
			t.Fatalf("unconfigured account leaked through another bot: home=%d kuma=%d", home.count(), kuma.count())
		}
	})
}

func completedMessage(engine *Engine, req *turn.TurnRequest, events []turn.Event) *finalMessage {
	final := engine.planFinalMessage(context.Background(), req, events, turnEnd{})
	return &final
}

func TestPlanDeliveryCarriesAdmissionTaint(t *testing.T) {
	executor := turntest.NewFakeExecutor(nil)
	capture := &capturingAdapter{}
	engine, _, _ := newTestRuntime(t, Deps{Config: testLimits(2, 4), Channels: []runtimechannelhost.ChannelPort{capture}}, executor)
	events := []turn.Event{{Kind: turn.EventKindMessageCompleted, Payload: json.RawMessage(`{"text":"hello"}`)}}

	clean := channelTurnRequest("channel:333", "turn-clean")
	plannedClean, err := engine.planDelivery(clean, completedMessage(engine, clean, events))
	if err != nil {
		t.Fatalf("planDelivery clean: %v", err)
	}
	if plannedClean.request.Tainted {
		t.Error("clean turn planned a tainted delivery")
	}

	tainted := channelTurnRequest("channel:333", "turn-tainted")
	tainted.Knowledge = []string{"notes"}
	plannedTainted, err := engine.planDelivery(tainted, completedMessage(engine, tainted, events))
	if err != nil {
		t.Fatalf("planDelivery tainted: %v", err)
	}
	if !plannedTainted.request.Tainted {
		t.Error("tainted turn planned a clean delivery")
	}
}

func TestMessageCompletedTextsExcludesThoughtParts(t *testing.T) {
	payload := json.RawMessage(`{"content":{"role":"model","parts":[{"text":"secret thinking","thought":true},{"text":"public reply"}]}}`)
	got := messageCompletedTexts(payload)
	if len(got) != 1 || got[0] != "public reply" {
		t.Fatalf("messageCompletedTexts = %v, want [public reply]", got)
	}
}
