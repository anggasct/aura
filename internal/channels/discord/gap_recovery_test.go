package discord

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/net/websocket"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/sqlite"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type stepClock struct {
	mu  sync.Mutex
	now time.Time
}

func newStepClock(start time.Time) *stepClock {
	return &stepClock{now: start}
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *stepClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type drainGateSink struct {
	inner     *memorySink
	blockID   string
	entered   chan struct{}
	release   chan struct{}
	enterOnce sync.Once
}

func (s *drainGateSink) Accept(ctx context.Context, env *runtimeingress.IngressEnvelope) (runtimeingress.TurnRef, error) {
	if env.ExternalID == s.blockID {
		s.enterOnce.Do(func() { close(s.entered) })
		select {
		case <-s.release:
		case <-ctx.Done():
		}
	}
	return s.inner.Accept(ctx, env)
}

type failingResumeStore struct {
	loadErr   error
	saveErr   error
	deleteErr error
}

func (s *failingResumeStore) Save(ctx context.Context, cursor *ResumeCursor) error {
	return s.saveErr
}

func (s *failingResumeStore) Load(ctx context.Context) (ResumeCursor, bool, error) {
	if s.loadErr != nil {
		return ResumeCursor{}, false, s.loadErr
	}
	return ResumeCursor{}, false, nil
}

func (s *failingResumeStore) Delete(ctx context.Context) error {
	return s.deleteErr
}

func startGapTestAdapter(t *testing.T, gateway *fakeGateway, sink runtimeingress.IngressSink, resumes ResumeStore, logs *logCapture, window time.Duration, clk *stepClock) (*Adapter, context.CancelFunc, chan error) {
	t.Helper()
	t.Setenv("AURA_DISCORD_BOT_TOKEN", testToken)
	logger := slog.New(slog.NewTextHandler(logs, nil))
	cfg := testAdapterConfig()
	cfg.GapClearWindow = configkit.Duration(window)
	adapter, err := newRoutedTestAdapter(t, &cfg, resumes, newFakeEffectRunner(), &fakeMediaStore{}, &fakeSessionEnsurer{}, logger)
	if err != nil {
		t.Fatalf("New(): %v", err)
	}
	adapter.retryBase = 5 * time.Millisecond
	adapter.retryCap = 20 * time.Millisecond
	adapter.invalidDelay = 5 * time.Millisecond
	adapter.rateCap = 50 * time.Millisecond
	adapter.restBase = gateway.self.URL
	adapter.now = clk.Now
	adapter.dial = func(ctx context.Context, url string) (*websocket.Conn, error) {
		type dialResult struct {
			ws  *websocket.Conn
			err error
		}
		result := make(chan dialResult, 1)
		go func() {
			ws, err := websocket.Dial(gateway.url, "", "http://localhost/")
			result <- dialResult{ws, err}
		}()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case outcome := <-result:
			return outcome.ws, outcome.err
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- adapter.Start(ctx, sink) }()
	return adapter, cancel, done
}

func stopTestAdapter(t *testing.T, cancel context.CancelFunc, done chan error) {
	t.Helper()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Start(): %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start() did not return after cancel")
	}
}

func assertHealthyFinding(t *testing.T, findings []health.Finding, account string) {
	t.Helper()
	wantID := "discord/" + account
	if len(findings) != 1 {
		t.Fatalf("Check() returned %d findings, want 1: %+v", len(findings), findings)
	}
	f := findings[0]
	if f.ID != wantID || f.Component != "discord" || f.Code != "ok" || f.Status != health.StatusUp || f.Severity != health.SeverityInfo {
		t.Fatalf("healthy finding = %+v, want ID=%q Component=discord Code=ok Status=up Severity=info", f, wantID)
	}
}

func assertDegradedFinding(t *testing.T, findings []health.Finding, account string) {
	t.Helper()
	wantID := "discord/" + account
	if len(findings) != 1 {
		t.Fatalf("Check() returned %d findings, want 1: %+v", len(findings), findings)
	}
	f := findings[0]
	if f.ID != wantID || f.Component != "discord" || f.Code != "possible_ingress_gap" || f.Status != health.StatusDegraded || f.Severity != health.SeverityWarning || f.Remediation != RemediationReviewGateway {
		t.Fatalf("degraded finding = %+v, want ID=%q Component=discord Code=possible_ingress_gap Status=degraded", f, wantID)
	}
}

