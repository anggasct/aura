package runtimeengine

import (
	"context"
	"encoding/json"
	"iter"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type gatedDeliveryExecutor struct {
	mu        sync.Mutex
	starts    []string
	onStart   func(turnID string)
	blockTurn map[string]<-chan struct{}
}

func (g *gatedDeliveryExecutor) Execute(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	return func(yield func(turn.Event, error) bool) {
		g.mu.Lock()
		g.starts = append(g.starts, req.TurnID)
		hook := g.onStart
		block := g.blockTurn[req.TurnID]
		g.mu.Unlock()
		if hook != nil {
			hook(req.TurnID)
		}
		if block != nil {
			select {
			case <-block:
			case <-ctx.Done():
				yield(turn.Event{}, ctx.Err())
				return
			}
		}
		yield(turn.Event{
			Kind:    turn.EventKindMessageCompleted,
			Payload: json.RawMessage(`{"text":"done ` + req.TurnID + `"}`),
		}, nil)
	}
}

func (g *gatedDeliveryExecutor) startCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.starts)
}

func TestEngineDurableSteerAndInterruptEndToEnd(t *testing.T) {
	t.Run("steer yields turn.steered without hanging and late steer promotes on release", func(t *testing.T) {
		releaseFirst := make(chan struct{})
		enteredFirst := make(chan struct{})
		exec := &gatedDeliveryExecutor{
			blockTurn: map[string]<-chan struct{}{"turn-1": releaseFirst},
			onStart: func(turnID string) {
				if turnID == "turn-1" {
					close(enteredFirst)
				}
			},
		}
		cfg := withTurnTimeout(testLimits(4, 16), time.Hour)
		cfg.DeliveryMode = turn.DeliveryModeSteer
		rig := newDurableHostRig(t, Deps{Config: cfg}, exec)
		mustCreateSession(t, rig.db, "session-steer")
		rig.startHost()

		req1 := &turn.TurnRequest{
			TurnID:         "turn-1",
			SessionID:      "session-steer",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         "discord:owner",
			Parts:          []runtimeingress.InputPart{{Text: "first"}},
		}
		firstOutcome := callTurn(context.WithoutCancel(t.Context()), rig.engine, req1)
		<-enteredFirst

		reqSteer := &turn.TurnRequest{
			TurnID:         "turn-steer-attempt",
			SessionID:      "session-steer",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         "discord:owner",
			Parts:          []runtimeingress.InputPart{{Text: "steer me"}},
		}
		steerEvents, err := collect(t, rig.engine, reqSteer)
		if err != nil {
			t.Fatalf("Engine.Run(steer): %v", err)
		}
		if len(steerEvents) != 1 || steerEvents[0].Kind != turn.EventKindTurnSteered || steerEvents[0].TurnID != "turn-1" {
			t.Fatalf("steerEvents = %+v, want single turn.steered targeting turn-1", steerEvents)
		}

		rig.engine.mu.Lock()
		pendingNow := rig.engine.pending
		rig.engine.mu.Unlock()
		if pendingNow != 0 {
			t.Fatalf("pending = %d after steered run, want 0 (no leak)", pendingNow)
		}

		close(releaseFirst)
		awaitTerminal(t, firstOutcome, turn.EventKindTurnCompleted)

		eventually(t, "promoted late steer runs and completes", func() bool {
			return exec.startCount() == 2
		})
	})

	t.Run("interrupt cancels active turn and immediately runs interrupting turn", func(t *testing.T) {
		enteredFirst := make(chan struct{})
		neverRelease := make(chan struct{})
		exec := &gatedDeliveryExecutor{
			blockTurn: map[string]<-chan struct{}{"turn-active": neverRelease},
			onStart: func(turnID string) {
				if turnID == "turn-active" {
					close(enteredFirst)
				}
			},
		}
		cfg := withTurnTimeout(testLimits(4, 16), time.Hour)
		cfg.DeliveryMode = turn.DeliveryModeInterrupt
		rig := newDurableHostRig(t, Deps{Config: cfg}, exec)
		mustCreateSession(t, rig.db, "session-int")
		rig.startHost()

		req1 := &turn.TurnRequest{
			TurnID:         "turn-active",
			SessionID:      "session-int",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         "telegram:owner",
			Parts:          []runtimeingress.InputPart{{Text: "slow task"}},
		}
		firstOutcome := callTurn(context.WithoutCancel(t.Context()), rig.engine, req1)
		<-enteredFirst

		req2 := &turn.TurnRequest{
			TurnID:         "turn-interrupt",
			SessionID:      "session-int",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         "telegram:owner",
			Parts:          []runtimeingress.InputPart{{Text: "do this instead"}},
		}
		secondOutcome := callTurn(context.WithoutCancel(t.Context()), rig.engine, req2)

		awaitTerminal(t, firstOutcome, turn.EventKindTurnCancelled)
		awaitTerminal(t, secondOutcome, turn.EventKindTurnCompleted)
	})
}
