package runtimeengine

import (
	"context"
	"encoding/json"
	"iter"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	runtimesessions "github.com/anggasct/aura/internal/platform/turn/sessions"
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

	t.Run("rapid double interrupt succeeds at MaxPendingTurns=1 without false overload", func(t *testing.T) {
		entered1 := make(chan struct{})
		entered2 := make(chan struct{})
		never := make(chan struct{})
		exec := &gatedDeliveryExecutor{
			blockTurn: map[string]<-chan struct{}{
				"turn-dbl-1": never,
				"turn-dbl-2": never,
			},
			onStart: func(turnID string) {
				if turnID == "turn-dbl-1" {
					close(entered1)
				}
				if turnID == "turn-dbl-2" {
					close(entered2)
				}
			},
		}
		cfg := withTurnTimeout(testLimits(1, 1), time.Hour)
		cfg.DeliveryMode = turn.DeliveryModeInterrupt
		rig := newDurableHostRig(t, Deps{Config: cfg}, exec)
		mustCreateSession(t, rig.db, "session-dbl-1")
		rig.startHost()

		out1 := callTurn(context.WithoutCancel(t.Context()), rig.engine, &turn.TurnRequest{
			TurnID: "turn-dbl-1", SessionID: "session-dbl-1",
			PrincipalID: principal.OwnerID, PrincipalClass: principal.ClassOwner,
			Origin: "telegram:owner", Parts: []runtimeingress.InputPart{{Text: "one"}},
		})
		<-entered1

		out2 := callTurn(context.WithoutCancel(t.Context()), rig.engine, &turn.TurnRequest{
			TurnID: "turn-dbl-2", SessionID: "session-dbl-1",
			PrincipalID: principal.OwnerID, PrincipalClass: principal.ClassOwner,
			Origin: "telegram:owner", Parts: []runtimeingress.InputPart{{Text: "two"}},
		})
		awaitTerminal(t, out1, turn.EventKindTurnCancelled)
		<-entered2

		out3 := callTurn(context.WithoutCancel(t.Context()), rig.engine, &turn.TurnRequest{
			TurnID: "turn-dbl-3", SessionID: "session-dbl-1",
			PrincipalID: principal.OwnerID, PrincipalClass: principal.ClassOwner,
			Origin: "telegram:owner", Parts: []runtimeingress.InputPart{{Text: "three"}},
		})
		awaitTerminal(t, out2, turn.EventKindTurnCancelled)
		awaitTerminal(t, out3, turn.EventKindTurnCompleted)
	})

	t.Run("MaxPendingSteers overload fails closed with zero pending leak", func(t *testing.T) {
		releaseFirst := make(chan struct{})
		enteredFirst := make(chan struct{})
		exec := &gatedDeliveryExecutor{
			blockTurn: map[string]<-chan struct{}{"turn-ov-1": releaseFirst},
			onStart: func(turnID string) {
				if turnID == "turn-ov-1" {
					close(enteredFirst)
				}
			},
		}
		cfg := withTurnTimeout(testLimits(2, 4), time.Hour)
		cfg.DeliveryMode = turn.DeliveryModeSteer
		cfg.MaxPendingSteers = 1
		rig := newDurableHostRig(t, Deps{Config: cfg}, exec)
		mustCreateSession(t, rig.db, "session-ov")
		rig.startHost()

		out1 := callTurn(context.WithoutCancel(t.Context()), rig.engine, &turn.TurnRequest{
			TurnID: "turn-ov-1", SessionID: "session-ov",
			PrincipalID: principal.OwnerID, PrincipalClass: principal.ClassOwner,
			Origin: turn.OriginApp, Parts: []runtimeingress.InputPart{{Text: "first"}},
		})
		<-enteredFirst

		if _, err := collect(t, rig.engine, &turn.TurnRequest{
			TurnID: "turn-ov-s1", SessionID: "session-ov",
			PrincipalID: principal.OwnerID, PrincipalClass: principal.ClassOwner,
			Origin: turn.OriginApp, Parts: []runtimeingress.InputPart{{Text: "steer 1"}},
		}); err != nil {
			t.Fatalf("first steer: %v", err)
		}

		_, err := collect(t, rig.engine, &turn.TurnRequest{
			TurnID: "turn-ov-s2", SessionID: "session-ov",
			PrincipalID: principal.OwnerID, PrincipalClass: principal.ClassOwner,
			Origin: turn.OriginApp, Parts: []runtimeingress.InputPart{{Text: "steer 2"}},
		})
		if !fault.HasCode(err, turn.ErrorCodeRuntimeOverloaded) {
			t.Fatalf("second steer err = %v, want runtime_overloaded", err)
		}
		rig.engine.mu.Lock()
		pendingNow := rig.engine.pending
		rig.engine.mu.Unlock()
		if pendingNow != 0 {
			t.Fatalf("pending = %d after steer overload, want 0", pendingNow)
		}
		close(releaseFirst)
		awaitTerminal(t, out1, turn.EventKindTurnCompleted)
	})

	t.Run("CancelTurn cancels unstarted active durable turn and returns false for completed turn", func(t *testing.T) {
		exec := &gatedDeliveryExecutor{}
		cfg := withTurnTimeout(testLimits(2, 4), time.Hour)
		rig := newDurableHostRig(t, Deps{Config: cfg}, exec)
		mustCreateSession(t, rig.db, "session-unstarted")

		if _, err := rig.sessions.Admit(t.Context(), &runtimesessions.AdmitRequest{
			Turn: runtimesessions.Descriptor{
				TurnID: "turn-unstarted-1", SessionID: "session-unstarted",
				PrincipalID: principal.OwnerID, PrincipalClass: string(principal.ClassOwner),
				Origin: string(turn.OriginApp), Parts: []runtimesessions.Part{{Text: "pending adopt"}},
			},
			AcceptedEventID: "ev-unstarted-1",
			MaxPending:      4,
		}); err != nil {
			t.Fatalf("Admit unstarted: %v", err)
		}
		cancelled, err := rig.engine.CancelTurn(t.Context(), "session-unstarted", "turn-unstarted-1")
		if err != nil || !cancelled {
			t.Fatalf("CancelTurn(unstarted) = (%v, %v), want (true, nil)", cancelled, err)
		}
		cancelledAgain, err := rig.engine.CancelTurn(t.Context(), "session-unstarted", "turn-unstarted-1")
		if err != nil || cancelledAgain {
			t.Fatalf("CancelTurn(already cancelled) = (%v, %v), want (false, nil)", cancelledAgain, err)
		}
	})
}