func TestAdapter_GapActivatesAndStaysDegradedBeforeWindow(t *testing.T) {
	gateway := newFakeGateway(t, true)
	sink := newMemorySink()
	resumes := &memoryResumeStore{}
	logs := &logCapture{}
	clk := newStepClock(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC))
	adapter, cancel, done := startGapTestAdapter(t, gateway, sink, resumes, logs, 5*time.Minute, clk)
	defer stopTestAdapter(t, cancel, done)

	assertHealthyFinding(t, adapter.Check(t.Context()), "owner")

	first := gateway.nextConn(5 * time.Second)
	gateway.send(first, opHello, helloData(30000), nil, "")
	if frameOp(t, gateway.nextFrame(5*time.Second)) != opIdentify {
		t.Fatal("first frame was not identify")
	}
	if got := adapter.Health(t.Context()); got.Status != runtimechannelhost.ChannelDown {
		t.Fatalf("health before READY = %+v, want down", got)
	}

	gateway.send(first, opDispatch, readyData("session-1", "999"), seqPtr(0), eventReady)
	waitFor(t, 5*time.Second, func() bool {
		return adapter.Health(t.Context()).Status == runtimechannelhost.ChannelHealthy
	}, "healthy after READY")
	assertHealthyFinding(t, adapter.Check(t.Context()), "owner")

	gateway.send(first, opInvalidSession, false, nil, "")
	second := gateway.nextConn(5 * time.Second)
	gateway.send(second, opHello, helloData(30000), nil, "")
	if frameOp(t, gateway.nextFrame(5*time.Second)) != opIdentify {
		t.Fatal("replacement frame was not identify")
	}
	gateway.send(second, opDispatch, readyData("session-2", "999"), seqPtr(0), eventReady)
	gateway.send(second, opDispatch, messageData("2001", "333", "222", "111", "check", []string{"999"}), seqPtr(1), eventMessageCreate)
	waitFor(t, 5*time.Second, func() bool {
		calls, _ := sink.stats("message:2001")
		return calls == 1
	}, "replacement session ready message")

	clk.Advance(4*time.Minute + 59*time.Second)
	assertDegradedFinding(t, adapter.Check(t.Context()), "owner")
	if got := adapter.Health(t.Context()); got.Status != runtimechannelhost.ChannelDegraded {
		t.Fatalf("health before window elapses = %+v, want degraded", got)
	}
}

