package runtimeengine

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type blockingCancelExecutor struct {
	started chan struct{}
}

func (e *blockingCancelExecutor) Execute(ctx context.Context, _ *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	return func(yield func(turn.Event, error) bool) {
		select {
		case e.started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		yield(turn.Event{}, ctx.Err())
	}
}

func TestEngineOnTurnCancelFiresOnStopNotOnPreemption(t *testing.T) {
	t.Run("fires on explicit cancel", func(t *testing.T) {
		var called atomic.Int32
		exec := &blockingCancelExecutor{started: make(chan struct{}, 1)}
		eng, db, _ := newTestRuntime(t, Deps{
			Config: testLimits(4, 16).withTurnTimeout(5 * time.Second),
			OnTurnCancel: func(_ context.Context, req *turn.TurnRequest) {
				if req != nil && req.SessionID == "sess-cancel-hook" {
					called.Add(1)
				}
			},
		}, exec)
		mustCreateSession(t, db, "sess-cancel-hook")

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			for range eng.Run(ctx, &turn.TurnRequest{
				TurnID:         "t-cancel-1",
				SessionID:      "sess-cancel-hook",
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				Origin:         turn.OriginTerminal,
				Parts:          []runtimeingress.InputPart{{Text: "wait"}},
				IdempotencyKey: "k-cancel-1",
			}) {
			}
		}()
		<-exec.started
		cancel()
		<-done
		if called.Load() != 1 {
			t.Fatalf("OnTurnCancel calls = %d, want 1", called.Load())
		}
	})

	t.Run("does not fire on durable preemption", func(t *testing.T) {
		var called atomic.Int32
		exec := &blockingCancelExecutor{started: make(chan struct{}, 1)}
		rig := newDurableHostRig(t, Deps{
			Config: testLimits(4, 16).withTurnTimeout(5 * time.Second),
			OnTurnCancel: func(_ context.Context, _ *turn.TurnRequest) {
				called.Add(1)
			},
		}, exec)
		mustCreateSession(t, rig.db, "sess-preempt-hook")

		req := &turn.TurnRequest{
			TurnID:         "t-preempt-1",
			SessionID:      "sess-preempt-hook",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			Parts:          []runtimeingress.InputPart{{Text: "wait"}},
			IdempotencyKey: "k-preempt-1",
			Deadline:       time.Now().UTC().Add(time.Minute),
			AgentID:        "main",
		}
		admitThroughStore(t, rig.sessions, req)
		desc := turnDescriptorFromRequest(req)
		payload, err := json.Marshal(desc)
		if err != nil {
			t.Fatalf("marshal descriptor: %v", err)
		}
		inv := &lateCancelInvocation{payload: payload, actions: map[string][]byte{}}

		ctx, cancel := context.WithCancelCause(t.Context())
		done := make(chan error, 1)
		go func() {
			done <- rig.engine.DriveTurn(ctx, inv, &desc)
		}()
		<-exec.started
		cancel(durable.ErrHostStopping)
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("DriveTurn err = %v, want context.Canceled", err)
		}
		if called.Load() != 0 {
			t.Fatalf("OnTurnCancel calls on preemption = %d, want 0", called.Load())
		}
	})
}
