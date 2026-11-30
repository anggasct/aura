package connector

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

type barrierSession struct {
	entered chan struct{}
	release chan struct{}
	closed  atomic.Bool
}

func (s *barrierSession) Request(ctx context.Context, payload []byte) ([]byte, error) {
	var env struct {
		Type string `json:"type"`
		Call string `json:"call"`
	}
	_ = json.Unmarshal(payload, &env)
	if env.Type == typeDescribe {
		return json.Marshal(map[string]any{
			"v":            Version,
			"type":         typeTools,
			"capabilities": []string{},
			"tools": []map[string]any{
				{"name": "read", "input_schema": map[string]any{"type": "object"}},
			},
		})
	}
	select {
	case s.entered <- struct{}{}:
	default:
	}
	select {
	case <-s.release:
		return json.Marshal(map[string]any{
			"v":      Version,
			"type":   typeResult,
			"call":   env.Call,
			"output": map[string]any{"ok": true},
		})
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *barrierSession) Close(context.Context) error {
	s.closed.Store(true)
	return nil
}

type barrierStarter struct {
	sessions []*barrierSession
	starts   atomic.Int32
}

func (s *barrierStarter) StartSession(context.Context, *SessionRequest) (Session, error) {
	idx := int(s.starts.Add(1)) - 1
	return s.sessions[idx], nil
}

func TestConnectorManagerEmptyBootUpsertUpgradeAndRemove(t *testing.T) {
	api := newFakeAPI(t)
	broker, err := toolbroker.New(&toolbroker.Options{HostCapabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	s1 := &barrierSession{entered: make(chan struct{}, 1), release: make(chan struct{})}
	s2 := &barrierSession{entered: make(chan struct{}, 1), release: make(chan struct{})}
	starter := &barrierStarter{sessions: []*barrierSession{s1, s2}}

	mgr, err := NewManager(&ManagerOptions{
		Plugins:    nil,
		Broker:     broker,
		Starter:    starter,
		HTTPClient: api.client(),
		Logger:     slog.New(slog.DiscardHandler),
		Validator: func(json.RawMessage, int64) func(json.RawMessage) (json.RawMessage, error) {
			return func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }
		},
	})
	if err != nil {
		t.Fatalf("NewManager(empty): %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close(context.WithoutCancel(t.Context())) })

	cfg := testConfig(api, &bearerAuth{token: testToken})
	cfg.Tools = []Tool{{Name: "read", Description: "read test"}}

	if err := mgr.UpsertPlugin(t.Context(), &cfg, time.Second); err != nil {
		t.Fatalf("UpsertPlugin(initial): %v", err)
	}
	if _, ok := broker.Definition("plugin_"+cfg.ID+"_read", toolVersion); !ok {
		t.Fatalf("expected plugin_%s_read registered after UpsertPlugin", cfg.ID)
	}

	if err := mgr.UpsertPlugin(t.Context(), &cfg, time.Second); err != nil {
		t.Fatalf("UpsertPlugin(upgrade): %v", err)
	}
	if !s1.closed.Load() {
		t.Fatal("first session was not closed during stop-then-start upgrade")
	}
	if starter.starts.Load() != 2 {
		t.Fatalf("starts = %d, want 2", starter.starts.Load())
	}

	if err := mgr.RemovePlugin(t.Context(), cfg.ID, time.Second); err != nil {
		t.Fatalf("RemovePlugin: %v", err)
	}
	if !s2.closed.Load() {
		t.Fatal("second session was not closed on RemovePlugin")
	}
	if _, ok := broker.Definition("plugin_"+cfg.ID+"_read", toolVersion); ok {
		t.Fatalf("plugin_%s_read still registered after RemovePlugin", cfg.ID)
	}
	if got := mgr.Statuses(); len(got) != 0 {
		t.Fatalf("Statuses after RemovePlugin = %+v, want empty", got)
	}
}

func TestConnectorHostDrainGracefulAndTimeoutForceClose(t *testing.T) {
	api := newFakeAPI(t)
	cfg := testConfig(api, &bearerAuth{token: testToken})
	cfg.Tools = []Tool{{Name: "read", Description: "read test"}}
	tool := &cfg.Tools[0]

	t.Run("graceful drain completes in-flight and rejects new calls", func(t *testing.T) {
		sess := &barrierSession{entered: make(chan struct{}, 1), release: make(chan struct{})}
		h := newHost(&cfg, &barrierStarter{sessions: []*barrierSession{sess}}, api.client(), slog.New(slog.DiscardHandler))
		if _, fail := h.describe(t.Context()); fail != nil {
			t.Fatalf("describe: %+v", fail)
		}

		callDone := make(chan *callFailure, 1)
		go func() {
			_, fail := h.invoke(t.Context(), &call{tool: tool, arguments: json.RawMessage(`{}`)})
			callDone <- fail
		}()
		<-sess.entered

		drainDone := make(chan error, 1)
		go func() {
			drainDone <- h.drainAndClose(t.Context(), 5*time.Second)
		}()

		for !h.draining.Load() {
			slices.Sort([]int{1})
		}
		if _, fail := h.invoke(t.Context(), &call{tool: tool, arguments: json.RawMessage(`{}`)}); fail == nil || fail.code != ErrBackendUnavailable {
			t.Fatalf("invoke while draining = %+v, want ErrBackendUnavailable", fail)
		}

		close(sess.release)
		if fail := <-callDone; fail != nil {
			t.Fatalf("in-flight invoke failed during graceful drain: %+v", fail)
		}
		if err := <-drainDone; err != nil {
			t.Fatalf("drainAndClose: %v", err)
		}
		if !sess.closed.Load() {
			t.Fatal("session was not closed after graceful drain")
		}
	})

	t.Run("timeout force closes stuck session", func(t *testing.T) {
		sess := &barrierSession{entered: make(chan struct{}, 1), release: make(chan struct{})}
		h := newHost(&cfg, &barrierStarter{sessions: []*barrierSession{sess}}, api.client(), slog.New(slog.DiscardHandler))
		if _, fail := h.describe(t.Context()); fail != nil {
			t.Fatalf("describe: %+v", fail)
		}

		callDone := make(chan *callFailure, 1)
		go func() {
			_, fail := h.invoke(t.Context(), &call{tool: tool, arguments: json.RawMessage(`{}`)})
			callDone <- fail
		}()
		<-sess.entered

		_ = h.drainAndClose(t.Context(), 10*time.Millisecond)
		if !sess.closed.Load() {
			t.Fatal("stuck session was not force-closed after drain timeout")
		}
		if fail := <-callDone; fail == nil {
			t.Fatal("stuck call returned nil failure after drain timeout")
		}
	})
}