func TestAdapter_GapDisconnectImmediatelyResetsHealthyWindow(t *testing.T) {
	t.Run("disconnect before window resets timer and offline time does not count", func(t *testing.T) {
		gateway := newFakeGateway(t, false)
		sink := newMemorySink()
		resumes := &memoryResumeStore{}
		logs := &logCapture{}
		clk := newStepClock(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC))
		adapter, cancel, done := startGapTestAdapter(t, gateway, sink, resumes, logs, 5*time.Minute, clk)
		defer stopTestAdapter(t, cancel, done)

		first := gateway.nextConn(5 * time.Second)
		gateway.send(first, opHello, helloData(30000), nil, "")
		gateway.nextFrame(5 * time.Second)
		gateway.send(first, opDispatch, readyData("session-1", "999"), seqPtr(0), eventReady)
		gateway.send(first, opInvalidSession, false, nil, "")

		second := gateway.nextConn(5 * time.Second)
		gateway.send(second, opHello, helloData(30000), nil, "")
		gateway.nextFrame(5 * time.Second)
		gateway.send(second, opDispatch, readyData("session-2", "999"), seqPtr(0), eventReady)
		gateway.send(second, opDispatch, messageData("3001", "333", "222", "111", "hi", []string{"999"}), seqPtr(1), eventMessageCreate)
		waitFor(t, 5*time.Second, func() bool {
			calls, _ := sink.stats("message:3001")
			return calls == 1
		}, "session-2 message")

		clk.Advance(4 * time.Minute)
		assertDegradedFinding(t, adapter.Check(t.Context()), "owner")

		gateway.send(second, opReconnect, nil, nil, "")
		third := gateway.nextConn(5 * time.Second)

		clk.Advance(10 * time.Minute)
		assertDegradedFinding(t, adapter.Check(t.Context()), "owner")
		if got := adapter.Health(t.Context()); got.Status != runtimechannelhost.ChannelDegraded {
			t.Fatalf("health while offline = %+v, want degraded", got)
		}

		gateway.send(third, opHello, helloData(30000), nil, "")
		if frameOp(t, gateway.nextFrame(5*time.Second)) != opResume {
			t.Fatal("session-3 frame was not resume")
		}
		gateway.send(third, opDispatch, map[string]any{}, seqPtr(2), eventResumed)
		gateway.send(third, opDispatch, messageData("3002", "333", "222", "111", "after resume", []string{"999"}), seqPtr(3), eventMessageCreate)
		waitFor(t, 5*time.Second, func() bool {
			calls, _ := sink.stats("message:3002")
			return calls == 1
		}, "session-3 message")

		clk.Advance(4 * time.Minute)
		assertDegradedFinding(t, adapter.Check(t.Context()), "owner")

		clk.Advance(time.Minute)
		assertHealthyFinding(t, adapter.Check(t.Context()), "owner")
		if got := adapter.Health(t.Context()); got.Status != runtimechannelhost.ChannelHealthy {
			t.Fatalf("health after full continuous window = %+v, want healthy", got)
		}
	})

	t.Run("pump exit resets healthy state before post-disconnect drain finishes", func(t *testing.T) {
		srv := newRawWSServer(t, false)
		memSink := newMemorySink()
		gateSink := &drainGateSink{
			inner:   memSink,
			blockID: "message:3101",
			entered: make(chan struct{}),
			release: make(chan struct{}),
		}
		defer func() {
			select {
			case <-gateSink.release:
			default:
				close(gateSink.release)
			}
		}()

		t.Setenv("AURA_DISCORD_BOT_TOKEN", testToken)
		logs := &logCapture{}
		logger := slog.New(slog.NewTextHandler(logs, nil))
		cfg := testAdapterConfig()
		cfg.GapClearWindow = configkit.Duration(5 * time.Minute)
		clk := newStepClock(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC))
		adapter, err := newRoutedTestAdapter(t, &cfg, &memoryResumeStore{}, newFakeEffectRunner(), &fakeMediaStore{}, &fakeSessionEnsurer{}, logger)
		if err != nil {
			t.Fatalf("New(): %v", err)
		}
		adapter.retryBase = 5 * time.Millisecond
		adapter.retryCap = 20 * time.Millisecond
		adapter.invalidDelay = 5 * time.Millisecond
		adapter.restBase = srv.self.URL
		adapter.dialConn = srv.dialConn
		adapter.now = clk.Now

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- adapter.Start(ctx, gateSink) }()
		defer stopTestAdapter(t, cancel, done)

		first := <-srv.conns
		first.sendJSON(t, map[string]any{"op": opHello, "d": helloData(30000)})
		_ = first.nextNonHeartbeat(t, 5*time.Second)
		first.sendJSON(t, map[string]any{"op": opDispatch, "d": readyData("session-1", "999"), "s": 0, "t": eventReady})
		first.sendJSON(t, map[string]any{"op": opInvalidSession, "d": false})

		second := <-srv.conns
		second.sendJSON(t, map[string]any{"op": opHello, "d": helloData(30000)})
		_ = second.nextNonHeartbeat(t, 5*time.Second)
		second.sendJSON(t, map[string]any{"op": opDispatch, "d": readyData("session-2", "999"), "s": 0, "t": eventReady})
		second.sendJSON(t, map[string]any{"op": opDispatch, "d": messageData("3101", "333", "222", "111", "hold", []string{"999"}), "s": 1, "t": eventMessageCreate})

		select {
		case <-gateSink.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for intake handler to enter drain")
		}

		second.sendJSON(t, map[string]any{"op": opReconnect, "d": nil})
		select {
		case <-second.done:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for pump to close connection")
		}

		clk.Advance(10 * time.Minute)
		assertDegradedFinding(t, adapter.Check(t.Context()), "owner")
		if got := adapter.Health(t.Context()); got.Status != runtimechannelhost.ChannelDegraded {
			t.Fatalf("health during post-disconnect drain = %+v, want degraded", got)
		}

		close(gateSink.release)
		select {
		case <-srv.conns:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for reconnect after drain release")
		}
	})
}

