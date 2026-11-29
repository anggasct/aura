package child

import (
	"context"
	"errors"
	"iter"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type recordingTurnRunner struct {
	calls atomic.Int32
}

func (r *recordingTurnRunner) Execute(_ context.Context, _ *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	r.calls.Add(1)
	return func(yield func(turn.Event, error) bool) {
		yield(turn.Event{}, nil)
	}
}

func TestChildTurnsInheritParentClass(t *testing.T) {
	cases := map[string]struct {
		owner string
		class principal.Class
	}{
		"owner parent":   {owner: principal.OwnerID, class: principal.ClassOwner},
		"trusted parent": {owner: "discord:111", class: principal.ClassTrusted},
		"legacy parent":  {owner: "cron", class: principal.ClassTrusted},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			req := childTurnRequest("sess-child-1", "ch-1", 1, "work", time.Now().Add(time.Minute), &childProjection{ownerID: tc.owner})
			if req.PrincipalID != tc.owner || req.PrincipalClass != tc.class {
				t.Fatalf("child principal = %q/%q, want %q/%q", req.PrincipalID, req.PrincipalClass, tc.owner, tc.class)
			}
			if req.TurnID != "ch-1:g1" || req.IdempotencyKey != "ch-1:g1" {
				t.Fatalf("child turn id = %q/%q, want ch-1:g1", req.TurnID, req.IdempotencyKey)
			}
			if req.ToolRestriction == nil || len(req.ToolRestriction.Allowed) != 0 {
				t.Fatalf("child ToolRestriction = %+v, want non-nil empty slice", req.ToolRestriction)
			}
		})
	}
	if req := childTurnRequest("sess-child-1", "", 2, "work", time.Time{}, &childProjection{ownerID: principal.OwnerID}); req.TurnID != "sess-child-1:g2" || req.IdempotencyKey != "sess-child-1:g2" {
		t.Fatalf("anonymous child turn = %+v, want session-keyed generation ids", req)
	}
}

func TestChildTurnsInheritParentTaintOnlyWhenParentIsTainted(t *testing.T) {
	clean := childTurnRequest("sess-child-1", "ch-1", 1, "work", time.Now().Add(time.Minute), &childProjection{
		ownerID:       principal.OwnerID,
		parentTainted: false,
		grants:        []Grant{{Capability: "read_file"}},
		maxTokens:     1000,
		tokensUsed:    250,
		maxTools:      5,
	})
	if clean.Origin != turn.OriginChild || clean.Tainted() {
		t.Fatalf("clean child turn origin = %q tainted = %v, want child and clean", clean.Origin, clean.Tainted())
	}
	if clean.Budget.MaxTokens != 750 || clean.Budget.MaxTools != 5 {
		t.Fatalf("clean child budget = %+v, want remaining 750 tokens and 5 tools", clean.Budget)
	}
	if clean.ToolRestriction == nil || !slices.Equal(clean.ToolRestriction.Allowed, []string{"read_file"}) {
		t.Fatalf("clean child ToolRestriction = %+v, want [read_file]", clean.ToolRestriction)
	}

	tainted := childTurnRequest("sess-child-1", "ch-1", 1, "work", time.Now().Add(time.Minute), &childProjection{
		ownerID:           principal.OwnerID,
		parentTainted:     true,
		parentTaintSource: "tool_result",
	})
	mark, isTainted := tainted.AdmissionTaint()
	if !isTainted || mark.Source != turn.TaintSourceParentChild || mark.Label() != "parent conversation" {
		t.Fatalf("tainted child AdmissionTaint() = (%+v, %v), want TaintSourceParentChild", mark, isTainted)
	}
}

func TestChildTurnRequestUsesRequestedGenerationNotRowGeneration(t *testing.T) {
	req := childTurnRequest("sess-child-1", "ch-1", 1, "work", time.Now().Add(time.Minute), &childProjection{
		ownerID:    principal.OwnerID,
		generation: 2,
	})
	if req.TurnID != "ch-1:g1" || req.IdempotencyKey != "ch-1:g1" {
		t.Fatalf("stale generation TurnID = %q / %q, want ch-1:g1", req.TurnID, req.IdempotencyKey)
	}
}