func TestEngineInMemoryDeliveryModesParityAndIsolation(t *testing.T) {
	t.Parallel()
	releaseFirst := make(chan struct{})
	enteredFirst := make(chan struct{})
	var mu sync.Mutex
	var executedReqs []turn.TurnRequest
	exec := &recordingInMemExecutor{
		blockTurn: map[string]<-chan struct{}{"inmem-1": releaseFirst},
		onStart: func(req *turn.TurnRequest) {
			mu.Lock()
			executedReqs = append(executedReqs, *req)
			mu.Unlock()
			if req.TurnID == "inmem-1" {
				close(enteredFirst)
			}
		},
	}
	eng, db, _ := newTestRuntime(t, Deps{Config: withTurnTimeout(testLimits(2, 4), time.Hour)}, exec)
	mustCreateSession(t, db, "sess-inmem")
	eng.SetInMemoryDeliveryMode("sess-inmem", turn.DeliveryModeSteer)

	firstOut := callTurn(context.WithoutCancel(t.Context()), eng, &turn.TurnRequest{
		TurnID: "inmem-1", SessionID: "sess-inmem",
		PrincipalID: "trusted-1", PrincipalClass: principal.ClassTrusted,
		Origin: "discord:trusted-1", Parts: []runtimeingress.InputPart{{Text: "start"}},
	})
	<-enteredFirst

	s1, err := collect(t, eng, &turn.TurnRequest{
		TurnID: "inmem-s1", SessionID: "sess-inmem", IdempotencyKey: "k-steer-1",
		PrincipalID: "trusted-1", PrincipalClass: principal.ClassTrusted,
		Origin: "discord:trusted-1", Parts: []runtimeingress.InputPart{{Text: "trusted steer"}},
	})
	if err != nil || len(s1) != 1 || s1[0].Kind != turn.EventKindTurnSteered {
		t.Fatalf("steer 1 = (%+v, %v), want turn.steered", s1, err)
	}
	s1Replay, err := collect(t, eng, &turn.TurnRequest{
		TurnID: "inmem-s1-dup", SessionID: "sess-inmem", IdempotencyKey: "k-steer-1",
		PrincipalID: "trusted-1", PrincipalClass: principal.ClassTrusted,
		Origin: "discord:trusted-1", Parts: []runtimeingress.InputPart{{Text: "trusted steer"}},
	})
	if err != nil || len(s1Replay) != 1 || s1Replay[0].ID != s1[0].ID {
		t.Fatalf("steer 1 replay = (%+v, %v), want same event ID %q", s1Replay, err, s1[0].ID)
	}

	s2, err := collect(t, eng, &turn.TurnRequest{
		TurnID: "inmem-s2", SessionID: "sess-inmem",
		PrincipalID: principal.OwnerID, PrincipalClass: principal.ClassOwner,
		Origin: "discord:owner", RequireRecall: true, TraceParent: "00-trace-owner",
		Parts: []runtimeingress.InputPart{{Text: "owner steer"}},
	})
	if err != nil || len(s2) != 1 || s2[0].Kind != turn.EventKindTurnSteered {
		t.Fatalf("owner steer = (%+v, %v), want turn.steered", s2, err)
	}

	close(releaseFirst)
	awaitTerminal(t, firstOut, turn.EventKindTurnCompleted)

	eventually(t, "cross-principal late steers promote into 2 separate turns", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(executedReqs) == 3
	})
	if err := eng.Shutdown(t.Context()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if executedReqs[1].PrincipalID != "trusted-1" || executedReqs[2].PrincipalID != principal.OwnerID {
		t.Fatalf("promoted principals = [%q, %q], want [trusted-1, %q] (no cross-principal coalescing)",
			executedReqs[1].PrincipalID, executedReqs[2].PrincipalID, principal.OwnerID)
	}
	if !executedReqs[2].RequireRecall || executedReqs[2].TraceParent != "00-trace-owner" {
		t.Fatalf("promoted owner turn lost fields: %+v", executedReqs[2])
	}
}

type recordingInMemExecutor struct {
	blockTurn map[string]<-chan struct{}
	onStart   func(*turn.TurnRequest)
}

func (r *recordingInMemExecutor) Execute(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	return func(yield func(turn.Event, error) bool) {
		if r.onStart != nil {
			r.onStart(req)
		}
		if ch := r.blockTurn[req.TurnID]; ch != nil {
			select {
			case <-ch:
			case <-ctx.Done():
				yield(turn.Event{}, ctx.Err())
				return
			}
		}
		yield(turn.Event{Kind: turn.EventKindMessageCompleted, Payload: json.RawMessage(`{"text":"ok"}`)}, nil)
	}
}