func TestAdapter_GapAutoClearAndStateTrackerRecovery(t *testing.T) {
	t.Run("clears via heartbeat ack", func(t *testing.T) {
		gateway := newFakeGateway(t, true)
		sink := newMemorySink()
		resumes := &memoryResumeStore{}
		logs := &logCapture{}
		clk := newStepClock(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC))
		adapter, cancel, done := startGapTestAdapter(t, gateway, sink, resumes, logs, 5*time.Minute, clk)
		defer stopTestAdapter(t, cancel, done)

		first := gateway.nextConn(5 * time.Second)
		gateway.send(first, opHello, helloData(30), nil, "")
		gateway.nextFrame(5 * time.Second)
		gateway.send(first, opDispatch, readyData("session-1", "999"), seqPtr(0), eventReady)
		gateway.send(first, opInvalidSession, false, nil, "")

		second := gateway.nextConn(5 * time.Second)
		gateway.send(second, opHello, helloData(20), nil, "")
		gateway.nextFrame(5 * time.Second)
		gateway.send(second, opDispatch, readyData("session-2", "999"), seqPtr(0), eventReady)
		gateway.send(second, opDispatch, messageData("4001", "333", "222", "111", "hi", []string{"999"}), seqPtr(1), eventMessageCreate)
		waitFor(t, 5*time.Second, func() bool {
			calls, _ := sink.stats("message:4001")
			return calls == 1
		}, "session-2 message")

		clk.Advance(5 * time.Minute)
		waitFor(t, 5*time.Second, func() bool {
			return strings.Contains(logs.String(), "gateway continuity gap cleared")
		}, "heartbeat ack gap clear log")

		logText := logs.String()
		if !strings.Contains(logText, "account=owner") || !strings.Contains(logText, "clear_window=5m0s") {
			t.Errorf("clear log missing expected attributes: %s", logText)
		}
		if got := adapter.Health(t.Context()); got.Status != runtimechannelhost.ChannelHealthy {
			t.Fatalf("health after heartbeat clear = %+v, want healthy", got)
		}
		assertHealthyFinding(t, adapter.Check(t.Context()), "owner")
	})

	t.Run("clears via Check without heartbeat ack", func(t *testing.T) {
		gateway := newFakeGateway(t, false)
		sink := newMemorySink()
		resumes := &memoryResumeStore{}
		logs := &logCapture{}
		clk := newStepClock(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC))
		adapter, cancel, done := startGapTestAdapter(t, gateway, sink, resumes, logs, 5*time.Minute, clk)
		defer stopTestAdapter(t, cancel, done)

		first := gateway.nextConn(5 * time.Second)
		gateway.send(first, opHello, helloData(30000), nil, "")
		gateway.nextFrame(5 * time.Second)
		gateway.send(first, opDispatch, readyData("session-1", "999"), seqPtr(0), eventReady)
		gateway.send(first, opInvalidSession, false, nil, "")

		second := gateway.nextConn(5 * time.Second)
		gateway.send(second, opHello, helloData(30000), nil, "")
		gateway.nextFrame(5 * time.Second)
		gateway.send(second, opDispatch, readyData("session-2", "999"), seqPtr(0), eventReady)
		gateway.send(second, opDispatch, messageData("4002", "333", "222", "111", "hi", []string{"999"}), seqPtr(1), eventMessageCreate)
		waitFor(t, 5*time.Second, func() bool {
			calls, _ := sink.stats("message:4002")
			return calls == 1
		}, "session-2 message")

		clk.Advance(5 * time.Minute)
		if strings.Contains(logs.String(), "gateway continuity gap cleared") {
			t.Fatal("gap cleared before Check without heartbeat ack")
		}

		assertHealthyFinding(t, adapter.Check(t.Context()), "owner")
		if got := adapter.Health(t.Context()); got.Status != runtimechannelhost.ChannelHealthy {
			t.Fatalf("health after Check clear = %+v, want healthy", got)
		}
		if !strings.Contains(logs.String(), "gateway continuity gap cleared") || !strings.Contains(logs.String(), "account=owner") {
			t.Errorf("clear log missing after Check: %s", logs.String())
		}
	})

	t.Run("StateTracker records StatusDegraded to StatusUp recovery on same FindingID", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			cfg := testAdapterConfig()
			logs := &logCapture{}
			clk := newStepClock(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC))
			adapter, err := New(&Deps{
				Config:   &cfg,
				Account:  &cfg.Accounts[0],
				Resumes:  &memoryResumeStore{},
				Effects:  newFakeEffectRunner(),
				Media:    &fakeMediaStore{},
				Sessions: &fakeSessionEnsurer{},
				Logger:   slog.New(slog.NewTextHandler(logs, nil)),
			})
			if err != nil {
				t.Fatalf("New(): %v", err)
			}
			adapter.now = clk.Now

			reg, err := health.NewRegistry((Adapters{adapter}).HealthChecks()...)
			if err != nil {
				t.Fatalf("NewRegistry(): %v", err)
			}
			readiness := health.NewReadiness()
			readiness.SetStarted()

			var recorded []health.Transition
			tracker, err := health.NewStateTracker(
				health.TransitionPolicy{StableFor: 30 * time.Second, Cooldown: time.Minute},
				func(ctx context.Context, tr *health.Transition) error {
					recorded = append(recorded, *tr)
					return nil
				},
				nil,
			)
			if err != nil {
				t.Fatalf("NewStateTracker(): %v", err)
			}

			findings := reg.Evaluate(t.Context())
			if ready, code := readiness.Probe(findings); !ready || code != health.ProbeCodeReady {
				t.Fatalf("initial readiness = (%v, %q), want (true, ready)", ready, code)
			}
			if _, err := tracker.Observe(t.Context(), findings); err != nil {
				t.Fatalf("initial Observe(): %v", err)
			}

			adapter.markGap(t.Context())
			findings = reg.Evaluate(t.Context())
			if ready, code := readiness.Probe(findings); !ready || code != health.ProbeCodeReadyDegraded {
				t.Fatalf("degraded readiness = (%v, %q), want (true, degraded)", ready, code)
			}
			if _, err := tracker.Observe(t.Context(), findings); err != nil {
				t.Fatalf("degraded pending Observe(): %v", err)
			}
			time.Sleep(time.Minute)
			if _, err := tracker.Observe(t.Context(), reg.Evaluate(t.Context())); err != nil {
				t.Fatalf("degraded commit Observe(): %v", err)
			}

			adapter.markSessionHealthy()
			clk.Advance(defaultGapClearWindow)
			findings = reg.Evaluate(t.Context())
			if ready, code := readiness.Probe(findings); !ready || code != health.ProbeCodeReady {
				t.Fatalf("recovered readiness = (%v, %q), want (true, ready)", ready, code)
			}
			if _, err := tracker.Observe(t.Context(), findings); err != nil {
				t.Fatalf("recovered pending Observe(): %v", err)
			}
			time.Sleep(time.Minute)
			if _, err := tracker.Observe(t.Context(), reg.Evaluate(t.Context())); err != nil {
				t.Fatalf("recovered commit Observe(): %v", err)
			}

			if len(recorded) != 3 {
				t.Fatalf("transitions = %+v, want 3 transitions", recorded)
			}
			want := []struct {
				from health.Status
				to   health.Status
				code string
			}{
				{from: health.StatusNone, to: health.StatusUp, code: "ok"},
				{from: health.StatusUp, to: health.StatusDegraded, code: "possible_ingress_gap"},
				{from: health.StatusDegraded, to: health.StatusUp, code: "ok"},
			}
			for i, tc := range want {
				got := recorded[i]
				if got.FindingID != "discord/owner" || got.From != tc.from || got.To != tc.to || got.Code != tc.code {
					t.Errorf("transition[%d] = %+v, want FindingID=discord/owner %s->%s code=%s", i, got, tc.from, tc.to, tc.code)
				}
			}
		})
	})
}

