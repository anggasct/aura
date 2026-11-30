package runtimeengine

import (
	"context"
	"iter"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

type parkTestExecutor struct {
	onExecute func(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error]
}

func (e parkTestExecutor) Execute(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	return e.onExecute(ctx, req)
}

func TestEngineParkTurnAndShutdownPreservesApprovalParkedSession(t *testing.T) {
	startedA := make(chan struct{})
	releaseA := make(chan struct{})
	startedB := make(chan struct{})

	var rig *durableHostRig
	exec := parkTestExecutor{
		onExecute: func(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
			return func(yield func(turn.Event, error) bool) {
				if req.SessionID == "session-a" {
					ctrl := turn.DeadlineControllerFrom(ctx)
					if ctrl == nil {
						t.Errorf("DeadlineController missing on durable turn %s", req.TurnID)
						return
					}
					invCtx, cleanup := ctrl.PauseForApproval(ctx)
					defer cleanup()
					close(startedA)
					select {
					case <-releaseA:
						ctrl.ResumeAfterApproval(time.Now().UTC().Add(-time.Minute), time.Now().UTC())
					case <-invCtx.Done():
						ctrl.ResumeAfterApproval(time.Time{}, time.Time{})
						yield(turn.Event{}, invCtx.Err())
						return
					}
					yield(turn.Event{Kind: turn.EventKindMessageCompleted, Payload: textStep("done-a").Payload}, nil)
					return
				}
				close(startedB)
				yield(turn.Event{Kind: turn.EventKindMessageCompleted, Payload: textStep("done-b").Payload}, nil)
			}
		},
	}

	rig = newDurableHostRig(t, Deps{Config: testLimits(1, 8).withShutdownTimeout(5 * time.Second)}, exec)
	store := durablesqlite.NewApprovalCardStore(rig.db)
	rig.engine.approvalCards = store
	mustCreateSession(t, rig.db, "session-a")
	mustCreateSession(t, rig.db, "session-b")
	rig.startHost()

	doneA := make(chan struct{})
	go func() {
		defer close(doneA)
		for range rig.engine.Run(context.Background(), sampleRequest("session-a", "turn-a")) {
		}
	}()
	<-startedA

	if err := store.CreateCard(t.Context(), &durable.ApprovalCard{
		TokenID:         "aaaaaaaaaaaaaaaaaaaaaaaaaa",
		ApprovalID:      durable.FormatApprovalAddr("turn-a", "appr-call-1-0"),
		RunKey:          "turn-a",
		SignalName:      "appr-call-1-0",
		SessionID:       "session-a",
		TurnID:          "turn-a",
		ToolName:        "exec",
		ToolVersion:     "1",
		ArgumentsDigest: strings.Repeat("a", 64),
		Requester:       "user-1",
		RequesterClass:  "owner",
		PersonaID:       "main",
		Channel:         durable.ApprovalChannelHTTP,
		DeliveryClosed:  true,
		CardText:        "Run exec?",
		State:           durable.ApprovalCardStatePending,
		CreatedAt:       time.Now().UTC(),
		ExpiresAt:       time.Now().UTC().Add(30 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateCard: %v", err)
	}

	eventsB, err := collect(t, rig.engine, sampleRequest("session-b", "turn-b"))
	if err != nil {
		t.Fatalf("session-b blocked while session-a was parked: %v", err)
	}
	<-startedB
	if got := lastKind(eventsB); got != turn.EventKindTurnCompleted {
		t.Fatalf("session-b terminal = %q, want turn.completed", got)
	}

	shutStart := time.Now()
	if err := rig.engine.Shutdown(t.Context()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if elapsed := time.Since(shutStart); elapsed > 2*time.Second {
		t.Fatalf("Shutdown took %v, want immediate detach for parked turn", elapsed)
	}
	<-doneA

	rig.engine.mu.Lock()
	active := rig.engine.active
	rig.engine.mu.Unlock()
	if active < 0 {
		t.Fatalf("engine.active underflowed: %d", active)
	}

	activeTurn, _ := storeActiveTurn(t, rig.sessions, "session-a")
	if activeTurn != "turn-a" {
		t.Fatalf("durable_session_turn active = %q, want turn-a preserved across shutdown", activeTurn)
	}
	st, err := rig.runtime.Status(t.Context(), durable.RunRef{Key: "turn-a"})
	if err != nil || st.State != durable.RunRunning {
		t.Fatalf("durable_run status = (%+v, %v), want running preserved across shutdown", st, err)
	}
	if terms := terminalsOf(t, rig.db, "turn-a"); len(terms) != 0 {
		t.Fatalf("turn-a terminal events = %v, want none", terms)
	}

	close(releaseA)
}

func TestPollDurableTurnDetachWinsOverCancelledContext(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	exec := parkTestExecutor{
		onExecute: func(ctx context.Context, _ *turn.TurnRequest) iter.Seq2[turn.Event, error] {
			return func(yield func(turn.Event, error) bool) {
				close(started)
				select {
				case <-release:
					yield(turn.Event{Kind: turn.EventKindMessageCompleted, Payload: textStep("done").Payload}, nil)
				case <-ctx.Done():
					yield(turn.Event{}, ctx.Err())
				}
			}
		},
	}

	rig := newDurableHostRig(t, Deps{Config: testLimits(2, 8).withShutdownTimeout(5 * time.Second)}, exec)
	store := durablesqlite.NewApprovalCardStore(rig.db)
	rig.engine.approvalCards = store
	mustCreateSession(t, rig.db, "session-detach")
	rig.startHost()

	req := sampleRequest("session-detach", "turn-detach-race")
	turnDone := make(chan struct{})
	go func() {
		defer close(turnDone)
		for range rig.engine.Run(context.Background(), req) {
		}
	}()
	<-started

	if err := store.CreateCard(t.Context(), &durable.ApprovalCard{
		TokenID:         "bbbbbbbbbbbbbbbbbbbbbbbbbb",
		ApprovalID:      durable.FormatApprovalAddr(req.TurnID, "appr-call-1-0"),
		RunKey:          req.TurnID,
		SignalName:      "appr-call-1-0",
		SessionID:       req.SessionID,
		TurnID:          req.TurnID,
		ToolName:        "exec",
		ToolVersion:     "1",
		ArgumentsDigest: strings.Repeat("b", 64),
		Requester:       "user-1",
		RequesterClass:  "owner",
		PersonaID:       "main",
		Channel:         durable.ApprovalChannelHTTP,
		DeliveryClosed:  true,
		CardText:        "Run exec?",
		State:           durable.ApprovalCardStatePending,
		CreatedAt:       time.Now().UTC(),
		ExpiresAt:       time.Now().UTC().Add(30 * time.Minute),
	}); err != nil {
		t.Fatalf("CreateCard: %v", err)
	}

	if err := rig.engine.Shutdown(t.Context()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	<-turnDone

	for range 20 {
		pollCtx, cancel := context.WithCancel(t.Context())
		cancel()
		sub := &subscriber{events: make(chan turn.Event, 4), done: make(chan struct{})}
		ts := &turnState{
			turnID:   req.TurnID,
			req:      *req,
			subs:     map[*subscriber]struct{}{sub: {}},
			done:     make(chan struct{}),
			detach:   make(chan struct{}),
			attached: true,
		}
		ts.requestDetach()
		rig.engine.wg.Add(1)
		rig.engine.pollDurableTurn(pollCtx, ts)

		st, err := rig.runtime.Status(t.Context(), durable.RunRef{Key: req.TurnID})
		if err != nil || st.State != durable.RunRunning {
			t.Fatalf("durable_run status = (%+v, %v), want running when detached+cancelled", st, err)
		}
		if terms := terminalsOf(t, rig.db, req.TurnID); len(terms) != 0 {
			t.Fatalf("terminal events = %v, want none when detached+cancelled", terms)
		}
		for range sub.events {
		}
	}

	st, err := rig.runtime.Status(t.Context(), durable.RunRef{Key: req.TurnID})
	if err != nil || st.State != durable.RunRunning {
		t.Fatalf("durable_run status after shutdown = (%+v, %v), want running", st, err)
	}

	recovered, err := New(&Deps{
		Events:   rig.engine.events,
		Dedupe:   rig.engine.dedupe,
		Executor: exec,
		Config:   testLimits(2, 8).withShutdownTimeout(5 * time.Second),
		Durable: &DurableConfig{
			Sessions: rig.sessions,
			Runtime:  rig.runtime,
		},
	})
	if err != nil {
		t.Fatalf("New recovery engine: %v", err)
	}
	if activeTurn, _ := storeActiveTurn(t, rig.sessions, "session-detach"); activeTurn != req.TurnID {
		t.Fatalf("activeTurn before RecoverTurns = %q, want %q", activeTurn, req.TurnID)
	}
	if err := recovered.RecoverTurns(t.Context()); err != nil {
		t.Fatalf("RecoverTurns: %v", err)
	}
	if !engineKnows(recovered, req.TurnID) {
		t.Fatalf("recovery engine did not re-attach %s", req.TurnID)
	}
	close(release)
	requireTerminals(t, rig.db, eventFilter{turnID: req.TurnID, kinds: []string{turn.EventKindTurnCompleted}})
	if err := recovered.Shutdown(t.Context()); err != nil {
		t.Fatalf("recovered Shutdown: %v", err)
	}
}