func TestSessionRunnerAbortsSupersededGeneration(t *testing.T) {
	store, db := newTestStore(t)
	ctx := t.Context()
	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	run := testChildRun("ch-stale")
	run.Generation = 2
	run.State = StatusRunning
	seedChildSessions(t, db, run.ParentSessionID, run.ChildSessionID)
	if err := store.InsertRun(ctx, run); err != nil {
		t.Fatalf("InsertRun: %v", err)
	}
	turns := &recordingTurnRunner{}
	runner, err := NewSessionRunner(&SessionRunnerDeps{
		Store:    store,
		Sessions: sessions,
		Events:   events,
		Turns:    turns,
	})
	if err != nil {
		t.Fatalf("NewSessionRunner: %v", err)
	}
	_, err = runner.RunSession(ctx, &RunRequest{
		ChildID:    run.ID,
		SessionID:  run.ChildSessionID,
		Generation: 1,
		Deadline:   time.Now().UTC().Add(time.Minute),
		Task:       "stale gen work",
	})
	if !errors.Is(err, errGenerationSuperseded) {
		t.Fatalf("RunSession superseded gen = %v, want %v", err, errGenerationSuperseded)
	}
	if got := turns.calls.Load(); got != 0 {
		t.Fatalf("TurnRunner calls = %d, want 0", got)
	}
	var eventCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM runtime_event WHERE session_id = ?`, run.ChildSessionID).Scan(&eventCount); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if eventCount != 0 {
		t.Fatalf("persisted events for superseded gen = %d, want 0", eventCount)
	}
}

func TestSessionRunnerFailsClosedOnMalformedBudgetOrStoreError(t *testing.T) {
	t.Run("malformed budget JSON fails closed before invoking model", func(t *testing.T) {
		store, db := newTestStore(t)
		ctx := t.Context()
		run := testChildRun("ch-bad-budget")
		seedChildSessions(t, db, run.ParentSessionID, run.ChildSessionID)
		if err := store.InsertRun(ctx, run); err != nil {
			t.Fatalf("InsertRun: %v", err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE child_run SET budget_json = ? WHERE id = ?`, `{bad`, run.ID); err != nil {
			t.Fatalf("corrupt budget_json: %v", err)
		}
		turns := &recordingTurnRunner{}
		runner, err := NewSessionRunner(&SessionRunnerDeps{
			Store:    store,
			Sessions: turnstore.NewSessionService(db),
			Turns:    turns,
		})
		if err != nil {
			t.Fatalf("NewSessionRunner: %v", err)
		}
		_, err = runner.RunSession(ctx, &RunRequest{
			ChildID: run.ID, SessionID: run.ChildSessionID, Generation: 1,
			Deadline: time.Now().UTC().Add(time.Minute), Task: "work",
		})
		if !fault.HasCode(err, ErrorCodeChildInvalid) {
			t.Fatalf("RunSession malformed budget = %v, want %s", err, ErrorCodeChildInvalid)
		}
		if got := turns.calls.Load(); got != 0 {
			t.Fatalf("TurnRunner calls = %d, want 0", got)
		}
	})

	t.Run("negative budget JSON fails closed before invoking model", func(t *testing.T) {
		store, db := newTestStore(t)
		ctx := t.Context()
		run := testChildRun("ch-neg-budget-runner")
		run.BudgetJSON = `{"max_tokens":-5}`
		seedChildSessions(t, db, run.ParentSessionID, run.ChildSessionID)
		if err := store.InsertRun(ctx, run); err != nil {
			t.Fatalf("InsertRun: %v", err)
		}
		turns := &recordingTurnRunner{}
		runner, err := NewSessionRunner(&SessionRunnerDeps{
			Store:    store,
			Sessions: turnstore.NewSessionService(db),
			Turns:    turns,
		})
		if err != nil {
			t.Fatalf("NewSessionRunner: %v", err)
		}
		_, err = runner.RunSession(ctx, &RunRequest{
			ChildID: run.ID, SessionID: run.ChildSessionID, Generation: 1,
			Deadline: time.Now().UTC().Add(time.Minute), Task: "work",
		})
		if !fault.HasCode(err, ErrorCodeChildInvalid) {
			t.Fatalf("RunSession negative budget = %v, want %s", err, ErrorCodeChildInvalid)
		}
		if got := turns.calls.Load(); got != 0 {
			t.Fatalf("TurnRunner calls = %d, want 0", got)
		}
	})

	t.Run("store read error propagates without invoking model", func(t *testing.T) {
		store, db := newTestStore(t)
		ctx := t.Context()
		if err := db.Close(); err != nil {
			t.Fatalf("db.Close: %v", err)
		}
		turns := &recordingTurnRunner{}
		runner, err := NewSessionRunner(&SessionRunnerDeps{
			Store:    store,
			Sessions: turnstore.NewSessionService(db),
			Turns:    turns,
		})
		if err != nil {
			t.Fatalf("NewSessionRunner: %v", err)
		}
		_, err = runner.RunSession(ctx, &RunRequest{
			ChildID: "ch-closed", SessionID: "sess-closed", Generation: 1,
			Deadline: time.Now().UTC().Add(time.Minute), Task: "work",
		})
		if err == nil {
			t.Fatal("RunSession on closed DB must fail")
		}
		if fault.HasCode(err, ErrorCodeChildInvalid) {
			t.Fatalf("RunSession swallowed DB error as %v", err)
		}
		if got := turns.calls.Load(); got != 0 {
			t.Fatalf("TurnRunner calls = %d, want 0", got)
		}
	})
}