func TestAdapter_RepeatGapAfterClearRequiresFullWindow(t *testing.T) {
	gateway := newFakeGateway(t, false)
	sink := newMemorySink()
	resumes := &memoryResumeStore{}
	logs := &logCapture{}
	clk := newStepClock(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC))
	adapter, cancel, done := startGapTestAdapter(t, gateway, sink, resumes, logs, 5*time.Minute, clk)
	defer stopTestAdapter(t, cancel, done)

	first := gateway.nextConn(5 * time.Second)
	gateway.send(first, opHello, helloData(30000), nil, "")
	gateway.nextFrame(5 * time.Second)
	gateway.send(first, opDispatch, readyData("session-1", "999"), seqPtr(0), eventReady)
	gateway.send(first, opInvalidSession, false, nil, "")

	second := gateway.nextConn(5 * time.Second)
	gateway.send(second, opHello, helloData(30000), nil, "")
	gateway.nextFrame(5 * time.Second)
	gateway.send(second, opDispatch, readyData("session-2", "999"), seqPtr(0), eventReady)
	gateway.send(second, opDispatch, messageData("5001", "333", "222", "111", "first recovery", []string{"999"}), seqPtr(1), eventMessageCreate)
	waitFor(t, 5*time.Second, func() bool {
		calls, _ := sink.stats("message:5001")
		return calls == 1
	}, "session-2 message")

	clk.Advance(5 * time.Minute)
	assertHealthyFinding(t, adapter.Check(t.Context()), "owner")
	if got := adapter.Health(t.Context()); got.Status != runtimechannelhost.ChannelHealthy {
		t.Fatalf("health after first clear = %+v, want healthy", got)
	}

	gateway.send(second, opInvalidSession, false, nil, "")
	third := gateway.nextConn(5 * time.Second)
	assertDegradedFinding(t, adapter.Check(t.Context()), "owner")
	if got := adapter.Health(t.Context()); got.Status != runtimechannelhost.ChannelDegraded {
		t.Fatalf("health after second gap = %+v, want degraded", got)
	}

	gateway.send(third, opHello, helloData(30000), nil, "")
	gateway.nextFrame(5 * time.Second)
	gateway.send(third, opDispatch, readyData("session-3", "999"), seqPtr(0), eventReady)
	gateway.send(third, opDispatch, messageData("5002", "333", "222", "111", "second recovery", []string{"999"}), seqPtr(1), eventMessageCreate)
	waitFor(t, 5*time.Second, func() bool {
		calls, _ := sink.stats("message:5002")
		return calls == 1
	}, "session-3 message")

	clk.Advance(4*time.Minute + 59*time.Second)
	assertDegradedFinding(t, adapter.Check(t.Context()), "owner")

	clk.Advance(time.Second)
	assertHealthyFinding(t, adapter.Check(t.Context()), "owner")
	if got := adapter.Health(t.Context()); got.Status != runtimechannelhost.ChannelHealthy {
		t.Fatalf("health after second clear = %+v, want healthy", got)
	}

	logText := logs.String()
	if got := strings.Count(logText, `msg="gateway continuity gap"`); got != 2 {
		t.Errorf("continuity gap log count = %d, want 2; logs:\n%s", got, logText)
	}
	if got := strings.Count(logText, `msg="gateway continuity gap cleared"`); got != 2 {
		t.Errorf("continuity gap cleared log count = %d, want 2; logs:\n%s", got, logText)
	}
}

func TestCursorErrorCodeAndSafeLogging(t *testing.T) {
	t.Run("cursorErrorCode extracts discord sqlite and fallback codes", func(t *testing.T) {
		cases := map[string]struct {
			err  error
			want string
		}{
			"discord coded error": {
				err:  fault.New(ErrorCodeResumeInvalid, "bad resume url"),
				want: string(ErrorCodeResumeInvalid),
			},
			"wrapped discord coded error": {
				err:  fmt.Errorf("load cursor: %w", fault.New(ErrorCodeInvalidArgument, "missing")),
				want: string(ErrorCodeInvalidArgument),
			},
			"sqlite coded error": {
				err:  fault.New(sqlite.ErrorCodeBusy, "database locked"),
				want: string(sqlite.ErrorCodeBusy),
			},
			"uncoded error": {
				err:  errors.New("plain failure"),
				want: "unknown",
			},
			"nil error": {
				err:  nil,
				want: "unknown",
			},
		}
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				if got := cursorErrorCode(tc.err); got != tc.want {
					t.Errorf("cursorErrorCode(%v) = %q, want %q", tc.err, got, tc.want)
				}
			})
		}
	})

	t.Run("cursor failure and gap logs carry error_code error and account without bot token", func(t *testing.T) {
		gateway := newFakeGateway(t, false)
		sink := newMemorySink()
		resumes := &failingResumeStore{
			loadErr:   fault.New(sqlite.ErrorCodeCorrupt, "channel resume corrupt"),
			saveErr:   fault.New(sqlite.ErrorCodeBusy, "database busy"),
			deleteErr: fault.New(sqlite.ErrorCodeUnavailable, "database unavailable"),
		}
		logs := &logCapture{}
		clk := newStepClock(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC))
		adapter, cancel, done := startGapTestAdapter(t, gateway, sink, resumes, logs, 5*time.Minute, clk)

		first := gateway.nextConn(5 * time.Second)
		gateway.send(first, opHello, helloData(30000), nil, "")
		gateway.nextFrame(5 * time.Second)
		gateway.send(first, opDispatch, readyData("session-1", "999"), seqPtr(0), eventReady)
		gateway.send(first, opInvalidSession, false, nil, "")

		_ = gateway.nextConn(5 * time.Second)
		stopTestAdapter(t, cancel, done)
		_ = adapter

		logText := logs.String()
		if strings.Contains(logText, testToken) {
			t.Fatalf("bot token leaked into logs:\n%s", logText)
		}
		lines := strings.Split(strings.TrimSpace(logText), "\n")
		findLine := func(msg string) string {
			for _, line := range lines {
				if strings.Contains(line, `msg="`+msg+`"`) {
					return line
				}
			}
			return ""
		}

		expected := []struct {
			msg  string
			want []string
		}{
			{
				msg:  "resume cursor unreadable",
				want: []string{"account=owner", "error_code=storage_corrupt", "error="},
			},
			{
				msg:  "resume cursor save failed",
				want: []string{"account=owner", "error_code=storage_busy", "error="},
			},
			{
				msg:  "resume cursor deletion failed",
				want: []string{"account=owner", "error_code=storage_unavailable", "error="},
			},
			{
				msg:  "gateway continuity gap",
				want: []string{"account=owner"},
			},
		}
		for _, tc := range expected {
			line := findLine(tc.msg)
			if line == "" {
				t.Fatalf("missing log line %q in logs:\n%s", tc.msg, logText)
			}
			for _, attr := range tc.want {
				if !strings.Contains(line, attr) {
					t.Errorf("log line %q missing %q: %s", tc.msg, attr, line)
				}
			}
		}
	})
}

func TestAdapters_MultiAccountGapIsolation(t *testing.T) {
	cfg := testAdapterConfig()
	acctA := testAdapterAccount()
	acctA.Name = "home"
	acctB := testAdapterAccount()
	acctB.Name = "kuma"
	cfg.Accounts = []Account{acctA, acctB}

	mk := func(acct *Account) *Adapter {
		t.Helper()
		a, err := New(&Deps{
			Config:   &cfg,
			Account:  acct,
			Resumes:  &memoryResumeStore{},
			Effects:  newFakeEffectRunner(),
			Media:    &fakeMediaStore{},
			Sessions: &fakeSessionEnsurer{},
			Logger:   slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("New(%s): %v", acct.Name, err)
		}
		return a
	}

	home := mk(&cfg.Accounts[0])
	kuma := mk(&cfg.Accounts[1])
	home.markGap(t.Context())

	findings := (Adapters{home, kuma}).Check(t.Context())
	if len(findings) != 2 {
		t.Fatalf("Check() returned %d findings, want 2: %+v", len(findings), findings)
	}
	assertDegradedFinding(t, findings[:1], "home")
	assertHealthyFinding(t, findings[1:], "kuma")
}
